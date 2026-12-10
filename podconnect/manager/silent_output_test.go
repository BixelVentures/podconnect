package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Green 9 Dec 17:16 and 10 Dec 06:57: the engine played, Spotify's OwnTone
// played with advancing progress, the HomePod output was selected and PCM
// left the FIFO, so every health signal said "playing" while the HomePod was
// silent. OwnTone's own emission word ("unowned": a START owns the source but
// not this session) is the one truthful signal; the watchdog must act on it.
func TestWatchdogHealsSilentOutputThatLooksHealthy(t *testing.T) {
	h, w := newWatchdogHarness(t)
	natives := 0
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = playingObs()
	h.advance = true
	h.obs.Emission = "open"
	h.run(w, 60*time.Second)
	if h.reselects+h.rebinds+h.resets+natives != 0 {
		t.Fatalf("acted on audible playback: %v", h.lines)
	}
	if roomSoundFault("r0") != "" {
		t.Fatal("healthy room reported a sound fault")
	}

	// The 9 Dec state: everything as before, only the emission fence drops PCM.
	h.obs.Emission = "unowned"
	h.run(w, 8*time.Second)
	if h.reselects+h.rebinds+h.resets+natives != 0 {
		t.Fatalf("acted before 10 s: %v", h.lines)
	}
	if got := roomSoundFault("r0"); got != "output_silent" {
		t.Fatalf("sound fault = %q, want output_silent", got)
	}
	h.run(w, 4*time.Second)
	// Re-binding is cheap; a plain re-selection would only make another
	// session the START does not own, so it is not sent.
	if h.rebinds != 1 || h.reselects != 0 || natives != 0 || h.resets != 0 {
		t.Fatalf("step 1 wrong: rebinds=%d reselects=%d natives=%d resets=%d %v", h.rebinds, h.reselects, natives, h.resets, h.lines)
	}
	h.run(w, 8*time.Second)
	// A fresh Spotify engine alone would resume into the same fenced OwnTone.
	if natives != 0 || h.resets != 0 {
		t.Fatalf("acted before the engine pair: natives=%d resets=%d %v", natives, h.resets, h.lines)
	}
	h.run(w, 12*time.Second)
	if h.resets != 1 || natives != 0 {
		t.Fatalf("engine pair missing after 30 s: resets=%d %v", h.resets, h.lines)
	}
	h.run(w, 60*time.Second)
	if h.resets != 1 || natives != 0 || h.rebinds != 1 {
		t.Fatalf("repeated within one violation: %v", h.lines)
	}
	// Healed: the fault clears and is logged once.
	h.obs.Emission = "open"
	h.run(w, 4*time.Second)
	if roomSoundFault("r0") != "" {
		t.Fatal("sound fault survived the heal")
	}
	found := false
	for _, line := range h.lines {
		found = found || strings.Contains(line, "output_silent cleared after")
		if !strings.HasPrefix(line, "watchdog[r0]: ") {
			t.Fatalf("unclear log line %q", line)
		}
	}
	if !found {
		t.Fatalf("no clear line: %v", h.lines)
	}
}

// The three steps for a route that keeps refusing (409 / alias_conflict) or a
// lost session: re-bind at 10 s, fresh Spotify engine at 18 s, engine pair at
// 30 s. Within 5 minutes each runs once; the next silent episode pauses the
// room honestly instead of claiming play.
func TestWatchdogSilentOutputEscalationIsRateLimited(t *testing.T) {
	h, w := newWatchdogHarness(t)
	natives, giveUps := 0, 0
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	w.act.giveUp = func(string) { giveUps++ }
	h.obs = playingObs()
	h.advance = true
	h.obs.Emission = "none"
	h.run(w, 16*time.Second)
	if h.rebinds != 1 || natives != 0 {
		t.Fatalf("step 1: rebinds=%d natives=%d", h.rebinds, natives)
	}
	h.run(w, 4*time.Second)
	if natives != 1 || h.resets != 0 {
		t.Fatalf("step 2 (fresh Spotify engine) missing after 18 s: natives=%d resets=%d %v", natives, h.resets, h.lines)
	}
	h.run(w, 12*time.Second)
	if h.resets != 1 {
		t.Fatalf("step 3 (engine pair) missing after 30 s: %v", h.lines)
	}
	h.run(w, 10*time.Second)
	if natives != 1 || h.resets != 1 {
		t.Fatalf("first episode: natives=%d resets=%d", natives, h.resets)
	}
	h.obs.Emission = "open"
	h.run(w, 4*time.Second)
	h.obs.Emission = "none"
	h.run(w, 40*time.Second)
	if natives != 1 || h.resets != 1 || giveUps != 1 {
		t.Fatalf("second episode within 5 min: natives=%d resets=%d giveUps=%d %v", natives, h.resets, giveUps, h.lines)
	}
	h.obs.Emission = "open"
	h.run(w, 6*time.Minute)
	h.obs.Emission = "none"
	h.run(w, 40*time.Second)
	if natives != 2 || h.resets != 2 {
		t.Fatalf("no escalation after 5 minutes: natives=%d resets=%d", natives, h.resets)
	}
}

// Native's refusals (bound-state 409, alias_conflict) reach the fresh engine
// step even though OwnTone does not report emission (older OwnTone).
func TestWatchdogBoundRefusalsReachFreshEngine(t *testing.T) {
	h, w := newWatchdogHarness(t)
	natives := 0
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = playingObs()
	h.advance = true
	h.obs.Busy = true
	h.run(w, 20*time.Second)
	if h.rebinds != 1 || natives != 1 || h.resets != 0 {
		t.Fatalf("rebinds=%d natives=%d resets=%d %v", h.rebinds, natives, h.resets, h.lines)
	}
}

// A selected output without a session (the HomePod dropped it) is cured by a
// re-selection; that step is still taken for it.
func TestWatchdogSilentOutputWithoutSessionReselects(t *testing.T) {
	h, w := newWatchdogHarness(t)
	h.obs = playingObs()
	h.advance = true
	h.obs.Emission = "none"
	h.run(w, 12*time.Second)
	if h.reselects != 1 || h.rebinds != 1 {
		t.Fatalf("no re-selection for a lost session: %v", h.lines)
	}
}

// The watchdog never acts for a paused, idle, excluded or unreported room, and
// an OwnTone without the emission word behaves exactly as before.
func TestWatchdogSilentOutputNeverStartsPlayback(t *testing.T) {
	for name, obs := range map[string]watchdogObservation{
		"paused":     {Active: true, Playing: false, OutputID: "1", Known: true, Selected: true, State: "play", Emission: "gated"},
		"idle":       {Active: false, Emission: "gated"},
		"excluded":   {Active: true, Playing: true, Excluded: true, OutputID: "1", Known: true, Selected: true, State: "play", Emission: "gated"},
		"unreported": {Active: true, Playing: true, OutputID: "1", Known: true, Selected: true, State: "play"},
	} {
		h, w := newWatchdogHarness(t)
		natives := 0
		w.act.native = func(watchdogObservation) bool { natives++; return true }
		h.obs = obs
		h.advance = true
		h.run(w, 2*time.Minute)
		if h.reselects+h.rebinds+h.resets+natives != 0 {
			t.Fatalf("%s: acted: %v", name, h.lines)
		}
	}
}

// Native talks to OwnTone directly; the manager sees its refusals only in the
// child logs. Exact lines from Green 9 Dec and 24 Nov.
func TestBoundRefusalLinesFeedTheBusySignal(t *testing.T) {
	busy := []string{
		`[2026-12-09 17:08:47] [  LOG] [    worker (191)]      web: JSON api request failed with error code 409 (/api/outputs/47226606268305/transport/bound-state)`,
		`[2026-12-09 17:16:33] [  LOG] [    worker (191)]      web: JSON api request failed with error code 409 (/api/outputs/227114848637555/move/state)`,
		`[2026-12-09 17:08:46] [  LOG] [    worker (191)]      web: JSON api request failed with error code 409 (/api/player/volume?output_id=47226606268305&recovery=connect&volume=31)`,
		`time="2026-12-09T17:16:47+01:00" level=info msg="pause: bound route unavailable reason=alias_conflict; local engine pause"`,
	}
	quiet := []string{
		// The idle alias read refuses while not clean-absent: not a stuck route.
		`[2026-12-10 06:57:54] [  LOG] [    worker (187)]      web: JSON api request failed with error code 409 (/api/outputs/47226606268305/start/state)`,
		`time="2026-12-09T17:16:47+01:00" level=info msg="pause: bound route unavailable reason=other; local engine pause"`,
		`level=info msg="loaded track \"Maria\""`,
	}
	now := time.Unix(1_800_000_000, 0)
	for _, line := range quiet {
		boundStateBusy = boundStateSignal{}
		observeBoundRefusal(line, now)
		if boundStateBusy.busy(now) {
			t.Fatalf("quiet line counted: %s", line)
		}
	}
	for _, line := range busy {
		boundStateBusy = boundStateSignal{}
		observeBoundRefusal(line, now)
		if !boundStateBusy.busy(now) {
			t.Fatalf("refusal not counted: %s", line)
		}
		if boundStateBusy.busy(now.Add(watchdogBusyFresh + time.Second)) {
			t.Fatal("a single refusal stayed busy")
		}
	}
	boundStateBusy = boundStateSignal{}
}

// The reconciler must not report a silent output as "out=here pcm=flowing".
func TestReconcileReportsSilentOutputTruthfully(t *testing.T) {
	have := reconcileHave{Known: true, EngineActive: true, EnginePlaying: true, EngineHere: true,
		SpotifyState: "play", SpotifyOutput: "101", SpotifyHere: true, SpotifyVolume: 8, PCMMeasured: true, RadioVolume: -1}
	if got := have.String(); !strings.Contains(got, "out=here pcm=flowing") {
		t.Fatalf("unreported emission changed the report: %s", got)
	}
	have.SpotifyEmission = "open"
	if got := have.String(); !strings.Contains(got, "out=here pcm=flowing") {
		t.Fatalf("open emission: %s", got)
	}
	want := desiredRoom{Source: sourceSpotify, Playing: true, Volume: -1}
	if next := planReconcile(want, have); next.String() != "none" {
		t.Fatalf("open emission planned %s", next)
	}
	have.SpotifyEmission = "unowned"
	if got := have.String(); !strings.Contains(got, "out=here!unowned pcm=dropped") {
		t.Fatalf("silent output reported as %s", got)
	}
	if next := planReconcile(want, have); next.String() != "wait why=output_silent" {
		t.Fatalf("silent output planned %s", next)
	}
}

// /api/outputs carries the emission word; only the closed set is kept.
func TestFetchOutputsReadsEmission(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"outputs":[
			{"id":"1","name":"Køkkenalrum HomePod","type":"AirPlay 2","selected":true,"volume":15,"emission":"unowned","emitted_packets":12345},
			{"id":"2","name":"B","type":"AirPlay 2","selected":false,"volume":10,"emission":"open"},
			{"id":"3","name":"C","type":"AirPlay 2","selected":false,"volume":10,"emission":"<script>"},
			{"id":"4","name":"D","type":"AirPlay 2","selected":false,"volume":10}]}`)
	}))
	defer srv.Close()
	devs, ok := fetchOutputsFrom(srv.URL)
	if !ok || len(devs) != 4 {
		t.Fatalf("outputs: %v %v", ok, devs)
	}
	for i, want := range []string{"unowned", "open", "", ""} {
		if devs[i].emission != want {
			t.Fatalf("output %d emission %q, want %q", i, devs[i].emission, want)
		}
	}
	if devs[0].emitted != 12345 || devs[3].emitted != -1 {
		t.Fatalf("emitted %d / %d", devs[0].emitted, devs[3].emitted)
	}
}

// --- stale START journal ------------------------------------------------------

func seedStartJournal(t *testing.T, payload, boot, pid, ticks string) (*Room, string) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not installed")
	}
	root := t.TempDir()
	room := &Room{ID: "r0", OwnDir: filepath.Join(root, "owntone")}
	if err := os.MkdirAll(room.OwnDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(room.OwnDir, "songs3.db")
	seed := `CREATE TABLE native_start_guard_v1 (singleton INTEGER PRIMARY KEY CHECK(singleton=1),token TEXT NOT NULL,c_process TEXT NOT NULL,boot_id TEXT NOT NULL,pid TEXT NOT NULL,start_ticks TEXT NOT NULL,payload TEXT NOT NULL);
INSERT INTO native_start_guard_v1 VALUES(1,'0123456789abcdef0123456789abcdef','c','` + boot + `','` + pid + `','` + ticks + `','` + payload + `');`
	if out, err := exec.Command("sqlite3", db, seed).CombinedOutput(); err != nil {
		t.Fatalf("seed: %v %s", err, out)
	}
	return room, db
}

func journalRows(t *testing.T, db string) string {
	t.Helper()
	out, err := exec.Command("sqlite3", db, "SELECT count(*) FROM native_start_guard_v1;").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func stubNativeProcess(t *testing.T, boot string, alive bool, ticks uint64) {
	t.Helper()
	oldBoot, oldTicks := currentBootID, procStartTicks
	t.Cleanup(func() { currentBootID, procStartTicks = oldBoot, oldTicks })
	currentBootID = func() string { return boot }
	procStartTicks = func(int) (uint64, bool, bool) { return ticks, alive, true }
}

const startJournalPayload = `{"schema":"podconnect.output_start_journal.v1","c_process":"c","token":"0123456789abcdef0123456789abcdef"}`

// Green 9 Dec 17:33 -> 10 Dec 06:57: the add-on restart came while the route
// was stuck, so the old engine's START journal was never retired. OwnTone
// booted from it gated with the START latch set and every ordinary play was
// silent. With the old engine gone and OwnTone down, the record is retired.
func TestStaleStartJournalOfExitedEngineIsRetiredBeforeOwnToneStarts(t *testing.T) {
	room, db := seedStartJournal(t, startJournalPayload, "boot-a", "171", "4242")
	stubNativeProcess(t, "boot-a", false, 0)
	if !retireStaleStartJournal(room) || journalRows(t, db) != "0" {
		t.Fatal("journal of an exited engine survived")
	}
	if retireStaleStartJournal(room) {
		t.Fatal("second run removed something")
	}
}

func TestStaleStartJournalRetiredAfterRebootOrPidReuse(t *testing.T) {
	room, db := seedStartJournal(t, startJournalPayload, "boot-a", "171", "4242")
	stubNativeProcess(t, "boot-b", true, 4242) // another boot
	if !retireStaleStartJournal(room) || journalRows(t, db) != "0" {
		t.Fatal("journal from another boot survived")
	}
	room, db = seedStartJournal(t, `{"schema":"podconnect.output_move_journal.v1"}`, "boot-a", "171", "4242")
	stubNativeProcess(t, "boot-a", true, 9999) // pid reused by another process
	if !retireStaleStartJournal(room) || journalRows(t, db) != "0" {
		t.Fatal("move journal of a reused pid survived")
	}
}

// The quarantine still protects a live writer (an OwnTone-only crash), a
// manual release record is never touched, and missing evidence keeps it.
func TestStartJournalKeptWhileItsEngineLivesOrUnknown(t *testing.T) {
	room, db := seedStartJournal(t, startJournalPayload, "boot-a", "171", "4242")
	stubNativeProcess(t, "boot-a", true, 4242)
	if retireStaleStartJournal(room) || journalRows(t, db) != "1" {
		t.Fatal("journal of a live engine removed")
	}
	stubNativeProcess(t, "", false, 0)
	if retireStaleStartJournal(room) || journalRows(t, db) != "1" {
		t.Fatal("journal removed without boot evidence")
	}
	oldTicks := procStartTicks
	procStartTicks = func(int) (uint64, bool, bool) { return 0, false, false }
	currentBootID = func() string { return "boot-a" }
	if retireStaleStartJournal(room) || journalRows(t, db) != "1" {
		t.Fatal("journal removed on unreadable process evidence")
	}
	procStartTicks = oldTicks
	room, db = seedStartJournal(t, `{"schema":"podconnect.output_manual_release_start_journal.v1"}`, "boot-a", "171", "4242")
	stubNativeProcess(t, "boot-a", false, 0)
	if retireStaleStartJournal(room) || journalRows(t, db) != "1" {
		t.Fatal("manual release journal removed")
	}
}

func TestStaleStartJournalToleratesMissingDatabaseOrTable(t *testing.T) {
	room := &Room{ID: "r0", OwnDir: t.TempDir()}
	if retireStaleStartJournal(room) {
		t.Fatal("no database, nothing to retire")
	}
	old := sqliteQuery
	t.Cleanup(func() { sqliteQuery = old })
	if err := os.WriteFile(filepath.Join(room.OwnDir, "songs3.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sqliteQuery = func(context.Context, string, string) (string, error) { return "", fmt.Errorf("no such table") }
	if retireStaleStartJournal(room) {
		t.Fatal("missing table retired something")
	}
	sqliteQuery = func(context.Context, string, string) (string, error) {
		return "x'; DROP TABLE admin;--|boot|1|2|{\"schema\":\"podconnect.output_start_journal.v1\"", nil
	}
	if retireStaleStartJournal(room) {
		t.Fatal("malformed token accepted")
	}
}

// On a Linux host the real /proc reader knows this test process.
func TestReadProcStartTicksKnowsSelf(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc")
	}
	if _, alive, known := readProcStartTicks(os.Getpid()); !alive || !known {
		t.Fatal("own process not seen as alive")
	}
	if _, alive, known := readProcStartTicks(1 << 30); alive || !known {
		t.Fatal("absent pid not seen as gone")
	}
}
