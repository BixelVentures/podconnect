package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func alwaysWanted() (bool, string) { return true, "" }

// healFixture: a fresh engine, the kitchen room and a reconciler whose
// desired[r0] is Spotify playing, as when the watchdog starts a heal step.
func healFixture(t *testing.T) (*fakeFreshEngine, *Room, *desiredStore) {
	t.Helper()
	fastResume(t)
	engine := &fakeFreshEngine{bindingRoom: "r0"}
	server := httptest.NewServer(engine.handler(t))
	t.Cleanup(server.Close)
	primary, _ := resetRooms(t, server.URL)
	s := newDesiredStore(filepath.Join(t.TempDir(), "desired.json"), time.Now, t.Logf)
	reconcileRunning.Store(newReconciler(reconcileModeShadow, s, nil))
	t.Cleanup(func() { reconcileRunning.Store(nil) })
	s.command("r0", sourceSpotify, true, "spotify")
	return engine, primary, s
}

func healSnap() playbackSnapshot {
	return playbackSnapshot{RoomID: "r0", ContextURI: xmasPlaylist, TrackURI: lastChristmas, PositionMS: 31_000}
}

// healStep runs the end of a heal step the way production does: the wish is
// read when the step finishes, not when the fault was detected.
func healStep(primary *Room, snap playbackSnapshot, gen uint64) (string, string) {
	return resumePlaybackAfterReset(primary, snap, func() (bool, string) {
		return healStillWanted(snap, gen, func() (engineStatus, bool) { return readEngineStatus(primary.Librespot) })
	})
}

func (f *fakeFreshEngine) counts() (plays, seeks, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.plays), len(f.seeks), f.stops
}

// Desired still playing when the step finishes: the same track resumes at its position.
func TestHealResumesWhenStillWantedAtThePosition(t *testing.T) {
	engine, primary, s := healFixture(t)
	gen, end := userCommandGen("r0"), healBegin("r0")
	defer end()
	if outcome, why := healStep(primary, healSnap(), gen); outcome != recoveryResumed {
		t.Fatalf("outcome %s %s", outcome, why)
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if len(engine.plays) != 1 || engine.plays[0]["skip_to_uri"] != lastChristmas || len(engine.seeks) != 1 || engine.seeks[0] != 31_000 {
		t.Fatalf("plays %v seeks %v", engine.plays, engine.seeks)
	}
	if got := s.get("r0").String(); got != "spotify/playing/vol=-" {
		t.Fatalf("heal changed desired: %s", got)
	}
}

// Pause during the heal: the healed output stays paused, nothing resumes.
func TestHealPauseDuringHealStaysPaused(t *testing.T) {
	engine, primary, s := healFixture(t)
	gen, end := userCommandGen("r0"), healBegin("r0")
	defer end()
	desiredFromRoomControl("r0", "pause", nil, false) // the user, mid-heal
	outcome, why := healStep(primary, healSnap(), gen)
	if outcome != recoveryStopped || why != "user_command" {
		t.Fatalf("outcome %s %s", outcome, why)
	}
	if plays, _, stops := engine.counts(); plays != 0 || stops != 0 {
		t.Fatalf("heal touched playback: plays=%d stops=%d", plays, stops)
	}
	if got := s.get("r0"); got.Playing {
		t.Fatalf("desired %s, want the user's pause", got)
	}
	// A pause the Spotify app sends during the heal wins the same way.
	gen2 := userCommandGen("r0")
	s.command("r0", sourceSpotify, true, "spotify")
	applyEngineEvent(s, "r0", "paused", glStatus{}, false)
	if ok, why := healStillWanted(healSnap(), gen2, nil); ok || why != "user_command" {
		t.Fatalf("app pause mid-heal: ok=%t %s", ok, why)
	}
}

// Stop / nothing wanted during the heal: nothing starts.
func TestHealStopDuringHealStaysSilent(t *testing.T) {
	engine, primary, s := healFixture(t)
	gen, end := userCommandGen("r0"), healBegin("r0")
	defer end()
	// The room's wish is gone (released, or another room took the engine).
	desiredCommand("r1", sourceSpotify, true, "room-switch")
	if s.get("r0").Playing {
		t.Fatal("fixture: r0 still wanted")
	}
	outcome, why := healStep(primary, healSnap(), gen)
	if outcome != recoveryStopped || why == "" {
		t.Fatalf("outcome %s %s", outcome, why)
	}
	if plays, seeks, _ := engine.counts(); plays != 0 || seeks != 0 {
		t.Fatalf("something started: plays=%d seeks=%d", plays, seeks)
	}
	// Without any user command, a desired state that is not playing also wins.
	s2 := newDesiredStore(filepath.Join(t.TempDir(), "d.json"), time.Now, t.Logf)
	reconcileRunning.Store(newReconciler(reconcileModeShadow, s2, nil))
	if ok, why := healStillWanted(healSnap(), userCommandGen("r0"), nil); ok || why != "desired_none" {
		t.Fatalf("no wish: ok=%t %s", ok, why)
	}
}

// New content during the heal: it plays, the old track is not resumed.
func TestHealNewContentDuringHealIsNotOverridden(t *testing.T) {
	engine, primary, _ := healFixture(t)
	gen, end := userCommandGen("r0"), healBegin("r0")
	defer end()
	// The Spotify app starts another track on the fresh engine; desired was
	// already "playing", so only the engine itself shows the new wish.
	engine.mu.Lock()
	engine.playingURI = "spotify:track:4uLU6hMCjMI75M1A2tKUQC"
	engine.mu.Unlock()
	outcome, why := healStep(primary, healSnap(), gen)
	if outcome != recoveryStopped || why != "new_content" {
		t.Fatalf("outcome %s %s", outcome, why)
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if len(engine.plays) != 0 || engine.stops != 0 || engine.playingURI != "spotify:track:4uLU6hMCjMI75M1A2tKUQC" {
		t.Fatalf("new content disturbed: plays=%v stops=%d now=%s", engine.plays, engine.stops, engine.playingURI)
	}
	// Played from PodView instead: the command itself withholds the heal.
	desiredCommand("r0", sourceSpotify, true, "room-content")
	if ok, why := healStillWanted(healSnap(), gen, nil); ok || why != "user_command" {
		t.Fatalf("room-content mid-heal: ok=%t %s", ok, why)
	}
}

// The heal never writes desired[room]: the replaced engine's teardown and the
// honest give-up pause are echoes, the user's own commands are not.
func TestHealNeverWritesTheDesiredState(t *testing.T) {
	s := newDesiredStore(filepath.Join(t.TempDir(), "desired.json"), time.Now, t.Logf)
	s.command("r0", sourceSpotify, true, "spotify")
	end := healBegin("r0")
	for _, typ := range []string{"stopped", "not_playing", "inactive"} {
		applyEngineEvent(s, "r0", typ, glStatus{}, false)
	}
	if !s.get("r0").Playing {
		t.Fatal("engine teardown during a heal changed desired")
	}
	end()
	healEchoUntil("r0", time.Now().Add(time.Minute))
	applyEngineEvent(s, "r0", "paused", glStatus{}, false)
	if !s.get("r0").Playing {
		t.Fatal("the give-up pause echo changed desired")
	}
	healEchoUntil("r0", time.Time{})
	applyEngineEvent(s, "r0", "paused", glStatus{}, false)
	if s.get("r0").Playing {
		t.Fatal("a real pause after the heal was ignored")
	}
}

// Real stream progress: OwnTone's clock advances, emission is "open", but no
// RTP packet reaches the session. That is silence, detected within seconds.
func TestWatchdogDetectsStalledEmission(t *testing.T) {
	h, w := newWatchdogHarness(t)
	h.obs = playingObs()
	h.obs.Emission, h.obs.EmitKnown, h.obs.Emitted = "open", true, 1000
	h.advance = true
	h.run(w, 4*time.Second)
	if w.since.IsZero() == false {
		t.Fatalf("flagged before the stall threshold: %v", h.lines)
	}
	h.run(w, 4*time.Second)
	if w.reason != "output_silent" || !strings.Contains(strings.Join(h.lines, "\n"), "emitted=1000") {
		t.Fatalf("stall not detected: %q %v", w.reason, h.lines)
	}
	// Packets flowing again clear the incident and count it.
	for i := 0; i < 5; i++ {
		h.obs.Emitted += 500
		h.run(w, watchdogTick)
	}
	if !w.since.IsZero() {
		t.Fatalf("flowing packets did not clear: %v", h.lines)
	}
	if st := roomHealStats("r0"); st == nil || st.Incidents < 1 || st.Cleared < 1 {
		t.Fatalf("counter %+v", st)
	}
}

// A healthy stream with flowing packets is never touched.
func TestWatchdogLeavesFlowingEmissionAlone(t *testing.T) {
	h, w := newWatchdogHarness(t)
	h.obs = playingObs()
	h.obs.Emission, h.obs.EmitKnown = "open", true
	h.advance = true
	for i := 0; i < 60; i++ {
		h.obs.Emitted += 250
		h.run(w, watchdogTick)
	}
	if h.reselects+h.rebinds+h.resets != 0 || !w.since.IsZero() {
		t.Fatalf("acted on a healthy stream: %v", h.lines)
	}
}
