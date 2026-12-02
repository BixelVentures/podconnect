package main

// Sound step 3: the reconciler ACTS for the rooms the single_owner option
// names, and is the only background writer there.
//
//	single_owner: "r0"   (comma-separated room ids; empty = nobody, the default)
//
// For an owned room:
//   - the planned step (reconcile.go) is sent once it has held reconcileSettle,
//     one step at a time per room; the next evaluation observes again;
//   - the same step is sent at most reconcileMaxTries times, reconcileRetryAfter
//     apart; then the room is in the give-up state (/api/state rooms[..].state
//     "gave_up", one log line) until the next command changes what is wanted.
//     A room that should play and could not be healed is paused honestly;
//   - the reconciler never starts or resumes audio by itself (librespot_play,
//     a load without a session, radio_play): a command does that. It only
//     continues what already plays, like the watchdog it replaces;
//   - on the engine's bound Native route it never deselects outputs (the engine
//     routes; 0.26.115), and a starved pipe is resumed, not stopped (OwnTone's
//     plain stop is a no-op under the Native owner);
//   - the watchdog and the room bridge stand down (log »owner=reconciler«), and
//     volume is owned locally (reconcile_volume.go).
//
// Everything here is dormant while single_owner is empty: the hooks answer
// "not owned" and every existing path runs exactly as before.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const reconcileMaxTries = 3

// reconcileRetryAfter spaces two sends of the same step. Replaced in tests.
var reconcileRetryAfter = 3 * time.Second

// pauseDebounce: an engine pause in an owned room becomes a command only when
// no "playing" follows this soon (a track change is pause + play within ~1 s,
// Green 2 Dec 06:34:34/35).
const pauseDebounce = 2 * time.Second

// readSingleOwner is the single_owner option: the room ids the reconciler owns.
func readSingleOwner() []string {
	b, err := os.ReadFile(filepath.Join(dataDir, "options.json"))
	if err != nil {
		return nil
	}
	var o struct {
		Owner string `json:"single_owner"`
	}
	if json.Unmarshal(b, &o) != nil {
		return nil
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range strings.Split(o.Owner, ",") {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// reconcileAct is one owned room's planned step, handed over after evaluate.
type reconcileAct struct {
	room string
	want desiredRoom
	step reconcileStep
	held time.Duration // how long this plan has held
}

// reconcileActions are the owner's effects. Replaced in tests.
type reconcileActions struct {
	// policy turns a planned step into the one to send (ok=false: hold, why;
	// an empty why: not yet, quietly). held: how long the plan has held.
	policy func(room string, want desiredRoom, s reconcileStep, held time.Duration) (reconcileStep, bool, string)
	send   func(room string, s reconcileStep) bool
	giveUp func(room string, want desiredRoom, s reconcileStep)
	// volume makes the room's volume owner (nil: volume stays with today's paths).
	volume func(room string) *volumeOwner
	// hold names what holds the room (duck, tone, released), "" when nothing.
	hold func(room string) string
	run  func(func()) // go by default; inline in tests
}

// reconcileOwners is the act side of the reconciler. A nil *reconcileOwners
// owns nothing: every method is safe on it.
type reconcileOwners struct {
	rooms   map[string]bool
	ids     []string
	actions reconcileActions
	now     func() time.Time
	logf    func(format string, args ...any)

	mu      sync.Mutex
	actors  map[string]*reconcileActor
	volumes map[string]*volumeOwner

	sent, failed, gaveUp atomic.Uint64
}

func newReconcileOwners(ids []string, actions reconcileActions, now func() time.Time, logf func(string, ...any)) *reconcileOwners {
	if len(ids) == 0 {
		return nil
	}
	if actions.run == nil {
		actions.run = func(f func()) { go f() }
	}
	o := &reconcileOwners{rooms: map[string]bool{}, actions: actions, now: now, logf: logf, actors: map[string]*reconcileActor{}, volumes: map[string]*volumeOwner{}}
	for _, id := range ids {
		o.rooms[id] = true
		o.ids = append(o.ids, id)
	}
	return o
}

func (o *reconcileOwners) owns(roomID string) bool {
	return o != nil && roomID != "" && o.rooms[roomID]
}

func (o *reconcileOwners) actor(roomID string) *reconcileActor {
	o.mu.Lock()
	defer o.mu.Unlock()
	a := o.actors[roomID]
	if a == nil {
		a = &reconcileActor{}
		o.actors[roomID] = a
	}
	return a
}

// dispatch hands every owned room's step to its actor.
func (r *reconciler) dispatch(acts []reconcileAct) {
	for _, a := range acts {
		r.owners.act(a)
	}
}

// act sends one owned room's step when its actor admits it.
func (o *reconcileOwners) act(a reconcileAct) {
	if !o.owns(a.room) {
		return
	}
	actor := o.actor(a.room)
	now := o.now()
	if !a.step.acts() {
		actor.settled(a.want.String(), a.step)
		return
	}
	step, ok, why := a.step, true, ""
	if o.actions.policy != nil {
		step, ok, why = o.actions.policy(a.room, a.want, a.step, a.held)
	}
	if !ok && why == "" {
		return // not yet (a selection waits for the engine's own route move)
	}
	if !ok {
		if actor.hold(a.want.String(), a.step.String(), why) {
			o.logf("reconcile[%s] holds next=%s (%s)", a.room, a.step, why)
		}
		return
	}
	if actor.busy.Load() {
		return // one step at a time per room
	}
	send, giveUp := actor.decide(now, a.want.String(), step.String())
	if giveUp {
		o.gaveUp.Add(1)
		o.logf("reconcile[%s] gave_up next=%s after %d tries (owner=reconciler; waits for the next command)", a.room, step, reconcileMaxTries)
		if o.actions.giveUp != nil {
			want := a.want
			o.actions.run(func() { o.actions.giveUp(a.room, want, step) })
		}
		return
	}
	if !send || !actor.busy.CompareAndSwap(false, true) {
		return
	}
	room := a.room
	o.actions.run(func() {
		defer actor.busy.Store(false)
		ok := o.actions.send(room, step)
		o.sent.Add(1)
		if !ok {
			o.failed.Add(1)
		}
		o.logf("reconcile[%s] sent=%s ok=%t by=reconciler", room, step, ok)
		owntoneCachesDirty() // observe the effect, not the old view
	})
}

// count adds the owner's counters and room states to /api/state.
func (o *reconcileOwners) count(c *reconcileCounters) {
	if o == nil {
		return
	}
	c.Mode = reconcileModeAct
	c.Owned = append([]string(nil), o.ids...)
	c.Sent, c.Failed, c.GaveUp = o.sent.Load(), o.failed.Load(), o.gaveUp.Load()
	for _, id := range o.ids {
		st := c.Rooms[id]
		if st.Want == "" {
			st.Want, st.Next = "none", "none"
		}
		st.Owner, st.State = "reconciler", o.actor(id).state()
		c.Rooms[id] = st
	}
}

// --- one room's actor (pure apart from busy) ----------------------------------------

type reconcileActor struct {
	mu       sync.Mutex
	wantKey  string
	stepKey  string
	tries    int
	lastSent time.Time
	gaveUp   bool
	holding  string // the step held by policy (logged once)
	busy     atomic.Bool
}

// newWish resets the actor when what the room wants changed (a new command).
func (a *reconcileActor) newWishLocked(wantKey string) {
	if wantKey != a.wantKey {
		a.wantKey, a.stepKey, a.tries, a.gaveUp, a.holding = wantKey, "", 0, false, ""
	}
}

// decide admits one send of stepKey: at most reconcileMaxTries, spaced by
// reconcileRetryAfter; the try after the last one is the give-up.
func (a *reconcileActor) decide(now time.Time, wantKey, stepKey string) (send, giveUp bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.newWishLocked(wantKey)
	a.holding = ""
	if a.gaveUp {
		return false, false
	}
	if stepKey != a.stepKey {
		a.stepKey, a.tries = stepKey, 0
	}
	if a.tries > 0 && now.Sub(a.lastSent) < reconcileRetryAfter {
		return false, false
	}
	if a.tries >= reconcileMaxTries {
		a.gaveUp = true
		return false, true
	}
	a.tries++
	a.lastSent = now
	return true, false
}

// settled: the plan is none (converged) or wait. Converged clears the tries.
func (a *reconcileActor) settled(wantKey string, s reconcileStep) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.newWishLocked(wantKey)
	a.holding = ""
	if s.Kind == "none" {
		a.stepKey, a.tries = "", 0
	}
}

// hold records a step the policy keeps back; true the first time (log once).
func (a *reconcileActor) hold(wantKey, stepKey, why string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.newWishLocked(wantKey)
	key := stepKey + "|" + why
	if a.holding == key {
		return false
	}
	a.holding = key
	return true
}

func (a *reconcileActor) state() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.gaveUp:
		return "gave_up"
	case a.holding != "":
		return "holding"
	case a.tries > 0:
		return "acting"
	}
	return "idle"
}

// --- policy: what the owner may send --------------------------------------------------

// reconcileSelectAfter: on the bound Native route a selection is sent only
// after the plan held this long, so the engine's own route move lands first
// (0.26.115: a selection during that move gave alias_conflict). The watchdog
// it replaces waited 2-4 s.
const reconcileSelectAfter = 3 * time.Second

// reconcilePolicy is the pure rule for what an owned room's step becomes.
// boundRoute: the engine's Native route is bound (the engine routes the HomePod).
func reconcilePolicy(want desiredRoom, s reconcileStep, boundRoute bool, held time.Duration) (reconcileStep, bool, string) {
	switch {
	case s.Kind == "select_output" && s.Player == playerSpotify && boundRoute && held < reconcileSelectAfter:
		return s, false, ""
	case s.Kind == "librespot_play", s.Kind == "radio_play",
		s.Kind == "librespot_load" && s.Why == "no_session":
		return s, false, "never_starts_audio"
	case s.Kind == "deselect_output" && s.Player == playerSpotify && boundRoute:
		return s, false, "engine_routes"
	case s.Kind == "owntone_stop" && s.Player == playerSpotify && boundRoute:
		// Under the Native owner OwnTone's plain stop does nothing (204).
		if want.Source == sourceSpotify && want.Playing && s.Why == "starved_pause" {
			resumed := step("owntone_play", playerSpotify, "", "starved_pause")
			return resumed, true, ""
		}
		return s, false, "engine_owns_transport"
	}
	return s, true, ""
}

// soundStep: a step on the way to sound; its give-up pauses the room honestly.
func soundStep(s reconcileStep) bool {
	switch s.Kind {
	case "select_output", "deselect_output", "owntone_play", "owntone_stop", "librespot_load":
		return true
	}
	return false
}

// --- stand-down of the other writers --------------------------------------------------

var standDown = struct {
	sync.Mutex
	logged map[string]bool
}{logged: map[string]bool{}}

// reconcileOwnsAny: single_owner names a room (false by default: no extra work).
func reconcileOwnsAny() bool {
	rc := reconcileRunning.Load()
	return rc != nil && rc.owners != nil
}

// reconcileStandsDown reports whether writer must leave roomID to the
// reconciler. It logs »owner=reconciler« once each time that starts.
func reconcileStandsDown(writer, roomID string) bool {
	rc := reconcileRunning.Load()
	owned := rc != nil && rc.owners.owns(roomID)
	key := writer + "|" + roomID
	standDown.Lock()
	defer standDown.Unlock()
	if !owned {
		delete(standDown.logged, key)
		return false
	}
	if !standDown.logged[key] {
		standDown.logged[key] = true
		rc.logf("%s[%s]: owner=reconciler (stands down)", writer, roomID)
	}
	return true
}

// owntoneCachesDirty makes the reconciler read both OwnTones again.
func owntoneCachesDirty() {
	owntoneCaches.mu.Lock()
	caches := make([]*owntoneCache, 0, len(owntoneCaches.byPort))
	for _, c := range owntoneCaches.byPort {
		caches = append(caches, c)
	}
	owntoneCaches.mu.Unlock()
	for _, c := range caches {
		c.mu.Lock()
		c.dirty = true
		c.mu.Unlock()
	}
}

// --- production effects -----------------------------------------------------------------

// roomHold is what holds the primary engine's rooms: released, tone, duck.
func roomHold(now time.Time) string {
	primary := primaryRoom()
	if primary == nil || mgr == nil {
		return ""
	}
	rt := mgr.runtime(primary.ID)
	if rt == nil {
		return ""
	}
	switch {
	case fileExists(releasedPath(primary)):
		return "released"
	case rt.tonePlaying.Load():
		return "tone"
	case rt.att.snapshot(now).Active:
		return "duck"
	}
	return ""
}

// engineBoundRoute: the engine's Native route is bound (it routes the HomePod).
func engineBoundRoute() bool {
	primary := primaryRoom()
	if primary == nil || mgr == nil {
		return false
	}
	if rt := mgr.runtime(primary.ID); rt != nil {
		gl := rt.live.Get()
		return gl.AliasBinding != nil && gl.AliasBinding.valid()
	}
	return false
}

func productionReconcileActions() reconcileActions {
	return reconcileActions{
		policy: func(_ string, want desiredRoom, s reconcileStep, held time.Duration) (reconcileStep, bool, string) {
			return reconcilePolicy(want, s, engineBoundRoute(), held)
		},
		send:   sendReconcileStep,
		giveUp: reconcileGiveUp,
		volume: productionVolumeOwner,
		hold:   func(string) string { return roomHold(time.Now()) },
	}
}

// sendReconcileStep sends one idempotent step for an owned room.
func sendReconcileStep(roomID string, s reconcileStep) bool {
	primary, room := primaryRoom(), roomByID(roomID)
	if primary == nil || room == nil {
		return false
	}
	ok := sendStep(primary, room, s)
	reconcileDid(roomID, s.Kind, s.Player, s.Output, "reconciler", ok)
	return ok
}

func sendStep(primary, room *Room, s reconcileStep) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	base := primary.OwnTone
	if s.Player == playerRadio {
		base = radioOwner.base
	}
	switch s.Kind {
	case "select_output":
		if s.Player == playerRadio {
			return selectOnOwntoneAt(base, s.Output)
		}
		// The watchdog's proven re-selection: start level first, never loud.
		return watchdogReselect(base, s.Output)
	case "deselect_output":
		return deselectOnOwnTone(base, s.Output)
	case "owntone_play":
		return owntoneTransport(base, "play") == nil
	case "owntone_stop":
		return owntoneStop(base)
	case "librespot_pause":
		return librespotTransport(primary.Librespot, "pause") == nil
	case "librespot_load":
		rt := mgr.runtime(primary.ID)
		if rt == nil {
			return false
		}
		snap, ok := capturePlaybackSnapshot(primary.Librespot, &rt.live, room.ID)
		if !ok {
			return false
		}
		mark, measured := enginePCMBytes(primary)
		t := currentHeal()
		return reloadAtPosition(primary.Librespot, snap, t) && soundFollows(primary, mark, measured, resumeReloadPCMWait, t)
	case "set_volume":
		if s.Player == playerRadio {
			return radioOwner.setVolume(ctx, s.Output, s.Volume) == nil
		}
		if v := reconcileRunning.Load(); v != nil {
			if owner := v.owners.volume(room.ID); owner != nil {
				owner.set(s.Volume, volumeByReconciler)
				return true
			}
		}
		return setQuietRoomVolume(primary, room, s.Volume) == nil
	case "radio_stop":
		if s.Why == "two_senders" {
			radioOwner.yield(ctx, room.ID) // Spotify is wanted: the radio gives the speaker back
			return !radioOwner.playingOn(room.ID)
		}
		_, err := radioOwner.execute(ctx, radioCommand{Action: "stop", ActionID: roomControlActionID()})
		return err == nil
	}
	return false
}

// deselectOnOwnTone deselects one output and keeps the others selected.
func deselectOnOwnTone(base, outputID string) bool {
	devs, ok := fetchOutputsFrom(base)
	if !ok {
		return false
	}
	keep := []string{}
	for _, d := range devs {
		if d.Selected && d.ID != outputID {
			keep = append(keep, d.ID)
		}
	}
	return owntonePutJSON(base, "/api/outputs/set", map[string]any{"outputs": keep})
}

func owntonePutJSON(base, path string, body any) bool {
	raw, err := json.Marshal(body)
	if err != nil {
		return false
	}
	req, err := http.NewRequest(http.MethodPut, base+path, bytes.NewReader(raw))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// reconcileGiveUp: a room that should play and could not be healed is paused
// honestly (never a silent "playing"); other steps only stop trying.
func reconcileGiveUp(roomID string, want desiredRoom, s reconcileStep) {
	if !(want.Source == sourceSpotify && want.Playing && soundStep(s)) {
		return
	}
	primary := primaryRoom()
	if primary == nil {
		return
	}
	_ = librespotTransport(primary.Librespot, "pause")
	stopOwnToneAfterPause(primary.OwnTone)
	desiredCommand(roomID, sourceSpotify, false, "reconcile_gave_up")
	recordRoomRecovery(roomID, recoveryStopped, "reconcile_gave_up")
	log.Printf("reconcile[%s]: %s not healed; room paused", roomID, s.Kind)
}

// reconcileVolumeCommand puts a room-control volume on an owned room's
// HomePod now (latest wins) and tells Spotify once, ~1 s after the last
// change. false: not owned or held: the caller's path runs as before.
func reconcileVolumeCommand(roomID string, level int) bool {
	rc := reconcileRunning.Load()
	if rc == nil || !rc.owners.owns(roomID) {
		return false
	}
	return rc.owners.volumeCommand(roomID, level)
}

// bridgeOwnedTick is the room bridge's whole tick for an owned room: no route,
// transport or volume writes (the reconciler and the volume owner do those).
// Only a voice duck keeps its own cleanup, and the pause clock keeps counting.
func bridgeOwnedTick(room *Room, live *glLive, att *attention, gl glStatus) {
	now := time.Now()
	att.expire(now)
	st := att.snapshot(now)
	if st.Active || st.Contract == "native_attention_v1" && st.Outcome != "released" {
		selected := ""
		nativeRequest := live.nativeCatalogRequest()
		if devs, ok := fetchOutputsFrom(room.OwnTone); ok {
			live.observeNativeDevices(devs, nativeRequest)
			for _, d := range devs {
				if d.Selected {
					selected = d.ID
					break
				}
			}
		}
		if st.Active {
			// While a duck holds the room, volume runs as before (engine ->
			// Native manual level under the duck's cap).
			att.nativeManualReconcile(room.OwnTone, live)
		}
		att.nativeReconcile(room.OwnTone, selected, false)
	}
	spotifyPause.observe(gl.Active && gl.Paused && !gl.Stopped, now)
}
