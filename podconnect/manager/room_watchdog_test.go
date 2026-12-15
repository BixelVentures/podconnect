package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// watchdogHarness drives a roomWatchdog with a manual clock.
type watchdogHarness struct {
	mu        sync.Mutex
	now       time.Time
	obs       watchdogObservation
	reselects int
	rebinds   int
	resets    int
	lines     []string
	advance   bool // OwnTone progress advances each tick (healthy audio)
}

func newWatchdogHarness(t *testing.T) (*watchdogHarness, *roomWatchdog) {
	t.Helper()
	h := &watchdogHarness{now: time.Unix(1_800_000_000, 0)}
	w := newRoomWatchdog("r0", watchdogActions{
		observe:  func() watchdogObservation { h.mu.Lock(); defer h.mu.Unlock(); return h.obs },
		reselect: func(watchdogObservation) bool { h.reselects++; return true },
		rebind:   func(watchdogObservation) bool { h.rebinds++; return true },
		reset:    func() { h.resets++ },
		now:      func() time.Time { return h.now },
		logf:     func(format string, args ...any) { h.lines = append(h.lines, fmt.Sprintf(format, args...)) },
	})
	return h, w
}

// run ticks the watchdog every watchdogTick for d.
func (h *watchdogHarness) run(w *roomWatchdog, d time.Duration) {
	for end := h.now.Add(d); !h.now.After(end); h.now = h.now.Add(watchdogTick) {
		if h.advance {
			h.obs.ProgressMS += watchdogTick.Milliseconds()
		}
		w.tick()
	}
}

func playingObs() watchdogObservation {
	return watchdogObservation{Active: true, Playing: true, OutputID: "47226606268305", Known: true, Selected: true, State: "play"}
}

func TestWatchdogRequiresExactOutputBeforeRecovery(t *testing.T) {
	primary, _ := resetRooms(t, "")
	// Discovery sees 101, while Spotify is routed to room r6 (106).
	server := httptest.NewServer((&fakeSpotifyOwnTone{selected: true}).handler())
	t.Cleanup(server.Close)
	primary.OwnTone = server.URL
	rt := &roomRuntime{room: primary}
	rt.live.set(glStatus{Active: true, SelAlias: 2})
	h, w := newWatchdogHarness(t)
	h.obs = observeRoomWatchdog(rt)
	if h.obs.OutputID != "106" || !h.obs.Playing || h.obs.Excluded {
		t.Fatalf("wrong route in fixture: %+v", h.obs)
	}
	h.run(w, 32*time.Second)
	if h.obs.Known || h.reselects+h.rebinds+h.resets != 0 {
		t.Fatalf("treated another HomePod as the target: %+v %v", h.obs, h.lines)
	}
	// A recent process-wide 409 cannot identify this missing HomePod.
	h.obs.Busy = true
	h.run(w, 32*time.Second)
	if h.reselects+h.rebinds+h.resets != 0 {
		t.Fatalf("acted on a 409 without a known output: %v", h.lines)
	}
	rt.live.set(glStatus{Active: true, SelAlias: 1})
	if obs := observeRoomWatchdog(rt); obs.OutputID != "101" || !obs.Known || !obs.Selected {
		t.Fatalf("missed the discovered output: %+v", obs)
	}
}

func TestWatchdogOutputChangeStartsFreshIncident(t *testing.T) {
	h, w := newWatchdogHarness(t)
	h.obs = playingObs()
	h.obs.Selected = false
	h.run(w, 28*time.Second)
	if h.reselects != 2 || h.rebinds != 1 || h.resets != 0 {
		t.Fatalf("first output did not reach rebind: %v", h.lines)
	}
	h.obs.OutputID = "106"
	h.run(w, 0)
	if h.resets != 0 || h.reselects != 2 {
		t.Fatalf("second output inherited the first output's escalation: %v", h.lines)
	}
	h.run(w, 0)
	if h.reselects != 3 || h.rebinds != 1 || h.resets != 0 {
		t.Fatalf("new output did not get its own selection tick: %v", h.lines)
	}
}

func TestWatchdogOutputChangeRestartsProgressClocks(t *testing.T) {
	h, w := newWatchdogHarness(t)
	h.obs = playingObs()
	h.obs.EmitKnown = true
	h.run(w, 6*time.Second)
	h.obs.OutputID = "106"
	h.run(w, 0)
	if !w.since.IsZero() {
		t.Fatalf("same initial counters on a different speaker looked stalled: %v", h.lines)
	}
	h.advance = true
	h.run(w, 0)
	if !w.since.IsZero() {
		t.Fatalf("new output inherited old RTP stall: %v", h.lines)
	}
}

// Green 2026-11-27: after a source starve the output stayed owned
// (start_gate_or_writer); OwnTone's bound-state answered 409 every 2 s and
// every start, pause and phone transfer failed until the add-on restarted.
// The watchdog must re-select/re-bind after ~10 s and reset the room's
// engines after ~30 s, once, then not again within 5 minutes.
func TestWatchdogHealsStuckTransportOwner(t *testing.T) {
	h, w := newWatchdogHarness(t)
	h.obs = playingObs()
	h.advance = true
	h.obs.Busy = true
	h.run(w, 8*time.Second)
	if h.reselects+h.rebinds+h.resets != 0 {
		t.Fatalf("acted before 10 s: %v", h.lines)
	}
	h.run(w, 4*time.Second)
	if h.rebinds != 1 || h.reselects != 1 || h.resets != 0 {
		t.Fatalf("no single re-select/re-bind after 10 s: %v", h.lines)
	}
	h.run(w, 20*time.Second)
	if h.resets != 1 || h.rebinds != 1 {
		t.Fatalf("no single engine reset after 30 s: resets=%d %v", h.resets, h.lines)
	}
	h.run(w, 60*time.Second)
	if h.resets != 1 || h.rebinds != 1 {
		t.Fatalf("watchdog repeated within one violation: %v", h.lines)
	}
	// Healed, then stuck again within 5 minutes: re-select again, no reset.
	h.obs.Busy = false
	h.run(w, 4*time.Second)
	h.obs.Busy = true
	h.run(w, 40*time.Second)
	if h.resets != 1 || h.rebinds != 2 {
		t.Fatalf("reset repeated within 5 minutes: resets=%d rebinds=%d", h.resets, h.rebinds)
	}
	h.obs.Busy = false
	h.run(w, 5*time.Minute)
	h.obs.Busy = true
	h.run(w, 40*time.Second)
	if h.resets != 2 {
		t.Fatalf("no reset after 5 minutes: %d", h.resets)
	}
	for _, line := range h.lines {
		if !strings.HasPrefix(line, "watchdog[r0]: ") {
			t.Fatalf("unclear log line %q", line)
		}
	}
}

// A source starve during a start (OwnTone "plays" but its progress stands
// still while the engine reports playing) must not leave the output owned:
// the watchdog re-binds and then releases the owner by resetting the engines.
func TestWatchdogSourceStarveDuringStartReleasesOwner(t *testing.T) {
	h, w := newWatchdogHarness(t)
	h.obs = playingObs()
	h.advance = true // healthy progress
	h.run(w, 20*time.Second)
	if h.rebinds+h.resets != 0 {
		t.Fatal("acted on healthy playback")
	}
	// The source starves: progress freezes.
	h.advance = false
	h.run(w, 50*time.Second)
	if h.rebinds != 1 || h.resets != 1 {
		t.Fatalf("starved start not healed: rebinds=%d resets=%d %v", h.rebinds, h.resets, h.lines)
	}
}

// The watchdog never starts audio: with nothing playing, or with the room
// held by radio, a test tone, a duck or a release, it never acts.
func TestWatchdogNeverActsWhenNothingPlaysOrRoomIsHeld(t *testing.T) {
	for name, obs := range map[string]watchdogObservation{
		"idle":             {},
		"paused":           {Active: true, OutputID: "1", Known: true},
		"paused and busy":  {Active: true, Busy: true, OutputID: "1", Known: true},
		"radio or release": {Active: true, Playing: true, Excluded: true, Busy: true, OutputID: "1", Known: true},
		"outputs unknown":  {Active: true, Playing: true, OutputID: "1"},
	} {
		t.Run(name, func(t *testing.T) {
			h, w := newWatchdogHarness(t)
			h.obs = obs
			h.run(w, 10*time.Minute)
			if h.reselects+h.rebinds+h.resets != 0 {
				t.Fatalf("acted without playback: %v", h.lines)
			}
		})
	}
}

func TestBoundStateBusySignalNeedsFreshConflicts(t *testing.T) {
	var s boundStateSignal
	now := time.Unix(1_800_000_000, 0)
	s.observe(http.StatusConflict, now)
	if !s.busy(now.Add(2 * time.Second)) {
		t.Fatal("fresh 409 not busy")
	}
	if s.busy(now.Add(watchdogBusyFresh + time.Second)) {
		t.Fatal("stale 409 still busy")
	}
	s.observe(http.StatusConflict, now.Add(10*time.Second))
	s.observe(http.StatusOK, now.Add(11*time.Second))
	if s.busy(now.Add(11 * time.Second)) {
		t.Fatal("2xx did not clear busy")
	}
}

// fakeSpotifyOwnTone is Spotify's OwnTone for the handover test: one HomePod
// output that the radio's AirPlay teardown can deselect.
type fakeSpotifyOwnTone struct {
	mu       sync.Mutex
	selected bool
	volume   int
}

func (f *fakeSpotifyOwnTone) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/outputs":
			_ = json.NewEncoder(w).Encode(map[string]any{"outputs": []map[string]any{{"id": "101", "name": "Køkken HomePod", "type": "AirPlay 2", "selected": f.selected, "volume": f.volume}}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/player/volume":
			fmt.Sscan(r.URL.Query().Get("volume"), &f.volume)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/api/outputs/set":
			var body struct {
				Outputs []string `json:"outputs"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.selected = len(body.Outputs) == 1 && body.Outputs[0] == "101"
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// Green 2026-11-27 15:16: Spotify took Køkkenalrum from the radio, then
// "radio: stopped because Spotify took the speaker" — and Spotify's OwnTone
// showed the output selected:false while Spotify played on with no sound.
// Stopping the radio must never touch Spotify's output, and while Spotify
// plays, the selection tick re-selects the room's saved output within ~2 s,
// at its start level.
func TestRadioToSpotifyHandoverKeepsSpotifyOutputSelected(t *testing.T) {
	oldDir, oldStore := dataDir, store
	dataDir = t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() { dataDir, store = oldDir, oldStore })
	p, radio, spotify := newTestRadio(t)
	if err := radioStart(t, p, "a1", "p3", "r0", nil); err != nil {
		t.Fatal(err)
	}
	spotifyOwnTone := &fakeSpotifyOwnTone{selected: true, volume: 60}
	server := httptest.NewServer(spotifyOwnTone.handler())
	t.Cleanup(server.Close)

	// Spotify takes the speaker; the bridge's hook stops the radio.
	spotify.mu.Lock()
	spotify.route, spotify.playing, spotify.session = "r0", true, true
	spotify.mu.Unlock()
	if !p.yield(context.Background(), "r0") {
		t.Fatal("radio did not yield to Spotify")
	}
	if p.playingOn("r0") {
		t.Fatal("radio still plays on Spotify's speaker")
	}
	radio.mu.Lock()
	radioSelected := len(radio.selected)
	radio.mu.Unlock()
	if radioSelected != 0 {
		t.Fatal("radio kept the speaker")
	}
	// The radio's AirPlay teardown drops Spotify's HomePod session.
	spotifyOwnTone.mu.Lock()
	spotifyOwnTone.selected = false
	spotifyOwnTone.mu.Unlock()

	now := time.Unix(1_800_000_000, 0)
	w := newRoomWatchdog("r0", watchdogActions{
		observe: func() watchdogObservation {
			obs := watchdogObservation{Active: true, Playing: true, OutputID: "101", State: "play", ProgressMS: now.UnixMilli()}
			if p.playingOn("r0") {
				obs.Excluded = true
			}
			devs, ok := fetchOutputsFrom(server.URL)
			obs.Known = ok && len(devs) == 1
			obs.Selected = obs.Known && devs[0].Selected
			return obs
		},
		reselect: func(obs watchdogObservation) bool { return watchdogReselect(server.URL, obs.OutputID) },
		rebind:   func(watchdogObservation) bool { return false },
		reset:    func() { t.Fatal("handover needed an engine reset") },
		now:      func() time.Time { return now },
		logf:     func(string, ...any) {},
	})
	for i := 0; i < 3; i++ {
		w.tick()
		now = now.Add(watchdogTick)
	}
	spotifyOwnTone.mu.Lock()
	defer spotifyOwnTone.mu.Unlock()
	if !spotifyOwnTone.selected {
		t.Fatal("Spotify's output stayed deselected after the radio handover")
	}
	if spotifyOwnTone.volume > startVolumePercent {
		t.Fatalf("re-selected loud: %d%%", spotifyOwnTone.volume)
	}
}

func TestWatchdogRechecksPausedOutputDuringStart(t *testing.T) {
	h, w := newWatchdogHarness(t)
	defer setRoomSoundFault("r0", "")
	h.obs = playingObs()
	h.obs.State = "pause"
	h.obs.Emission = "open"
	h.obs.EmitKnown = true
	h.obs.Emitted = 30
	w.tick()
	if roomSoundFault("r0") != "output_not_streaming" {
		t.Fatal("engine alone must not confirm sound")
	}
	if w.nextTick() > 250*time.Millisecond || w.nextTick() <= 0 {
		t.Fatalf("stale startup fault held for %v", w.nextTick())
	}
	h.now = h.now.Add(w.nextTick())
	h.obs.State = "play"
	h.obs.ProgressMS = 212
	h.obs.Emitted += 10
	w.tick()
	if roomSoundFault("r0") != "" || w.nextTick() != watchdogTick {
		t.Fatal("verified output must clear the fault and return to normal cadence")
	}
	h.obs.State = "pause"
	w.tick()
	h.now = h.now.Add(watchdogTick)
	w.tick()
	if roomSoundFault("r0") != "output_not_streaming" || w.nextTick() != watchdogTick || h.reselects+h.rebinds+h.resets != 0 {
		t.Fatal("a persistent stall must remain visible without an early recovery action")
	}
}
