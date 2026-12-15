package main

// Room watchdog: the manager's self-heal for a Spotify room that "plays"
// without sound.
//
// Invariant, checked every watchdogTick for the primary (Spotify) room:
//
//	engine reports playing ⇒ the room's saved HomePod output is selected on
//	Spotify's OwnTone, OwnTone plays and its progress advances, OwnTone says
//	the player's PCM reaches that output's session (emission "open"), and the
//	output's bound-state is not answering 409 (transport busy).
//
// Green 9-10 Dec: OwnTone played, its progress advanced and PCM left the
// FIFO, so this watchdog saw a healthy room for hours while the START gate or
// a stale START owner dropped every packet before the HomePod. Progress and
// PCM bytes are measured before that fence; only the emission word is not.
//
// Escalation while the invariant stays violated (one log line per action):
//
//	> watchdogSelectAfter  the selection tick re-selects the room's saved output
//	> watchdogRebindAfter  re-select and re-bind the room route, and resume a
//	                       suspended OwnTone player (state "pause" while the
//	                       engine plays: OwnTone lost its AirPlay session and
//	                       never restarts by itself, so bound-state answers 409)
//	> watchdogNativeAfter  a bound route that keeps answering 409, or an output
//	                       without a working session (emission "none",
//	                       "starting", "failed"): replace the Spotify engine
//	                       (go-librespot) and resume the same playback, at
//	                       most once per watchdogResetEvery. A gated or
//	                       START-fenced OwnTone ("gated", "unowned") skips to
//	                       the engine pair: only a fresh OwnTone cures it
//	> watchdogResetAfter   reset the room's engines (go-librespot + OwnTone),
//	                       at most once per watchdogResetEvery, then resume
//	                       the same Spotify playback (track and position) on
//	                       the fresh pair; only if that fails is the room
//	                       stopped and reported as such (/api/state recovery)
//
// First-class faults skip the ladder (Green 10 Dec 13:10, the HomePod closed
// RTSP under a paused, retained START): an output OwnTone refuses to select
// (the selection tick fails: "output_unselectable") or one OwnTone reports
// as "route_lost" goes to the fresh Spotify engine on the next tick, then the
// engine pair at watchdogResetAfter. A route_lost output while nothing plays
// is retired at once (fresh engine, nothing resumed) so the next start works.
//
// It never starts new audio: it acts only while the engine already reports
// playing, and only ever continues that playback. A paused or idle session is
// never touched. It stands aside
// while the room is released, a test tone or a voice duck holds it, or radio
// plays on it.
import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	watchdogTick        = 2 * time.Second
	watchdogSelectAfter = 2 * time.Second
	// PCM that does not reach a playing OwnTone this long is a stale stream
	// or a deaf pipe: the track is loaded again at its position, once.
	watchdogReloadAfter = 5 * time.Second
	watchdogRebindAfter = 10 * time.Second
	watchdogNativeAfter = 18 * time.Second
	watchdogResetAfter  = 30 * time.Second
	watchdogResetEvery  = 5 * time.Minute
	// A bound-state 409 counts as persisting only while new 409s keep coming.
	watchdogBusyFresh = 6 * time.Second
	// OwnTone progress that stands still this long while "play" is a starve.
	watchdogFrozenAfter = 4 * time.Second
	// Progress advancing while no RTP packet reaches the HomePod this long is silence.
	watchdogEmitStall = 5 * time.Second
)

// watchdogObservation is one read of the room's actual state.
type watchdogObservation struct {
	Active     bool   // a Spotify session is present
	Playing    bool   // the engine reports playing
	Excluded   bool   // released, tone, voice duck or radio: the watchdog stands aside
	OutputID   string // the playing room's saved HomePod output
	Known      bool   // OwnTone reported this exact OutputID
	Selected   bool   // OutputID is selected on Spotify's OwnTone
	State      string // OwnTone player state ("play", "pause", "stop", "" unknown)
	ProgressMS int64  // OwnTone item progress
	Busy       bool   // bound-state answers 409 and keeps doing so
	Emission   string // OwnTone's emission word for OutputID ("" = not reported)
	Emitted    int64  // RTP packets OwnTone actually sent to OutputID's session
	EmitKnown  bool   // OwnTone reports Emitted
}

// emissionBlocksPCM reports an emission word that drops every packet although
// a session exists: re-selecting cannot cure it (a plain selection makes a
// session no START owns), a fresh Spotify engine or engine pair can.
func emissionBlocksPCM(emission string) bool { return emission == "gated" || emission == "unowned" }

// watchdogActions are the effects the watchdog may take. Replaced in tests.
type watchdogActions struct {
	observe  func() watchdogObservation
	reselect func(obs watchdogObservation) bool // prime start volume + select saved output
	rebind   func(obs watchdogObservation) bool // re-route the room alias/binding
	resume   func(obs watchdogObservation) bool // restart a suspended OwnTone player (nil = none)
	reload   func(obs watchdogObservation) bool // load the current track again at its position (nil = none)
	native   func(obs watchdogObservation) bool // fresh Spotify engine, then resume the playback (nil = none)
	reset    func()                             // fresh go-librespot + OwnTone, then resume the playback
	retire   func(obs watchdogObservation) bool // fresh Spotify engine, nothing resumed (nil = none)
	giveUp   func(reason string)                // pause honestly when nothing healed (nil = none)
	now      func() time.Time
	logf     func(format string, args ...any)
}

type roomWatchdog struct {
	roomID string
	act    watchdogActions

	outputID     string    // the output whose progress and violations we are tracking
	since        time.Time // start of the current violation (zero = invariant holds)
	selected     bool      // this violation already ran the selection tick
	unselectable bool      // the selection tick failed: OwnTone refuses the room's output
	reloaded     bool      // this violation already reloaded the track
	rebound      bool      // this violation already re-selected and re-bound
	nativeDone   bool      // this violation already replaced the Spotify engine
	reason       string    // the current violation's latest reason
	resetDone    bool      // this violation already reset the engines
	lastNative   time.Time
	lastRetire   time.Time
	lastReset    time.Time
	lastProgress int64
	lastState    string
	progressAt   time.Time // last time OwnTone's progress advanced
	lastEmitted  int64
	emittedAt    time.Time // last time a packet reached the output's session
}

func newRoomWatchdog(roomID string, act watchdogActions) *roomWatchdog {
	if act.now == nil {
		act.now = time.Now
	}
	if act.logf == nil {
		act.logf = log.Printf
	}
	return &roomWatchdog{roomID: roomID, act: act, lastProgress: -1, lastEmitted: -1}
}

// violation names the broken part of the invariant, or "" when it holds.
func (w *roomWatchdog) violation(obs watchdogObservation, now time.Time) string {
	// Only a playing engine counts: a paused or idle session is never reset.
	if obs.Excluded || !obs.Active || !obs.Playing {
		return ""
	}
	// A process-wide 409 cannot identify an undiscovered output.
	if obs.OutputID == "" || !obs.Known {
		return ""
	}
	if obs.Busy {
		return "transport_busy"
	}
	if !obs.Selected {
		return "output_not_selected"
	}
	// OwnTone plays, but its own emission fence drops the PCM for this output.
	if obs.State == "play" && obs.Emission != "" && obs.Emission != "open" {
		return "output_silent"
	}
	if obs.State != "play" {
		return "output_not_streaming"
	}
	// Real stream progress: the clock advances but no packet reaches the session.
	if obs.EmitKnown && !w.emittedAt.IsZero() && now.Sub(w.emittedAt) > watchdogEmitStall && now.Sub(w.progressAt) <= watchdogFrozenAfter {
		return "output_silent"
	}
	if now.Sub(w.progressAt) > watchdogFrozenAfter {
		return "output_not_streaming"
	}
	return ""
}

func (w *roomWatchdog) trackProgress(obs watchdogObservation, now time.Time) {
	if obs.State != w.lastState || obs.ProgressMS != w.lastProgress || w.progressAt.IsZero() {
		w.progressAt = now
	}
	w.lastState, w.lastProgress = obs.State, obs.ProgressMS
	switch {
	case !obs.EmitKnown || obs.State != "play":
		w.emittedAt, w.lastEmitted = time.Time{}, -1
	case obs.Emitted != w.lastEmitted || w.emittedAt.IsZero():
		w.emittedAt, w.lastEmitted = now, obs.Emitted
	}
}

// routeLost is OwnTone's word for an output whose session died under a
// retained, completed Spotify START (Green 10 Dec 13:10: the HomePod closed
// RTSP ~55 min after a pause). Selecting it answers 500, the player cannot
// reconnect it, and the START cannot be retired by session; only the Native
// writer retiring that START (a fresh Spotify engine) frees the output.
const routeLost = "route_lost"

// lostRoute retires a dead route while nothing plays, so the next start finds
// a free output. It never plays anything and never writes desired state; at
// most once per watchdogResetEvery.
func (w *roomWatchdog) lostRoute(obs watchdogObservation, now time.Time) {
	if obs.Playing || obs.Excluded || obs.Emission != routeLost || w.act.retire == nil {
		return
	}
	if !w.lastRetire.IsZero() && now.Sub(w.lastRetire) < watchdogResetEvery {
		return
	}
	ok := w.act.retire(obs)
	if !ok {
		return
	}
	w.lastRetire = now
	w.act.logf("watchdog[%s]: output %s lost its session under a paused Spotify START (route_lost); fresh Spotify engine so the next start can select it, nothing resumed, started=%t", w.roomID, obs.OutputID, ok)
	healCount(w.roomID, func(s *healStats) {
		s.Incidents++
		s.Steps++
		s.LastReason, s.LastStep, s.LastResult = "output_route_lost", "retire_route", "idle"
	})
	reconcileDid(watchdogRoom(w.roomID, obs), "engine_native", "", "", "watchdog", ok)
}

func (w *roomWatchdog) clearIncident() {
	w.since, w.reason = time.Time{}, ""
	w.selected, w.unselectable, w.reloaded, w.rebound, w.nativeDone, w.resetDone = false, false, false, false, false, false
}

// tick runs one observation and at most one action.
func (w *roomWatchdog) tick() {
	now := w.act.now()
	obs := w.act.observe()
	if w.outputID != obs.OutputID {
		// A move starts a new observation window, but engine cooldowns
		// still apply to the shared player across all its outputs.
		w.outputID = obs.OutputID
		w.clearIncident()
		w.progressAt, w.emittedAt = time.Time{}, time.Time{}
	}
	w.trackProgress(obs, now)
	w.lostRoute(obs, now)
	reason := w.violation(obs, now)
	if reason == "" {
		if !w.since.IsZero() {
			w.act.logf("watchdog[%s]: %s cleared after %ds", w.roomID, w.reason, int(now.Sub(w.since).Seconds()))
			healCount(w.roomID, func(s *healStats) { s.Cleared++; s.LastResult = "cleared" })
		}
		w.clearIncident()
		setRoomSoundFault(w.roomID, "")
		return
	}
	// A selection OwnTone refused is its own fault (Green 10 Dec 13:10: the
	// HomePod closed RTSP and came back as a new device while a retained
	// START held the transport; every outputs/set answered 500 until the
	// Spotify engine was replaced). Re-selecting and re-binding cannot cure it.
	if w.unselectable && (reason == "output_not_selected" || reason == "transport_busy") {
		reason = "output_unselectable"
	}
	// OwnTone itself says the route died: no selection or re-bind can help.
	if obs.Emission == routeLost && reason != "" {
		reason = "output_route_lost"
	}
	if w.reason != reason && !w.since.IsZero() {
		healCount(w.roomID, func(s *healStats) { s.LastReason = reason })
	}
	w.reason = reason
	if w.since.IsZero() {
		w.since = now
		w.act.logf("watchdog[%s]: %s (ot=%s selected=%t emission=%s emitted=%d busy=%t)", w.roomID, reason, orDash(obs.State), obs.Selected, orDash(obs.Emission), obs.Emitted, obs.Busy)
		healCount(w.roomID, func(s *healStats) { s.Incidents++; s.LastReason = reason; s.LastStep, s.LastResult = "", "" })
	}
	setRoomSoundFault(w.roomID, reason)
	held := now.Sub(w.since)
	switch {
	case held >= watchdogResetAfter && !w.resetDone:
		w.resetDone = true
		if !w.lastReset.IsZero() && now.Sub(w.lastReset) < watchdogResetEvery {
			w.act.logf("watchdog[%s]: %s for %ds; engine reset skipped (last reset %ds ago)", w.roomID, reason, int(held.Seconds()), int(now.Sub(w.lastReset).Seconds()))
			// Never a silent "playing": nothing healed it, so the room pauses honestly.
			if w.act.giveUp != nil {
				reconcileDid(watchdogRoom(w.roomID, obs), "librespot_pause", "", "", "watchdog", true)
				reconcileDid(watchdogRoom(w.roomID, obs), "owntone_stop", playerSpotify, "", "watchdog", true)
				w.act.giveUp(reason)
				healCount(w.roomID, func(s *healStats) { s.GaveUp++; s.LastStep, s.LastResult = "give_up", "paused" })
			}
			return
		}
		w.lastReset = now
		w.act.logf("watchdog[%s]: %s for %ds; resetting the room's engines", w.roomID, reason, int(held.Seconds()))
		healCount(w.roomID, func(s *healStats) { s.Steps++; s.LastStep, s.LastResult = "engine_pair", "pending" })
		reconcileDid(watchdogRoom(w.roomID, obs), "engine_reset", "", "", "watchdog", true)
		w.act.reset()
	// A gated or START-fenced OwnTone stays silent for a new engine's ordinary
	// resume too: that waits for the engine pair (its OwnTone starts clean).
	// An output OwnTone refuses to select goes straight to the fresh engine:
	// the new Native process retires the stale START owner that blocks it.
	case !w.nativeDone && w.act.native != nil && (reason == "output_unselectable" || reason == "output_route_lost" ||
		held >= watchdogNativeAfter && (reason == "transport_busy" || reason == "output_silent" && !emissionBlocksPCM(obs.Emission))):
		w.nativeDone = true
		if !w.lastNative.IsZero() && now.Sub(w.lastNative) < watchdogResetEvery {
			w.act.logf("watchdog[%s]: %s for %ds; fresh Spotify engine skipped (last one %ds ago)", w.roomID, reason, int(held.Seconds()), int(now.Sub(w.lastNative).Seconds()))
			return
		}
		w.lastNative = now
		w.act.logf("watchdog[%s]: %s for %ds; fresh Spotify engine, then the same playback if still wanted", w.roomID, reason, int(held.Seconds()))
		healCount(w.roomID, func(s *healStats) { s.Steps++; s.LastStep, s.LastResult = "fresh_engine", "pending" })
		ok := w.act.native(obs)
		reconcileDid(watchdogRoom(w.roomID, obs), "engine_native", "", "", "watchdog", ok)
	case held >= watchdogReloadAfter && !w.reloaded && reason == "output_not_streaming" && w.act.reload != nil:
		w.reloaded = true
		ok := w.act.reload(obs)
		w.act.logf("watchdog[%s]: %s for %ds; reloaded the track at its position, sound=%t", w.roomID, reason, int(held.Seconds()), ok)
		reconcileDid(watchdogRoom(w.roomID, obs), "librespot_load", "", "", "watchdog", ok)
	case held >= watchdogRebindAfter && !w.rebound:
		w.rebound = true
		// A gated or START-fenced session stays silent when selected again.
		selected := obs.OutputID != "" && !emissionBlocksPCM(obs.Emission) && w.act.reselect(obs)
		bound := w.act.rebind(obs)
		// The stale owner of a 409 bound-state is OwnTone's suspended player:
		// it holds the pipe in "pause" with no output session. Selecting only
		// probes a paused player, so restart it; it then opens the session.
		resumed := false
		if w.act.resume != nil && obs.State != "play" && obs.OutputID != "" {
			resumed = w.act.resume(obs)
		}
		w.act.logf("watchdog[%s]: %s for %ds; re-selected=%t re-bound=%t resumed=%t", w.roomID, reason, int(held.Seconds()), selected, bound, resumed)
		healCount(w.roomID, func(s *healStats) { s.Steps++; s.LastStep, s.LastResult = "rebind", fmt.Sprintf("bound=%t", bound) })
		room := watchdogRoom(w.roomID, obs)
		if obs.OutputID != "" {
			reconcileDid(room, "select_output", playerSpotify, obs.OutputID, "watchdog", selected)
		}
		reconcileDid(room, "rebind_route", "", "", "watchdog", bound)
		if w.act.resume != nil && obs.State != "play" && obs.OutputID != "" {
			reconcileDid(room, "owntone_play", playerSpotify, "", "watchdog", resumed)
		}
	case held >= watchdogSelectAfter && !w.selected && reason == "output_not_selected":
		w.selected = true
		ok := w.act.reselect(obs)
		w.unselectable = !ok
		w.act.logf("watchdog[%s]: room plays but its output is not selected; selection tick re-selected=%t", w.roomID, ok)
		reconcileDid(watchdogRoom(w.roomID, obs), "select_output", playerSpotify, obs.OutputID, "watchdog", ok)
	}
}

// OwnTone can still report pause while the selected speaker opens. Recheck
// that transient state promptly, without clearing the fault on elapsed time
// or changing the deadlines for recovery. A stalled route backs off again.
func (w *roomWatchdog) nextTick() time.Duration {
	if w.reason == "output_not_streaming" && w.lastState == "pause" &&
		!w.since.IsZero() && w.act.now().Sub(w.since) < watchdogTick {
		return 250 * time.Millisecond
	}
	return watchdogTick
}

func (w *roomWatchdog) run(stop <-chan struct{}) {
	cadence := watchdogTick
	t := time.NewTicker(cadence)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			w.tick()
			if interval := w.nextTick(); interval != cadence {
				t.Reset(interval)
				cadence = interval
			}
		}
	}
}

// watchdogRoom names the room an action is for: the room whose output plays,
// else the watchdog's own (primary) room.
func watchdogRoom(roomID string, obs watchdogObservation) string {
	if reconcileRunning.Load() == nil {
		return roomID
	}
	if id := roomIDForOutput(obs.OutputID); id != "" {
		return id
	}
	return roomID
}

// --- bound-state 409 signal --------------------------------------------------

// boundStateSignal remembers whether OwnTone's output bound-state keeps
// answering 409. Any 2xx clears it.
type boundStateSignal struct {
	mu        sync.Mutex
	busySince time.Time
	lastBusy  time.Time
}

var boundStateBusy boundStateSignal

func (s *boundStateSignal) observe(status int, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case status == http.StatusConflict:
		if s.busySince.IsZero() {
			s.busySince = now
		}
		s.lastBusy = now
	case status >= 200 && status < 300:
		s.busySince, s.lastBusy = time.Time{}, time.Time{}
	}
}

// boundRefusal matches OwnTone's LOG line for a refused bound command on an
// output (Native's own bound-state, move and connect-recovery volume calls)
// and Native's local fallback after such a refusal. The manager never sees
// those HTTP replies itself.
var boundRefusal = regexp.MustCompile(`error code 409 \(/api/(outputs/[0-9]+/(transport/bound-state|move/state)|player/volume\?output_id=[0-9]+&recovery=)|bound route unavailable reason=alias_conflict`)

// observeBoundRefusal feeds one child log line into the bound-state signal.
func observeBoundRefusal(line string, now time.Time) {
	if boundRefusal.MatchString(line) {
		boundStateBusy.observe(http.StatusConflict, now)
	}
}

// --- the room's sound fault, for /api/state ----------------------------------

var roomSoundFaults struct {
	sync.Mutex
	byRoom map[string]string
}

// setRoomSoundFault records the watchdog's current violation ("" = healthy).
func setRoomSoundFault(roomID, reason string) {
	roomSoundFaults.Lock()
	defer roomSoundFaults.Unlock()
	if roomSoundFaults.byRoom == nil {
		roomSoundFaults.byRoom = map[string]string{}
	}
	if reason == "" {
		delete(roomSoundFaults.byRoom, roomID)
		return
	}
	roomSoundFaults.byRoom[roomID] = reason
}

// roomSoundFault is the room's current sound fault ("" = none known).
func roomSoundFault(roomID string) string {
	roomSoundFaults.Lock()
	defer roomSoundFaults.Unlock()
	return roomSoundFaults.byRoom[roomID]
}

// busy reports a 409 run that is still fresh.
func (s *boundStateSignal) busy(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.busySince.IsZero() && now.Sub(s.lastBusy) <= watchdogBusyFresh
}

// --- production wiring ---------------------------------------------------------

// startRoomWatchdog runs the watchdog for the primary room's runtime.
func startRoomWatchdog(rt *roomRuntime) {
	if rt == nil || rt.room == nil || rt.room.Idx != 0 {
		return
	}
	w := newRoomWatchdog(rt.room.ID, productionWatchdogActions(rt))
	go w.run(rt.stop)
}

func productionWatchdogActions(rt *roomRuntime) watchdogActions {
	primary := rt.room
	return watchdogActions{
		observe:  func() watchdogObservation { return observeRoomWatchdog(rt) },
		reselect: func(obs watchdogObservation) bool { return watchdogReselect(primary.OwnTone, obs.OutputID) },
		rebind: func(watchdogObservation) bool {
			gl, intent := rt.live.transportSnapshot()
			if gl.SelAlias <= 0 {
				return false
			}
			accepted, _ := routeAliasOutputForAttentionIntent(primary.OwnTone, gl.SelAlias, &rt.live, intent.aliasRevision, &rt.att, true)
			return accepted
		},
		resume: func(obs watchdogObservation) bool { return watchdogResumeOwnTone(primary.OwnTone, obs.State) },
		reload: func(watchdogObservation) bool {
			snap, ok := capturePlaybackSnapshot(primary.Librespot, &rt.live, spotifyRouteRoomID(rt.live.Get(), loadRooms()))
			if !ok {
				return false
			}
			mark, measured := enginePCMBytes(primary)
			t := currentHeal()
			return reloadAtPosition(primary.Librespot, snap, t) && soundFollows(primary, mark, measured, resumeReloadPCMWait, t)
		},
		native: func(watchdogObservation) bool {
			snapshot, ok := capturePlaybackSnapshot(primary.Librespot, &rt.live, spotifyRouteRoomID(rt.live.Get(), loadRooms()))
			if !ok {
				log.Printf("watchdog[%s]: fresh Spotify engine skipped; no playback to resume could be read", primary.ID)
				return false
			}
			// A new Native process retires the old writer in OwnTone; the
			// playback the room still wants then starts on a clean route.
			gen, end := userCommandGen(snapshot.RoomID), healBegin(snapshot.RoomID)
			rt.freshNative("watchdog: silent output", func() {
				defer end()
				healResume(primary, snapshot, gen, "fresh_engine")
			})
			return true
		},
		retire: func(obs watchdogObservation) bool {
			// Nothing plays: the new Native process only retires the dead
			// START. Engine events from the swap are the heal's, not the user's.
			cancel := interruptCommands.wait()
			p, retire := rt.captureInterruption(obs, cancel)
			if !retire || sourceStopped(cancel) || sourceStopped(rt.stop) {
				return false
			}
			end := healBegin(primary.ID)
			rt.replaceNative("watchdog: route lost", func(ok bool) {
				defer end()
				if ok {
					rt.rememberInterruption(p)
				}
			})
			return true
		},
		giveUp: func(reason string) {
			// The honest pause is the heal's, not the user's: desired[room] stays.
			healEchoUntil(primary.ID, time.Now().Add(15*time.Second))
			_ = librespotTransport(primary.Librespot, "pause")
			stopOwnToneAfterPause(primary.OwnTone)
			log.Printf("watchdog[%s]: %s not healed; room paused", primary.ID, reason)
			recordRoomRecovery(primary.ID, recoveryStopped, "no_sound")
		},
		reset: func() {
			snapshot, ok := capturePlaybackSnapshot(primary.Librespot, &rt.live, spotifyRouteRoomID(rt.live.Get(), loadRooms()))
			healRoom := snapshot.RoomID
			if healRoom == "" {
				healRoom = primary.ID
			}
			gen, end := userCommandGen(healRoom), healBegin(healRoom)
			go func() {
				defer end()
				if !rt.restartOT() {
					log.Printf("watchdog[%s]: engine reset incomplete or superseded", primary.ID)
					recordRoomRecovery(primary.ID, recoveryStopped, "engine_reset_incomplete")
					return
				}
				if !ok {
					log.Printf("watchdog[%s]: engine reset; no playback to resume could be read", primary.ID)
					recordRoomRecovery(primary.ID, recoveryStopped, "playback_unreadable")
					return
				}
				healResume(primary, snapshot, gen, "engine_pair")
			}()
		},
	}
}

// watchdogResumeOwnTone restarts Spotify's OwnTone player when it is suspended
// ("pause") or stopped while the engine plays. OwnTone admits a plain resume
// of its current pipe item even while a native owner holds the transport.
func watchdogResumeOwnTone(base, state string) bool {
	if state != "pause" && state != "stop" {
		return false
	}
	return owntoneTransport(base, "play") == nil
}

// watchdogReselect seats the output's start level, then selects the room's
// saved output on Spotify's OwnTone (never loud, never another output).
func watchdogReselect(base, outputID string) bool {
	if outputID == "" {
		return false
	}
	defer beginLevelHold()()
	level := startLevelForOutput(outputID)
	if !primeConfiguredStartVolume(base, outputID, false) || !selectOnOwntoneAt(base, outputID) {
		return false
	}
	holdLevelAfterSelect(base, outputID, level)
	return true
}

// reselectSettle is how long after a selection the HomePod's own level is
// watched: it reports it when its AirPlay session comes back (Green check
// 29 Nov: 8 % became the family's earlier 19 % 1.3 s after a re-selection).
var reselectSettle = 2 * time.Second

// holdLevelAfterSelect keeps a freshly selected output at or under the level it
// was primed to: a HomePod that comes back louder is set back once. A quieter
// one is left alone, and nothing is ever raised.
func holdLevelAfterSelect(base, outputID string, level int) {
	deadline := time.Now().Add(reselectSettle)
	for {
		if volume, selected, ok := knownStartOutput(base, outputID); ok && selected && volume > level+volTol {
			setOwntoneOutputVolume(base, outputID, level)
			log.Printf("watchdog: re-selected HomePod came back at %d%%; set back to the room's %d%%", volume, level)
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func observeRoomWatchdog(rt *roomRuntime) watchdogObservation {
	primary := rt.room
	gl, _ := rt.live.transportSnapshot()
	obs := watchdogObservation{Active: gl.Active, Playing: gl.Active && !gl.Paused && !gl.Stopped}
	if !obs.Active {
		// Green 10 Dec 16:56: the route died under a paused START, then the
		// Spotify session went elsewhere (17:23). With no session the dead
		// START still holds the HomePod, so the next start stayed silent.
		// Look for it here too; lostRoute retires it, nothing is played.
		return idleRouteLost(rt, obs)
	}
	now := time.Now()
	roomID := spotifyRouteRoomID(gl, loadRooms())
	if roomID == "" {
		roomID = primary.ID
	}
	obs.Busy = boundStateBusy.busy(now)
	if fileExists(releasedPath(primary)) || rt.tonePlaying.Load() || rt.att.snapshot(now).Active || radioOwner.playingOn(roomID) {
		obs.Excluded = true
		return obs
	}
	room := roomByID(roomID)
	if room == nil || room.HomepodID == "" {
		return obs
	}
	obs.OutputID = room.HomepodID
	if devs, ok := fetchOutputsFrom(primary.OwnTone); ok {
		for _, d := range devs {
			if d.ID == obs.OutputID {
				obs.Known = true
				obs.Selected = d.Selected
				obs.Emission = d.emission
				obs.Emitted, obs.EmitKnown = d.emitted, d.emitted >= 0
				break
			}
		}
	}
	if !obs.Playing {
		// Paused or idle: only the route_lost word is used (lostRoute).
		return obs
	}
	obs.State, obs.ProgressMS = owntonePlayerProgress(primary.OwnTone)
	return obs
}

// idleRouteLost reports a route_lost output on the primary OwnTone while no
// Spotify session is active: the only observation lostRoute needs.
func idleRouteLost(rt *roomRuntime, obs watchdogObservation) watchdogObservation {
	primary := rt.room
	if fileExists(releasedPath(primary)) || rt.tonePlaying.Load() || rt.att.snapshot(time.Now()).Active {
		obs.Excluded = true
		return obs
	}
	if devs, ok := fetchOutputsFrom(primary.OwnTone); ok {
		if id, lost := routeLostOutput(devs); lost {
			obs.Known = true
			obs.OutputID, obs.Emission = id, routeLost
		}
	}
	return obs
}

// routeLostOutput finds the output OwnTone reports as route_lost.
func routeLostOutput(devs []device) (string, bool) {
	for _, d := range devs {
		if d.emission == routeLost {
			return d.ID, true
		}
	}
	return "", false
}

// owntonePlayerProgress reads OwnTone's player state and item progress.
func owntonePlayerProgress(base string) (string, int64) {
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get(base + "/api/player")
	if err != nil {
		return "", -1
	}
	defer resp.Body.Close()
	var p struct {
		State    string `json:"state"`
		Progress int64  `json:"item_progress_ms"`
	}
	if json.NewDecoder(resp.Body).Decode(&p) != nil {
		return "", -1
	}
	return p.State, p.Progress
}

// healResume ends one heal step: it continues snap only while the room's
// current desired state still wants it (asked when the step finishes), and
// logs one outcome line.
func healResume(primary *Room, snap playbackSnapshot, gen uint64, step string) {
	still := func() (bool, string) {
		return healStillWanted(snap, gen, func() (engineStatus, bool) { return readEngineStatus(primary.Librespot) })
	}
	outcome, why := resumePlaybackAfterReset(primary, snap, still)
	result := outcome
	switch {
	case outcome == recoveryResumed:
		recordRoomRecovery(primary.ID, recoveryResumed, "")
	case why == "user_command" || why == "new_content" || strings.HasPrefix(why, "desired_") || why == "radio_took_speaker":
		// The user's wish changed meanwhile: it wins, the heal resumes nothing.
		result = "withheld:" + why
	default:
		result = "stopped:" + why
		recordRoomRecovery(primary.ID, recoveryStopped, why)
	}
	log.Printf("watchdog[%s]: heal step=%s outcome=%s", primary.ID, step, result)
	healCount(primary.ID, func(s *healStats) {
		s.LastStep, s.LastResult = step, result
		switch {
		case outcome == recoveryResumed:
			s.Resumed++
		case strings.HasPrefix(result, "withheld:"):
			s.Withheld++
		}
	})
}
