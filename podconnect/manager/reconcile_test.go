package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// healthy is a room that plays Spotify exactly as wanted: the base every row varies.
func healthySpotify() reconcileHave {
	return reconcileHave{
		Known: true, EngineActive: true, EnginePlaying: true, EngineHere: true,
		SpotifyState: "play", SpotifyOutput: "101", SpotifyHere: true, SpotifyVolume: 8,
		PCMMeasured: true, RadioKnown: true, RadioOutput: "101", RadioVolume: -1,
	}
}

func healthyRadio() reconcileHave {
	return reconcileHave{
		Known: true, SpotifyState: "stop", SpotifyOutput: "101", SpotifyVolume: 8,
		RadioKnown: true, RadioHere: true, RadioOutput: "101", RadioSelected: true, RadioState: "play", RadioVolume: 8,
	}
}

func TestReconcilePlannerTable(t *testing.T) {
	spotifyOn := desiredRoom{Source: sourceSpotify, Playing: true, Volume: 8}
	spotifyOff := desiredRoom{Source: sourceSpotify, Playing: false, Volume: 8}
	radioOn := desiredRoom{Source: sourceRadio, Playing: true, Volume: 8}
	radioOff := desiredRoom{Source: sourceRadio, Playing: false, Volume: 8}
	with := func(base reconcileHave, change func(*reconcileHave)) reconcileHave {
		change(&base)
		return base
	}
	cases := []struct {
		name string
		want desiredRoom
		have reconcileHave
		next string
	}{
		// Nothing wanted: hands off, whatever plays.
		{"none wants nothing", noDesire(), healthySpotify(), "none"},
		{"none ignores a starved pipe", noDesire(), with(healthySpotify(), func(h *reconcileHave) { h.SpotifyState = "pause" }), "none"},
		{"held by a voice duck", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.Hold = "duck" }), "wait why=duck"},
		{"OwnTone not read yet", spotifyOn, reconcileHave{}, "wait why=unobserved"},
		{"spotify plays as wanted", spotifyOn, healthySpotify(), "none"},

		// K1: one owner, exactly the room's output on the one OwnTone.
		{"K1 wrong output selected", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyHere, h.SpotifyOthers = false, []string{"226915153478190"} }), "select_output(spotify,out=101) why=wrong_output"},
		{"K1 a second output selected", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyOthers = []string{"226915153478190"} }), "deselect_output(spotify,out=226915153478190) why=wrong_output"},
		{"K1 room's HomePod not listed", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyOutput, h.SpotifyHere = "", false }), "wait why=output_missing"},

		// K2: a starved pipe left on pause is stopped, then played; pause is stop.
		{"K2 starved pause while wanted playing", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyState = "pause" }), "owntone_stop(spotify) why=starved_pause"},
		{"K2 stopped OwnTone while wanted playing", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyState = "stop" }), "owntone_play(spotify) why=output_stopped"},
		{"K2 engine paused while wanted playing", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.EnginePlaying = false }), "librespot_play why=engine_paused"},
		{"K2 pause wanted, engine still plays", spotifyOff, healthySpotify(), "librespot_pause why=paused_wanted"},
		{"K2 pause wanted, OwnTone still plays", spotifyOff, with(healthySpotify(), func(h *reconcileHave) { h.EnginePlaying = false }), "owntone_stop(spotify) why=paused_wanted"},
		{"K2 pause wanted, pipe left on pause", spotifyOff, with(healthySpotify(), func(h *reconcileHave) { h.EnginePlaying, h.SpotifyState = false, "pause" }), "owntone_stop(spotify) why=starved_pause"},
		{"K2 pause wanted and stopped", spotifyOff, with(healthySpotify(), func(h *reconcileHave) { h.EnginePlaying, h.SpotifyState = false, "stop" }), "none"},

		// K3: two senders for one HomePod.
		{"K3 radio plays where Spotify is wanted", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.RadioHere = true }), "radio_stop why=two_senders"},
		{"K3 radio holds the HomePod where Spotify is wanted", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.RadioSelected = true }), "deselect_output(radio,out=101) why=two_senders"},
		{"K3 Spotify engine plays where radio is wanted", radioOn, with(healthyRadio(), func(h *reconcileHave) { h.EngineActive, h.EnginePlaying, h.EngineHere = true, true, true }), "librespot_pause why=two_senders"},
		{"K3 Spotify's OwnTone holds the HomePod where radio is wanted", radioOn, with(healthyRadio(), func(h *reconcileHave) { h.SpotifyHere, h.SpotifyState = true, "pause" }), "owntone_stop(spotify) why=two_senders"},
		{"K3 radio stopped where it is wanted", radioOn, with(healthyRadio(), func(h *reconcileHave) { h.RadioHere = false }), "radio_play why=radio_stopped"},
		{"K3 radio plays where it is not wanted", radioOff, healthyRadio(), "radio_stop why=paused_wanted"},
		{"radio plays as wanted", radioOn, healthyRadio(), "none"},
		{"radio on the wrong output", radioOn, with(healthyRadio(), func(h *reconcileHave) { h.RadioSelected = false }), "select_output(radio,out=101) why=wrong_output"},
		{"radio starved on pause", radioOn, with(healthyRadio(), func(h *reconcileHave) { h.RadioState = "pause" }), "owntone_stop(radio) why=starved_pause"},

		// K4: stale state: "playing" without sound, a lost session, an old route.
		{"K4 engine plays, no PCM for 3 s", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.PCMStill = 3 * time.Second }), "librespot_load why=no_pcm"},
		{"K4 PCM gap under 3 s is not stale", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.PCMStill = 2 * time.Second }), "none"},
		{"K4 PCM unmeasured is never stale", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.PCMMeasured, h.PCMStill = false, time.Minute }), "none"},
		{"K4 Spotify session gone", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.EngineActive, h.EnginePlaying, h.EngineHere = false, false, false }), "librespot_load why=no_session"},
		{"K4 engine still routed to another room", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.EngineHere = false }), "wait why=engine_in_other_room"},
		{"K4 radio progress frozen", radioOn, with(healthyRadio(), func(h *reconcileHave) { h.RadioStill = 3 * time.Second }), "owntone_stop(radio) why=no_progress"},

		// Volume: observed == desired within the bridge tolerance.
		{"volume drifted", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyVolume = 19 }), "set_volume(spotify,out=101,8) why=volume"},
		{"volume within tolerance", spotifyOn, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyVolume = 10 }), "none"},
		{"no volume wish", desiredRoom{Source: sourceSpotify, Playing: true, Volume: -1}, with(healthySpotify(), func(h *reconcileHave) { h.SpotifyVolume = 60 }), "none"},
		{"radio volume drifted", radioOn, with(healthyRadio(), func(h *reconcileHave) { h.RadioVolume = 30 }), "set_volume(radio,out=101,8) why=volume"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := planReconcile(c.want, c.have).String(); got != c.next {
				t.Fatalf("want=%s have=%s\nnext = %q, expected %q", c.want, c.have, got, c.next)
			}
		})
	}
}

// fakeClock is a settable now.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type reconcileLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *reconcileLog) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *reconcileLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

func TestDesiredStatePersistsAtomically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reconcile_desired.json")
	clock := &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	logs := &reconcileLog{}
	s := newDesiredStore(path, clock.now, logs.logf)
	s.command("r0", sourceSpotify, true, "room-control")
	s.volume("r0", 8, "room-control")
	s.command("r7", sourceRadio, false, "radio")

	again := newDesiredStore(path, clock.now, logs.logf)
	if got := again.get("r0"); got.String() != "spotify/playing/vol=8" || !got.Since.Equal(clock.now()) {
		t.Fatalf("r0 after reload = %+v", got)
	}
	if got := again.get("r7").String(); got != "radio/paused/vol=-" {
		t.Fatalf("r7 after reload = %s", got)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temporary file left behind: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("files in /data: %d, want the one desired-state file", len(entries))
	}

	// An unchanged command writes nothing and logs nothing.
	before := len(logs.all())
	s.command("r0", sourceSpotify, true, "spotify")
	s.volume("r0", 8, "spotify")
	if len(logs.all()) != before || s.changes.Load() != 3 {
		t.Fatalf("an unchanged command was recorded: %v", logs.all()[before:])
	}

	// A damaged file or an unknown source starts with no wishes, never an error.
	if err := os.WriteFile(path, []byte(`{"r0":{"source":"airplay","playing":true,"volume":5}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := newDesiredStore(path, clock.now, logs.logf).get("r0").String(); got != "none" {
		t.Fatalf("unknown source loaded as %s", got)
	}
	if err := os.WriteFile(path, []byte(`{not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := newDesiredStore(path, clock.now, logs.logf).get("r0").String(); got != "none" {
		t.Fatalf("damaged file loaded as %s", got)
	}
}

func TestDesiredStateLastCommandWins(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	logs := &reconcileLog{}
	s := newDesiredStore(filepath.Join(t.TempDir(), "d.json"), clock.now, logs.logf)

	// One engine: Spotify started in Fridas no longer plays in the kitchen.
	s.command("r0", sourceSpotify, true, "room-control")
	s.command("r7", sourceSpotify, true, "room-switch")
	if got := s.get("r0").String(); got != "spotify/paused/vol=-" {
		t.Fatalf("r0 = %s, want paused after the move", got)
	}
	// A radio start in the kitchen wins; the Spotify pause it causes does not undo it.
	s.command("r0", sourceRadio, true, "radio")
	applyEngineEvent(s, "r0", "paused", glStatus{}, false)
	if got := s.get("r0").String(); got != "radio/playing/vol=-" {
		t.Fatalf("r0 = %s, the engine's pause undid the radio start", got)
	}
	// The Spotify app pressing play in the kitchen is the newest command.
	applyEngineEvent(s, "r0", "playing", glStatus{}, false)
	applyEngineEvent(s, "r0", "volume", glStatus{HasVol: true, VolPct: 12}, false)
	applyEngineEvent(s, "r0", "volume", glStatus{HasVol: true, VolPct: 4}, true) // a duck is no wish
	if got := s.get("r0").String(); got != "spotify/playing/vol=12" {
		t.Fatalf("r0 = %s", got)
	}
	// Radio action and room-control shapes.
	reconcileRunning.Store(newReconciler(reconcileModeShadow, s, nil))
	t.Cleanup(func() { reconcileRunning.Store(nil) })
	vol := 20
	desiredFromRadio(radioCommand{Action: "start", VolumePercent: &vol}, &Room{ID: "r6"}, radioState{})
	desiredFromRadio(radioCommand{Action: "move"}, &Room{ID: "r7"}, radioState{TargetID: "r6"})
	if a, b := s.get("r6").String(), s.get("r7").String(); a != "radio/paused/vol=20" || b != "radio/playing/vol=-" {
		t.Fatalf("after move r6=%s r7=%s", a, b)
	}
	desiredFromRoomControl("r7", "pause", nil, true)
	five := 5
	desiredFromRoomControl("r0", "volume", &five, false)
	if a, b := s.get("r7").String(), s.get("r0").String(); a != "radio/paused/vol=-" || b != "spotify/playing/vol=5" {
		t.Fatalf("after room-control r7=%s r0=%s", a, b)
	}
}

func TestDesiredStateReturnsToNoneAfterTenQuietMinutes(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	logs := &reconcileLog{}
	path := filepath.Join(t.TempDir(), "d.json")
	s := newDesiredStore(path, clock.now, logs.logf)
	s.command("r0", sourceSpotify, true, "room-control")
	s.command("r0", sourceSpotify, false, "room-control")
	s.command("r7", sourceSpotify, true, "room-switch") // playing never expires
	s.volume("r0", 9, "homepod")                        // a volume does not restart the clock

	clock.add(reconcileIdleReset - time.Second)
	s.expire()
	if got := s.get("r0").String(); got != "spotify/paused/vol=9" {
		t.Fatalf("r0 reset early: %s", got)
	}
	clock.add(time.Second)
	s.expire()
	if got := s.get("r0").String(); got != "none" {
		t.Fatalf("r0 after 10 quiet minutes = %s, want none", got)
	}
	clock.add(time.Hour)
	s.expire()
	if got := s.get("r7").String(); got != "spotify/playing/vol=-" {
		t.Fatalf("a playing room expired: %s", got)
	}
	if got := newDesiredStore(path, clock.now, logs.logf).get("r0").String(); got != "none" {
		t.Fatalf("the reset was not persisted: %s", got)
	}
	if !strings.Contains(strings.Join(logs.all(), "\n"), "reconcile[r0] desired=none by=idle_10min") {
		t.Fatalf("no reset line in %v", logs.all())
	}
}

func TestReconcileLogsOneLinePerPlanChange(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	logs := &reconcileLog{}
	s := newDesiredStore("", clock.now, logs.logf)
	have := healthySpotify()
	var mu sync.Mutex
	rc := newReconciler(reconcileModeShadow, s, func(time.Time, map[string]desiredRoom) map[string]reconcileHave {
		mu.Lock()
		defer mu.Unlock()
		return map[string]reconcileHave{"r0": have}
	})
	rc.now, rc.logf = clock.now, logs.logf
	set := func(change func(*reconcileHave)) { mu.Lock(); have = healthySpotify(); change(&have); mu.Unlock() }
	tick := func() { rc.evaluate(); clock.add(time.Second) }

	s.command("r0", sourceSpotify, true, "room-control")
	s.volume("r0", 8, "room-control")
	set(func(h *reconcileHave) { h.SpotifyState = "pause" })
	tick() // seen once: not yet a plan
	set(func(h *reconcileHave) { h.SpotifyState = "play" })
	tick() // the 200 ms bridge fixed it: never logged
	set(func(h *reconcileHave) { h.SpotifyState = "pause" })
	tick()
	tick()
	tick()
	tick()
	set(func(h *reconcileHave) {})
	tick()
	tick()
	var plans []string
	for _, line := range logs.all() {
		if strings.Contains(line, " next=") {
			plans = append(plans, line)
		}
	}
	want := []string{
		"reconcile[r0] want=spotify/playing/vol=8 have=engine=playing@here ot=pause out=here pcm=flowing vol=8 radio=- next=owntone_stop(spotify) why=starved_pause",
		"reconcile[r0] want=spotify/playing/vol=8 have=engine=playing@here ot=play out=here pcm=flowing vol=8 radio=- next=none",
	}
	if strings.Join(plans, "\n") != strings.Join(want, "\n") {
		t.Fatalf("plan lines:\n%s\nwant:\n%s", strings.Join(plans, "\n"), strings.Join(want, "\n"))
	}
	c := rc.counters()
	if c.PlanChanges != 2 || c.WouldAct != 1 || c.Sent != 0 || c.Rooms["r0"].Next != "none" {
		t.Fatalf("counters = %+v", c)
	}

	// An action the watchdog took is logged in the same format.
	rc.did("r0", reconcileStep{Kind: "select_output", Player: playerSpotify, Output: "101"}, "watchdog", true)
	last := logs.all()[len(logs.all())-1]
	if last != "reconcile[r0] want=spotify/playing/vol=8 have=engine=playing@here ot=play out=here pcm=flowing vol=8 radio=- did=select_output(spotify,out=101) by=watchdog ok=true" {
		t.Fatalf("did line = %q", last)
	}
	if rc.counters().Actual != 1 {
		t.Fatal("the watchdog's action was not counted")
	}
}

func TestOwnToneCacheReadsOnlyWhenNotified(t *testing.T) {
	var reads atomic.Int32
	volume := 8
	var mu sync.Mutex
	c := registerOwnToneCache(39999, playerSpotify, "http://owntone")
	t.Cleanup(func() { owntoneCaches.mu.Lock(); delete(owntoneCaches.byPort, 39999); owntoneCaches.mu.Unlock() })
	c.readOutputs = func(string) ([]device, bool) {
		reads.Add(1)
		mu.Lock()
		defer mu.Unlock()
		return []device{{ID: "101", Name: "Køkken HomePod", Selected: true, volume: volume, hasVolume: true}}, true
	}
	c.readPlayer = func(string) (string, int64) { return "play", 1000 }
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if v, _ := c.current(now, false); !v.read || v.state != "play" || reads.Load() != 1 {
		t.Fatalf("first read: %+v reads=%d", v, reads.Load())
	}
	c.current(now.Add(time.Second), false)
	c.current(now.Add(2*time.Second), false)
	if reads.Load() != 1 {
		t.Fatalf("read without a notification: %d reads", reads.Load())
	}
	// A player notification reads again; nothing is a volume change.
	owntoneNotified(39999, []byte(`{"notify":["player"]}`))
	mu.Lock()
	volume = 19
	mu.Unlock()
	if _, changed := c.current(now.Add(3*time.Second), false); reads.Load() != 2 || len(changed) != 0 {
		t.Fatalf("player notification: reads=%d changed=%v", reads.Load(), changed)
	}
	// A volume notification reports the output whose level changed.
	owntoneNotified(39999, []byte(`{"notify":["volume"]}`))
	mu.Lock()
	volume = 12
	mu.Unlock()
	if _, changed := c.current(now.Add(4*time.Second), false); len(changed) != 1 || changed[0].ID != "101" || changed[0].volume != 12 {
		t.Fatalf("volume notification: changed=%v", changed)
	}
	// Without notifications the view is renewed only when it is too old.
	c.current(now.Add(4*time.Second+reconcileCacheMaxAge), false)
	if reads.Load() != 4 {
		t.Fatalf("an old view was not renewed: %d reads", reads.Load())
	}
}

// The production observation of a kitchen start whose audio went to Fridas'
// HomePod (K1): shadow mode plans the selection, logs it and sends nothing to
// the engine or OwnTone. A press on the HomePod's volume becomes the wish.
func TestReconcileShadowSendsNothing(t *testing.T) {
	oldDir, oldStore, oldMgr, oldTransport, oldSettle := dataDir, store, mgr, http.DefaultTransport, reconcileSettle
	dataDir = t.TempDir()
	store = newRoomStore()
	reconcileSettle = 0
	t.Cleanup(func() {
		dataDir, store, mgr, http.DefaultTransport, reconcileSettle = oldDir, oldStore, oldMgr, oldTransport, oldSettle
		reconcileRunning.Store(nil)
	})
	rooms := `{"next_idx":8,"rooms":[` +
		`{"id":"r0","idx":0,"name":"Køkkenalrum","homepod_name":"Køkken HomePod","homepod_id":"101","released":false},` +
		`{"id":"r7","idx":7,"name":"Fridas","homepod_name":"Fridas HomePod","homepod_id":"226915153478190","released":false}]}`
	if err := os.WriteFile(filepath.Join(dataDir, "rooms.json"), []byte(rooms), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	kitchenVolume := 8
	var sent atomic.Int32
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{}`
		switch {
		case r.Method != http.MethodGet:
			sent.Add(1)
			t.Errorf("shadow mode sent %s %s", r.Method, r.URL.Path)
		case r.URL.Path == "/api/outputs":
			mu.Lock()
			body = fmt.Sprintf(`{"outputs":[{"id":"101","name":"Køkken HomePod","type":"AirPlay 2","selected":false,"volume":%d},{"id":"226915153478190","name":"Fridas HomePod","type":"AirPlay 2","selected":true,"volume":30}]}`, kitchenVolume)
			mu.Unlock()
		case r.URL.Path == "/api/player":
			body = `{"state":"play","item_progress_ms":1000}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	primary := roomByID("r0")
	rt := &roomRuntime{room: primary}
	rt.live.set(glStatus{Active: true, SelAlias: 1})
	mgr = &roomManager{runtimes: map[string]*roomRuntime{"r0": rt}}

	logs := &reconcileLog{}
	cache := registerOwnToneCache(primary.OTWSPort, playerSpotify, primary.OwnTone)
	t.Cleanup(func() {
		owntoneCaches.mu.Lock()
		delete(owntoneCaches.byPort, primary.OTWSPort)
		owntoneCaches.mu.Unlock()
	})
	obs := &reconcileObserver{spotify: cache}
	desired := newDesiredStore(desiredPath(), time.Now, logs.logf)
	rc := newReconciler(reconcileModeShadow, desired, obs.observe)
	rc.logf = logs.logf
	reconcileRunning.Store(rc)

	desiredFromRoomControl("r0", "resume", nil, false)
	rc.evaluate()

	// The HomePod's own button: OwnTone notifies a volume change.
	mu.Lock()
	kitchenVolume = 14
	mu.Unlock()
	owntoneNotified(primary.OTWSPort, []byte(`{"notify":["volume"]}`))
	rc.evaluate()

	text := strings.Join(logs.all(), "\n")
	for _, want := range []string{
		"reconcile[r0] desired=spotify/playing/vol=- by=room-control",
		"reconcile[r0] want=spotify/playing/vol=- have=engine=playing@here ot=play out=off+1 pcm=- vol=8 radio=- next=select_output(spotify,out=101) why=wrong_output",
		"reconcile[r0] desired=spotify/playing/vol=14 by=homepod",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if sent.Load() != 0 {
		t.Fatalf("shadow mode sent %d commands", sent.Load())
	}
	c := rc.counters()
	if c.Mode != reconcileModeShadow || c.WouldAct == 0 || c.Sent != 0 || c.Rooms["r0"].Next != "select_output(spotify,out=101) why=wrong_output" {
		t.Fatalf("counters = %+v", c)
	}
	raw, _ := json.Marshal(stateResp{Reconcile: c})
	if !strings.Contains(string(raw), `"reconcile":{"mode":"shadow"`) {
		t.Fatalf("/api/state shape: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "reconcile_desired.json")); err != nil {
		t.Fatalf("desired state not persisted in /data: %v", err)
	}
}

func TestReconcileModeOption(t *testing.T) {
	oldDir := dataDir
	dataDir = t.TempDir()
	t.Cleanup(func() { dataDir = oldDir })
	if got := readReconcileMode(); got != reconcileModeShadow {
		t.Fatalf("default = %s", got)
	}
	for raw, want := range map[string]string{`{"reconcile_mode":"off"}`: reconcileModeOff, `{"reconcile_mode":"shadow"}`: reconcileModeShadow, `{"reconcile_mode":"enforce"}`: reconcileModeShadow} {
		if err := os.WriteFile(filepath.Join(dataDir, "options.json"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := readReconcileMode(); got != want {
			t.Fatalf("%s -> %s, want %s", raw, got, want)
		}
	}
	// Off: no reconciler, and the hooks record nothing.
	if rc := startReconciler(reconcileModeOff, make(chan struct{})); rc != nil || reconcileRunning.Load() != nil {
		t.Fatal("reconcile_mode off started a reconciler")
	}
	desiredCommand("r0", sourceSpotify, true, "room-control")
	reconcileDid("r0", "select_output", playerSpotify, "101", "watchdog", true)
	if _, err := os.Stat(filepath.Join(dataDir, "reconcile_desired.json")); !os.IsNotExist(err) {
		t.Fatal("off mode wrote desired state")
	}
}

// The Native route has no alias: the Spotify app's play, pause and volume are the
// wish of the room whose engine reported them (live on Green, 0 wishes were
// recorded while the kitchen played, because the room came back empty).
func TestEngineEventNativeRouteUsesEngineRoom(t *testing.T) {
	oldDir, oldStore := dataDir, store
	dataDir = t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() { dataDir, store = oldDir, oldStore })
	s := newDesiredStore(filepath.Join(t.TempDir(), "d.json"), time.Now, func(string, ...any) {})
	reconcileRunning.Store(newReconciler(reconcileModeShadow, s, nil))
	t.Cleanup(func() { reconcileRunning.Store(nil) })
	desiredFromEngineEvent("playing", glStatus{}, "r6")
	desiredFromEngineEvent("volume", glStatus{HasVol: true, VolPct: 9}, "r6")
	if got := s.get("r6").String(); got != "spotify/playing/vol=9" {
		t.Fatalf("r6 = %s, want spotify/playing/vol=9", got)
	}
	desiredFromEngineEvent("paused", glStatus{}, "r6")
	if got := s.get("r6").String(); got != "spotify/paused/vol=9" {
		t.Fatalf("r6 = %s, want spotify/paused/vol=9", got)
	}
}
