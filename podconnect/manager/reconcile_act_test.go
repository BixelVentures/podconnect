package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReconcilePolicyTable(t *testing.T) {
	playing := desiredRoom{Source: sourceSpotify, Playing: true, Volume: 8}
	paused := desiredRoom{Source: sourceSpotify, Playing: false, Volume: 8}
	cases := []struct {
		name  string
		want  desiredRoom
		step  reconcileStep
		bound bool
		held  time.Duration
		send  string // "" = held
		why   string
	}{
		{"never resumes the engine by itself", playing, step("librespot_play", "", "", "engine_paused"), false, 3 * time.Second, "", "never_starts_audio"},
		{"never starts the radio by itself", desiredRoom{Source: sourceRadio, Playing: true}, step("radio_play", "", "", "radio_stopped"), false, 3 * time.Second, "", "never_starts_audio"},
		{"never loads without a session", playing, step("librespot_load", "", "", "no_session"), false, 3 * time.Second, "", "never_starts_audio"},
		{"reloads a stale stream that plays", playing, step("librespot_load", "", "", "no_pcm"), true, 3 * time.Second, "librespot_load why=no_pcm", ""},
		{"selects the room's output (watchdog's proven reselect)", playing, step("select_output", playerSpotify, "101", "wrong_output"), true, 3 * time.Second, "select_output(spotify,out=101) why=wrong_output", ""},
		{"bound route: never deselects (the engine routes, 0.26.115)", playing, step("deselect_output", playerSpotify, "226", "wrong_output"), true, 3 * time.Second, "", "engine_routes"},
		{"ordinary route: deselects", playing, step("deselect_output", playerSpotify, "226", "wrong_output"), false, 3 * time.Second, "deselect_output(spotify,out=226) why=wrong_output", ""},
		{"bound route: a starved pipe is resumed, not stopped", playing, step("owntone_stop", playerSpotify, "", "starved_pause"), true, 3 * time.Second, "owntone_play(spotify) why=starved_pause", ""},
		{"bound route: the engine owns the paused transport", paused, step("owntone_stop", playerSpotify, "", "paused_wanted"), true, 3 * time.Second, "", "engine_owns_transport"},
		{"ordinary route: pause is stop", paused, step("owntone_stop", playerSpotify, "", "paused_wanted"), false, 3 * time.Second, "owntone_stop(spotify) why=paused_wanted", ""},
		{"radio's OwnTone is never bound", playing, step("owntone_stop", playerRadio, "", "starved_pause"), true, 3 * time.Second, "owntone_stop(radio) why=starved_pause", ""},
		{"pauses the engine when pause is wanted", paused, step("librespot_pause", "", "", "paused_wanted"), true, 3 * time.Second, "librespot_pause why=paused_wanted", ""},
		{"bound route: a selection waits for the engine's own move", playing, step("select_output", playerSpotify, "101", "wrong_output"), true, 2 * time.Second, "", ""},
		{"ordinary route: selects at once", playing, step("select_output", playerSpotify, "101", "wrong_output"), false, time.Second, "select_output(spotify,out=101) why=wrong_output", ""},
		{"stops the radio for Spotify", playing, step("radio_stop", "", "", "two_senders"), true, 3 * time.Second, "radio_stop why=two_senders", ""},
	}
	for _, c := range cases {
		got, ok, why := reconcilePolicy(c.want, c.step, c.bound, c.held)
		if c.send == "" {
			if ok || why != c.why {
				t.Errorf("%s: sent %s (why %q), want held %q", c.name, got, why, c.why)
			}
			continue
		}
		if !ok || got.String() != c.send {
			t.Errorf("%s: got %s ok=%t, want %s", c.name, got, ok, c.send)
		}
	}
}

func TestReconcileActorRetriesThenGivesUp(t *testing.T) {
	oldRetry := reconcileRetryAfter
	reconcileRetryAfter = 3 * time.Second
	t.Cleanup(func() { reconcileRetryAfter = oldRetry })
	at := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	a := &reconcileActor{}
	type tick struct {
		after        time.Duration
		want, step   string
		send, giveUp bool
		state        string
	}
	steps := []tick{
		{0, "w1", "s1", true, false, "acting"},
		{time.Second, "w1", "s1", false, false, "acting"}, // too soon
		{3 * time.Second, "w1", "s1", true, false, "acting"},
		{6 * time.Second, "w1", "s1", true, false, "acting"},
		{9 * time.Second, "w1", "s1", false, true, "gave_up"}, // the 4th is the give-up
		{12 * time.Second, "w1", "s1", false, false, "gave_up"},
		{12 * time.Second, "w2", "s1", true, false, "acting"}, // a new command: tries again
	}
	for i, s := range steps {
		send, giveUp := a.decide(at.Add(s.after), s.want, s.step)
		if send != s.send || giveUp != s.giveUp || a.state() != s.state {
			t.Fatalf("tick %d: send=%t giveUp=%t state=%s, want %t %t %s", i, send, giveUp, a.state(), s.send, s.giveUp, s.state)
		}
	}
	a.settled("w2", step("none", "", "", ""))
	if a.state() != "idle" {
		t.Fatalf("converged state = %s", a.state())
	}
}

// fakeOwnerEffects records what the act side sends.
type fakeOwnerEffects struct {
	mu     sync.Mutex
	sent   []string
	gaveUp []string
	ok     bool
}

func (f *fakeOwnerEffects) actions() reconcileActions {
	return reconcileActions{
		policy: func(_ string, want desiredRoom, s reconcileStep, held time.Duration) (reconcileStep, bool, string) {
			return reconcilePolicy(want, s, false, held)
		},
		send: func(room string, s reconcileStep) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.sent = append(f.sent, room+" "+s.String())
			return f.ok
		},
		giveUp: func(room string, _ desiredRoom, s reconcileStep) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.gaveUp = append(f.gaveUp, room+" "+s.String())
		},
		run: func(f func()) { f() },
	}
}

func (f *fakeOwnerEffects) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

func TestReconcileActsOnlyForOwnedRoomsOneStepAtATime(t *testing.T) {
	oldSettle, oldRetry := reconcileSettle, reconcileRetryAfter
	reconcileSettle, reconcileRetryAfter = time.Second, 3*time.Second
	t.Cleanup(func() { reconcileSettle, reconcileRetryAfter = oldSettle, oldRetry })
	clock := &fakeClock{t: time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)}
	logs := &reconcileLog{}
	s := newDesiredStore("", clock.now, logs.logf)
	starved := healthySpotify()
	starved.SpotifyState = "pause"
	var mu sync.Mutex
	haves := map[string]reconcileHave{"r0": starved, "r7": starved}
	rc := newReconciler(reconcileModeShadow, s, func(time.Time, map[string]desiredRoom) map[string]reconcileHave {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]reconcileHave{}
		for k, v := range haves {
			out[k] = v
		}
		return out
	})
	rc.now, rc.logf = clock.now, logs.logf
	fx := &fakeOwnerEffects{}
	rc.owners = newReconcileOwners([]string{"r0"}, fx.actions(), clock.now, logs.logf)
	s.command("r0", sourceSpotify, true, "room-control")
	s.command("r7", sourceSpotify, true, "room-control") // moves the wish: r0 is no longer wanted
	s.command("r0", sourceSpotify, true, "room-control")
	tick := func() { rc.evaluate(); clock.add(time.Second) }

	tick() // seen once: not a plan yet, nothing sent
	if len(fx.all()) != 0 {
		t.Fatalf("sent before the plan held: %v", fx.all())
	}
	for range 12 {
		tick()
	}
	sent := fx.all()
	want := []string{
		"r0 owntone_stop(spotify) why=starved_pause",
		"r0 owntone_stop(spotify) why=starved_pause",
		"r0 owntone_stop(spotify) why=starved_pause",
	}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent:\n%s\nwant:\n%s", strings.Join(sent, "\n"), strings.Join(want, "\n"))
	}
	if len(fx.gaveUp) != 1 || fx.gaveUp[0] != "r0 owntone_stop(spotify) why=starved_pause" {
		t.Fatalf("give-up = %v", fx.gaveUp)
	}
	c := rc.counters()
	if c.Mode != reconcileModeAct || c.Sent != 3 || c.Failed != 3 || c.GaveUp != 1 || c.Rooms["r0"].State != "gave_up" || c.Rooms["r0"].Owner != "reconciler" || c.Rooms["r7"].Owner != "" {
		t.Fatalf("counters = %+v", c)
	}
	if !strings.Contains(strings.Join(logs.all(), "\n"), "reconcile[r0] gave_up next=owntone_stop(spotify) why=starved_pause after 3 tries") {
		t.Fatalf("no give-up line:\n%s", strings.Join(logs.all(), "\n"))
	}

	// A new command is a new wish: the reconciler tries again; once healed it rests.
	fx.mu.Lock()
	fx.ok = true
	fx.mu.Unlock()
	s.volume("r0", 9, "room-control")
	tick()
	tick()
	mu.Lock()
	haves["r0"] = func() reconcileHave { h := healthySpotify(); h.SpotifyVolume = 9; return h }()
	mu.Unlock()
	for range 5 {
		tick()
	}
	if got := len(fx.all()); got != 4 {
		t.Fatalf("sends after the new wish = %d: %v", got, fx.all())
	}
	if st := rc.counters().Rooms["r0"].State; st != "idle" {
		t.Fatalf("state after healing = %s", st)
	}
}

func TestReconcileActHoldsWhatItMustNotSend(t *testing.T) {
	oldSettle := reconcileSettle
	reconcileSettle = 0
	t.Cleanup(func() { reconcileSettle = oldSettle })
	clock := &fakeClock{t: time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)}
	logs := &reconcileLog{}
	s := newDesiredStore("", clock.now, logs.logf)
	paused := healthySpotify()
	paused.EnginePlaying = false
	rc := newReconciler(reconcileModeShadow, s, func(time.Time, map[string]desiredRoom) map[string]reconcileHave {
		return map[string]reconcileHave{"r0": paused}
	})
	rc.now, rc.logf = clock.now, logs.logf
	fx := &fakeOwnerEffects{ok: true}
	rc.owners = newReconcileOwners([]string{"r0"}, fx.actions(), clock.now, logs.logf)
	s.command("r0", sourceSpotify, true, "room-control") // e.g. a stale wish after a restart
	for range 6 {
		rc.evaluate()
		clock.add(time.Second)
	}
	if len(fx.all()) != 0 {
		t.Fatalf("the reconciler resumed audio by itself: %v", fx.all())
	}
	holds := 0
	for _, line := range logs.all() {
		if strings.Contains(line, "holds next=librespot_play why=engine_paused (never_starts_audio)") {
			holds++
		}
	}
	if holds != 1 || rc.counters().Rooms["r0"].State != "holding" {
		t.Fatalf("hold logged %d times, state %s", holds, rc.counters().Rooms["r0"].State)
	}
}

// A Spotify track change is "paused" then "playing" within ~1 s (Green 2 Dec
// 06:34:34/35): in an owned room it is no command; a real pause is, after 2 s.
func TestTrackChangePauseIsNotACommand(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 2, 6, 34, 34, 0, time.UTC)}
	logs := &reconcileLog{}
	s := newDesiredStore("", clock.now, logs.logf)
	applyEngineEvent(s, "r0", "playing", glStatus{}, false, true)
	changes := s.changes.Load()

	applyEngineEvent(s, "r0", "paused", glStatus{}, false, true)
	if d := s.get("r0"); !d.Playing || !d.PausePending {
		t.Fatalf("after the pause: %+v", d)
	}
	if next := planReconcile(s.get("r0"), func() reconcileHave { h := healthySpotify(); h.EnginePlaying = false; return h }()); next.String() != "wait why=pause_debounce" {
		t.Fatalf("plan during the debounce = %s", next)
	}
	clock.add(900 * time.Millisecond)
	s.commitPauses()
	applyEngineEvent(s, "r0", "playing", glStatus{}, false, true)
	clock.add(3 * time.Second)
	s.commitPauses()
	if d := s.get("r0"); !d.Playing || d.PausePending || s.changes.Load() != changes {
		t.Fatalf("a track change changed the wish: %+v changes=%d", d, s.changes.Load()-changes)
	}

	// A real pause holds 2 s and then is the command.
	applyEngineEvent(s, "r0", "paused", glStatus{}, false, true)
	clock.add(1900 * time.Millisecond)
	s.commitPauses()
	if !s.get("r0").Playing {
		t.Fatal("paused before the debounce ended")
	}
	clock.add(100 * time.Millisecond)
	s.commitPauses()
	if d := s.get("r0"); d.Playing || d.PausePending {
		t.Fatalf("a 2 s pause is a command: %+v", d)
	}

	// An explicit command decides at once and drops a pending pause.
	applyEngineEvent(s, "r0", "playing", glStatus{}, false, true)
	applyEngineEvent(s, "r0", "paused", glStatus{}, false, true)
	s.command("r0", sourceSpotify, true, "room-control")
	clock.add(5 * time.Second)
	s.commitPauses()
	if !s.get("r0").Playing {
		t.Fatal("a pending pause overrode a newer command")
	}

	// Not owned (no debounce): today's behaviour, the pause is a command at once.
	other := newDesiredStore("", clock.now, logs.logf)
	applyEngineEvent(other, "r7", "playing", glStatus{}, false)
	applyEngineEvent(other, "r7", "paused", glStatus{}, false)
	if other.get("r7").Playing {
		t.Fatal("an unowned room's pause was debounced")
	}
}

// The default (single_owner empty) is today's behaviour: nothing is owned, no
// hook takes a path, and the reconciler stays in shadow mode.
func TestSingleOwnerOffIsToday(t *testing.T) {
	oldDir, oldStore := dataDir, store
	dataDir = t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() { dataDir, store = oldDir, oldStore; reconcileRunning.Store(nil) })
	if ids := readSingleOwner(); ids != nil {
		t.Fatalf("default single_owner = %v", ids)
	}
	for raw, want := range map[string]string{`{"single_owner":""}`: "", `{"single_owner":" r0 "}`: "r0", `{"single_owner":"r7, r0,r0"}`: "r0,r7"} {
		if err := os.WriteFile(filepath.Join(dataDir, "options.json"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(readSingleOwner(), ","); got != want {
			t.Fatalf("%s -> %q, want %q", raw, got, want)
		}
	}
	if newReconcileOwners(nil, reconcileActions{}, time.Now, t.Logf) != nil {
		t.Fatal("no rooms must mean no owner")
	}
	s := newDesiredStore("", time.Now, t.Logf)
	rc := newReconciler(reconcileModeShadow, s, func(time.Time, map[string]desiredRoom) map[string]reconcileHave {
		return map[string]reconcileHave{"r0": healthySpotify()}
	})
	rc.logf = t.Logf
	reconcileRunning.Store(rc)
	if reconcileStandsDown("watchdog", "r0") || reconcileStandsDown("bridge", "r0") || reconcileVolumeCommand("r0", 20) {
		t.Fatal("a hook took the owner's path without single_owner")
	}
	if c := rc.counters(); c.Mode != reconcileModeShadow || c.Owned != nil || c.Rooms["r0"].Owner != "" {
		t.Fatalf("counters = %+v", c)
	}
	// The watchdog still acts as before.
	reselects := 0
	w := newRoomWatchdog("r0", watchdogActions{
		observe: func() watchdogObservation {
			return watchdogObservation{Active: true, Playing: true, OutputID: "101", Known: true, State: "play"}
		},
		reselect: func(watchdogObservation) bool { reselects++; return true },
		rebind:   func(watchdogObservation) bool { return true },
		reset:    func() {},
		logf:     t.Logf,
	})
	clock := &fakeClock{t: time.Now()}
	w.act.now = clock.now
	for range 3 {
		w.tick()
		clock.add(time.Second)
	}
	if reselects != 1 {
		t.Fatalf("watchdog reselects without an owner = %d, want 1", reselects)
	}

	// With r0 owned, the same watchdog stands down.
	rc.owners = newReconcileOwners([]string{"r0"}, reconcileActions{run: func(f func()) { f() }}, time.Now, t.Logf)
	reselects = 0
	w2 := newRoomWatchdog("r0", w.act)
	for range 3 {
		w2.tick()
		clock.add(time.Second)
	}
	if reselects != 0 || !reconcileStandsDown("bridge", "r0") || reconcileStandsDown("bridge", "r7") {
		t.Fatalf("owned room: watchdog reselects = %d", reselects)
	}
}
