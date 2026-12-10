package main

import (
	"strings"
	"testing"
	"time"
)

// Green 10 Dec 13:10: the HomePod closed RTSP while OwnTone held a paused
// Spotify START; it came back as a new device and every outputs/set answered
// 500. The watchdog re-selected (false), re-bound (false) and was still
// waiting for its 18 s step when the user gave up. A refused selection is its
// own fault: the next tick replaces the Spotify engine (the step that cured it
// on Green), once, and never re-selects in a loop.
func TestRefusedSelectionEscalatesToFreshEngineAtOnce(t *testing.T) {
	h, w := newWatchdogHarness(t)
	natives := 0
	w.act.reselect = func(watchdogObservation) bool { h.reselects++; return false }
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = playingObs()
	h.obs.Selected = false
	h.advance = true
	h.run(w, 6*time.Second)
	if h.reselects != 1 || natives != 1 || h.rebinds != 0 || h.resets != 0 {
		t.Fatalf("refused selection did not go straight to the fresh engine: reselects=%d natives=%d rebinds=%d resets=%d %v",
			h.reselects, natives, h.rebinds, h.resets, h.lines)
	}
	joined := strings.Join(h.lines, "\n")
	if !strings.Contains(joined, "output_unselectable for") || !strings.Contains(joined, "fresh Spotify engine") {
		t.Fatalf("no first-class log line for the refused output: %v", h.lines)
	}
	if got := roomSoundFault("r0"); got != "output_unselectable" {
		t.Fatalf("room status fault = %q, want output_unselectable", got)
	}
	// Still refused: the engine pair at 30 s, never a second fresh engine.
	h.run(w, 30*time.Second)
	if natives != 1 || h.resets != 1 {
		t.Fatalf("ladder after the fresh engine: natives=%d resets=%d %v", natives, h.resets, h.lines)
	}
	// The incident ends when the output plays again.
	h.obs.Selected = true
	h.run(w, 2*time.Second)
	if !strings.Contains(strings.Join(h.lines, "\n"), "output_unselectable cleared") {
		t.Fatalf("no cleared line: %v", h.lines)
	}
}

// A selection OwnTone accepts stays the cheap step: no engine is replaced.
func TestAcceptedSelectionDoesNotReplaceTheEngine(t *testing.T) {
	h, w := newWatchdogHarness(t)
	natives := 0
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = playingObs()
	h.obs.Selected = false
	h.advance = true
	h.run(w, 8*time.Second)
	if h.reselects != 1 || natives != 0 {
		t.Fatalf("accepted selection escalated: reselects=%d natives=%d %v", h.reselects, natives, h.lines)
	}
}

// A paused room is never touched, even with a refused output.
func TestRefusedSelectionWhilePausedIsLeftAlone(t *testing.T) {
	h, w := newWatchdogHarness(t)
	natives := 0
	w.act.reselect = func(watchdogObservation) bool { h.reselects++; return false }
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = playingObs()
	h.obs.Selected = false
	h.obs.Playing = false
	h.run(w, 40*time.Second)
	if h.reselects+natives+h.resets != 0 {
		t.Fatalf("paused room acted on: %v", h.lines)
	}
}

// OwnTone reports the dead route itself (emission "route_lost"): while the
// room plays, the first tick replaces the Spotify engine; no selection or
// re-bind is attempted, because neither can cure it.
func TestRouteLostWhilePlayingGoesStraightToFreshEngine(t *testing.T) {
	h, w := newWatchdogHarness(t)
	natives := 0
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = playingObs()
	h.obs.Selected = false
	h.obs.Emission = routeLost
	h.advance = true
	h.run(w, 0)
	if natives != 1 || h.reselects != 0 || h.rebinds != 0 {
		t.Fatalf("route_lost not first-class: natives=%d reselects=%d rebinds=%d %v", natives, h.reselects, h.rebinds, h.lines)
	}
	if got := roomSoundFault("r0"); got != "output_route_lost" {
		t.Fatalf("room status fault = %q", got)
	}
}

// Green 10 Dec: the route died at 13:10:03 under a paused START, twelve
// seconds before the user pressed play. While nothing plays the watchdog
// retires it at once (fresh engine, nothing resumed), at most once per
// watchdogResetEvery, and never for a healthy or excluded room.
func TestRouteLostWhilePausedIsRetiredWithoutPlaying(t *testing.T) {
	h, w := newWatchdogHarness(t)
	retires, natives := 0, 0
	w.act.retire = func(watchdogObservation) bool { retires++; return true }
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = playingObs()
	h.obs.Playing = false
	h.obs.Emission = "open"
	h.run(w, 20*time.Second)
	if retires != 0 {
		t.Fatalf("healthy paused room retired")
	}
	h.obs.Excluded = true
	h.obs.Emission = routeLost
	h.run(w, 20*time.Second)
	if retires != 0 {
		t.Fatalf("excluded room retired")
	}
	h.obs.Excluded = false
	h.run(w, 2*time.Minute)
	if retires != 1 || natives != 0 || h.reselects != 0 || h.resets != 0 {
		t.Fatalf("paused route_lost: retires=%d natives=%d reselects=%d resets=%d %v", retires, natives, h.reselects, h.resets, h.lines)
	}
	if !strings.Contains(strings.Join(h.lines, "\n"), "route_lost); fresh Spotify engine so the next start can select it, nothing resumed") {
		t.Fatalf("no log line: %v", h.lines)
	}
	h.run(w, 4*time.Minute)
	if retires != 2 {
		t.Fatalf("not retried after the rate limit: %d", retires)
	}
}
