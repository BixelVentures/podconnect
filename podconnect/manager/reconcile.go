package main

// Desired-state reconciler, in SHADOW mode (sound step 2).
//
// One desired state per room, changed only by explicit commands and last
// command wins:
//
//	desired[room] = {source: spotify|radio|none, playing, volume, since}
//
// The commands are /api/room-control, /api/room-switch, a room-content commit,
// a radio action, the Spotify app (go-librespot playing/paused/volume events)
// and the HomePod's own volume (OwnTone volume notifications). It is persisted
// to one small file in /data. After 10 minutes with playing=false a room's
// desired state returns to none (the player rule): nothing is wanted there.
//
// On every room change (roomsChanged) and once a second the reconciler
// observes each room from memory (the engine's live state, an OwnTone
// player/outputs cache refreshed on OwnTone's notifications, the radio state,
// the engine's PCM bytes) and plans the ONE next idempotent step that moves the
// room towards the invariant
//
//	desired.playing ⇒ the source plays, exactly the room's output is selected
//	on the one OwnTone, that OwnTone plays (never pause), bytes flow (or the
//	radio's progress rises), and the observed volume is the desired one.
//
// Shadow mode never sends the step. It logs one line per change of plan
//
//	reconcile[<room>] want=<desired> have=<observation> next=<step> why=<reason>
//
// and, in the same format, each action the existing watchdog and room bridge
// actually take (did=<step> by=<watchdog|bridge|radio>), so three days of Green
// logs compare with one grep. Counters are on /api/state ("reconcile").
// Option reconcile_mode: shadow (default) | off.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	reconcileModeShadow = "shadow"
	reconcileModeOff    = "off"
	// reconcileModeAct is reported (never configured) while single_owner names rooms.
	reconcileModeAct = "act"

	sourceSpotify = "spotify"
	sourceRadio   = "radio"
	sourceNone    = "none"

	playerSpotify = "spotify" // Spotify's OwnTone
	playerRadio   = "radio"   // the radio's OwnTone

	// reconcileTick is the steady evaluation beside the room-change signal.
	reconcileTick = time.Second
	// reconcileIdleReset returns a room that has not played this long to none.
	reconcileIdleReset = 10 * time.Minute
	// reconcileStarveAfter: no PCM (or radio progress) this long while the
	// source and OwnTone both play is a stale stream.
	reconcileStarveAfter = 3 * time.Second
	// reconcileCacheMaxAge refreshes an OwnTone view that no notification has
	// renewed (its websocket was down).
	reconcileCacheMaxAge = 15 * time.Second
)

// reconcileSettle: a plan counts as changed once it has held this long, so the
// 200 ms bridge's own convergence is not logged as a plan. Replaced in tests.
var reconcileSettle = time.Second

// readReconcileMode is the reconcile_mode option: "off", or shadow by default.
func readReconcileMode() string {
	b, err := os.ReadFile(filepath.Join(dataDir, "options.json"))
	if err != nil {
		return reconcileModeShadow
	}
	var o struct {
		Mode string `json:"reconcile_mode"`
	}
	_ = json.Unmarshal(b, &o)
	if strings.TrimSpace(strings.ToLower(o.Mode)) == reconcileModeOff {
		return reconcileModeOff
	}
	return reconcileModeShadow
}

// --- desired state ------------------------------------------------------------

type desiredRoom struct {
	Source  string    `json:"source"`
	Playing bool      `json:"playing"`
	Volume  int       `json:"volume"` // 0..100, -1 = no wish
	Since   time.Time `json:"since"`  // last change of source or playing

	// PausePending: the engine reported a pause in an owned room less than
	// pauseDebounce ago. A Spotify track change is a pause and a play within
	// ~1 s, so the pause is not a command yet (never persisted).
	PausePending bool `json:"-"`
}

func noDesire() desiredRoom { return desiredRoom{Source: sourceNone, Volume: -1} }

func (d desiredRoom) String() string {
	if d.Source == sourceNone || d.Source == "" {
		return "none"
	}
	state := "paused"
	if d.Playing {
		state = "playing"
	}
	vol := "-"
	if d.Volume >= 0 {
		vol = fmt.Sprint(d.Volume)
	}
	return fmt.Sprintf("%s/%s/vol=%s", d.Source, state, vol)
}

// desiredStore holds desired[room] and persists it to one file, atomically.
type desiredStore struct {
	mu      sync.Mutex
	path    string
	rooms   map[string]desiredRoom
	now     func() time.Time
	logf    func(format string, args ...any)
	changes atomic.Uint64

	// pausePending holds the engine pauses of owned rooms that are not a
	// command yet (see pauseDebounce), by room.
	pausePending map[string]time.Time
}

func desiredPath() string { return filepath.Join(dataDir, "reconcile_desired.json") }

func newDesiredStore(path string, now func() time.Time, logf func(string, ...any)) *desiredStore {
	s := &desiredStore{path: path, rooms: map[string]desiredRoom{}, now: now, logf: logf, pausePending: map[string]time.Time{}}
	if raw, err := os.ReadFile(path); err == nil {
		var saved map[string]desiredRoom
		if json.Unmarshal(raw, &saved) == nil {
			for id, d := range saved {
				if id == "" || (d.Source != sourceSpotify && d.Source != sourceRadio) {
					continue
				}
				if d.Volume < -1 || d.Volume > 100 {
					d.Volume = -1
				}
				s.rooms[id] = d
			}
		}
	}
	return s
}

func (s *desiredStore) get(roomID string) desiredRoom {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.rooms[roomID]; ok {
		_, d.PausePending = s.pausePending[roomID]
		return d
	}
	return noDesire()
}

func (s *desiredStore) snapshot() map[string]desiredRoom {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]desiredRoom, len(s.rooms))
	for id, d := range s.rooms {
		_, d.PausePending = s.pausePending[id]
		out[id] = d
	}
	return out
}

// command records an explicit play/pause in a room (last command wins). One
// engine and one radio player: a source that starts playing here stops
// wanting to play in every other room.
func (s *desiredStore) command(roomID, source string, playing bool, by string) {
	if roomID == "" || (source != sourceSpotify && source != sourceRadio) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pausePending, roomID) // an explicit command decides
	now := s.now()
	changed := false
	if playing {
		for id, d := range s.rooms {
			if id != roomID && d.Source == source && d.Playing {
				d.Playing, d.Since = false, now
				s.rooms[id] = d
				s.logf("reconcile[%s] desired=%s by=%s (moved to %s)", id, d, by, roomID)
				changed = true
			}
		}
	}
	d, ok := s.rooms[roomID]
	if !ok {
		d = noDesire()
	}
	if d.Source != source || d.Playing != playing {
		d.Source, d.Playing, d.Since = source, playing, now
		s.rooms[roomID] = d
		s.logf("reconcile[%s] desired=%s by=%s", roomID, d, by)
		changed = true
	}
	if changed {
		s.changes.Add(1)
		s.saveLocked()
	}
}

// pendPause holds an engine pause of a room that wants Spotify playing: it
// becomes a command only when no "playing" follows within pauseDebounce.
func (s *desiredStore) pendPause(roomID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.rooms[roomID]
	if !ok || d.Source != sourceSpotify || !d.Playing {
		return
	}
	if _, pending := s.pausePending[roomID]; !pending {
		s.pausePending[roomID] = s.now()
		s.logf("reconcile[%s] pause pending (a track change plays again within %s)", roomID, pauseDebounce)
	}
}

// cancelPause drops a pending pause: "playing" came back (a track change).
func (s *desiredStore) cancelPause(roomID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, pending := s.pausePending[roomID]; !pending {
		return false
	}
	delete(s.pausePending, roomID)
	s.logf("reconcile[%s] pause was a track change, not a command", roomID)
	return true
}

// commitPauses turns the pauses that held pauseDebounce into commands.
func (s *desiredStore) commitPauses() {
	s.mu.Lock()
	now := s.now()
	var due []string
	for id, at := range s.pausePending {
		if now.Sub(at) >= pauseDebounce {
			due = append(due, id)
		}
	}
	s.mu.Unlock()
	sort.Strings(due)
	for _, id := range due {
		s.command(id, sourceSpotify, false, "spotify")
	}
}

// volume records an explicit level for a room; it keeps source and playing.
func (s *desiredStore) volume(roomID string, volume int, by string) {
	if roomID == "" || volume < 0 || volume > 100 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.rooms[roomID]
	if !ok {
		d = noDesire()
	}
	if d.Volume == volume {
		return
	}
	d.Volume = volume
	s.rooms[roomID] = d
	s.logf("reconcile[%s] desired=%s by=%s", roomID, d, by)
	s.changes.Add(1)
	s.saveLocked()
}

// expire returns every room that has not wanted to play for 10 min to none.
func (s *desiredStore) expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	changed := false
	for id, d := range s.rooms {
		if !d.Playing && now.Sub(d.Since) >= reconcileIdleReset {
			delete(s.rooms, id)
			s.logf("reconcile[%s] desired=none by=idle_10min", id)
			changed = true
		}
	}
	if changed {
		s.changes.Add(1)
		s.saveLocked()
	}
}

// saveLocked writes the file atomically (temporary file, then rename).
func (s *desiredStore) saveLocked() {
	if s.path == "" {
		return
	}
	raw, err := json.Marshal(s.rooms)
	if err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		s.logf("reconcile: desired state not saved: %v", err)
		return
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		s.logf("reconcile: desired state not saved: %v", err)
	}
}

// --- observation --------------------------------------------------------------

// reconcileHave is what a room actually does, read from memory.
type reconcileHave struct {
	Known bool   // Spotify's OwnTone has been read
	Hold  string // released, tone or duck: the room is held by something else

	EngineActive  bool // the one Spotify engine has a session
	EnginePlaying bool // ... and plays (not paused/stopped)
	EngineHere    bool // ... routed to this room

	SpotifyState  string   // Spotify's OwnTone player: play, pause, stop ("" unknown)
	SpotifyOutput string   // this room's output on Spotify's OwnTone ("" not listed)
	SpotifyHere   bool     // that output is selected
	SpotifyOthers []string // other selected outputs on Spotify's OwnTone
	SpotifyVolume int      // that output's level (-1 unknown)

	PCMMeasured bool
	PCMStill    time.Duration // no PCM this long while engine and OwnTone play

	RadioKnown    bool     // the radio's OwnTone has been read
	RadioHere     bool     // the radio plays on this room
	RadioOutput   string   // this room's output on the radio's OwnTone
	RadioSelected bool     // that output is selected there
	RadioOthers   []string // other selected outputs on the radio's OwnTone
	RadioState    string   // the radio's OwnTone player state
	RadioStill    time.Duration
	RadioVolume   int
}

func (h reconcileHave) String() string {
	if h.Hold != "" {
		return "hold=" + h.Hold
	}
	if !h.Known {
		return "unobserved"
	}
	engine := "none"
	switch {
	case h.EnginePlaying:
		engine = "playing"
	case h.EngineActive:
		engine = "paused"
	}
	if h.EngineActive {
		if h.EngineHere {
			engine += "@here"
		} else {
			engine += "@other"
		}
	}
	out := "missing"
	switch {
	case h.SpotifyOutput != "" && h.SpotifyHere:
		out = "here"
	case h.SpotifyOutput != "":
		out = "off"
	}
	if len(h.SpotifyOthers) > 0 {
		out += fmt.Sprintf("+%d", len(h.SpotifyOthers))
	}
	pcm := "-"
	if h.PCMMeasured {
		pcm = "flowing"
		if h.PCMStill > 0 {
			pcm = fmt.Sprintf("still%ds", int(h.PCMStill.Seconds()))
		}
	}
	radio := "-"
	if h.RadioHere {
		radio = "playing"
	}
	if h.RadioSelected {
		radio += ",out=here"
	}
	if h.RadioHere && h.RadioState != "" {
		radio += ",ot=" + h.RadioState
	}
	return fmt.Sprintf("engine=%s ot=%s out=%s pcm=%s vol=%s radio=%s",
		engine, orDash(h.SpotifyState), out, pcm, volWord(h.SpotifyVolume), radio)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func volWord(v int) string {
	if v < 0 {
		return "-"
	}
	return fmt.Sprint(v)
}

// --- planner --------------------------------------------------------------------

// reconcileStep is the one next idempotent step for a room.
type reconcileStep struct {
	Kind   string // none, wait, select_output, deselect_output, owntone_play, owntone_stop, librespot_play, librespot_pause, librespot_load, set_volume, radio_play, radio_stop
	Player string // spotify | radio: which OwnTone (select/deselect/owntone_*/set_volume)
	Output string
	Volume int
	Why    string
}

func (s reconcileStep) String() string {
	args := []string{}
	if s.Player != "" {
		args = append(args, s.Player)
	}
	if s.Output != "" {
		args = append(args, "out="+s.Output)
	}
	if s.Kind == "set_volume" {
		args = append(args, fmt.Sprint(s.Volume))
	}
	text := s.Kind
	if len(args) > 0 {
		text += "(" + strings.Join(args, ",") + ")"
	}
	if s.Why != "" {
		text += " why=" + s.Why
	}
	return text
}

// acts reports whether the step would send anything.
func (s reconcileStep) acts() bool { return s.Kind != "none" && s.Kind != "wait" }

func step(kind, player, output, why string) reconcileStep {
	return reconcileStep{Kind: kind, Player: player, Output: output, Why: why}
}

// planReconcile is the pure planner: desired + observation -> the one next step.
func planReconcile(want desiredRoom, have reconcileHave) reconcileStep {
	if want.Source != sourceSpotify && want.Source != sourceRadio {
		return step("none", "", "", "")
	}
	if have.Hold != "" {
		return step("wait", "", "", have.Hold)
	}
	if !have.Known {
		return step("wait", "", "", "unobserved")
	}
	switch {
	case want.Source == sourceSpotify && want.Playing && want.PausePending:
		return step("wait", "", "", "pause_debounce")
	case want.Source == sourceSpotify && want.Playing:
		return planSpotifyPlaying(want, have)
	case want.Source == sourceSpotify:
		return planSpotifyPaused(have)
	case want.Playing:
		return planRadioPlaying(want, have)
	}
	if have.RadioHere {
		return step("radio_stop", "", "", "paused_wanted")
	}
	return step("none", "", "", "")
}

func planSpotifyPlaying(want desiredRoom, have reconcileHave) reconcileStep {
	// K3: another sender holds the HomePod.
	if have.RadioHere {
		return step("radio_stop", "", "", "two_senders")
	}
	if have.RadioSelected {
		return step("deselect_output", playerRadio, have.RadioOutput, "two_senders")
	}
	// The source plays here.
	if !have.EngineActive {
		return step("librespot_load", "", "", "no_session")
	}
	if !have.EngineHere {
		return step("wait", "", "", "engine_in_other_room")
	}
	if !have.EnginePlaying {
		return step("librespot_play", "", "", "engine_paused")
	}
	// K1: exactly the room's output on the one OwnTone.
	if have.SpotifyOutput == "" {
		return step("wait", "", "", "output_missing")
	}
	if !have.SpotifyHere {
		return step("select_output", playerSpotify, have.SpotifyOutput, "wrong_output")
	}
	if len(have.SpotifyOthers) > 0 {
		return step("deselect_output", playerSpotify, have.SpotifyOthers[0], "wrong_output")
	}
	// K2: a pipe paused by starvation never restarts: stop it, then play.
	if have.SpotifyState == "pause" {
		return step("owntone_stop", playerSpotify, "", "starved_pause")
	}
	if have.SpotifyState != "play" {
		return step("owntone_play", playerSpotify, "", "output_stopped")
	}
	// K4: "playing" without bytes is a stale stream: load it again at its position.
	if have.PCMMeasured && have.PCMStill >= reconcileStarveAfter {
		return step("librespot_load", "", "", "no_pcm")
	}
	if s, ok := volumeStep(want, have.SpotifyVolume, playerSpotify, have.SpotifyOutput); ok {
		return s
	}
	return step("none", "", "", "")
}

func planSpotifyPaused(have reconcileHave) reconcileStep {
	if have.RadioHere {
		return step("radio_stop", "", "", "two_senders")
	}
	if have.EngineHere && have.EnginePlaying {
		return step("librespot_pause", "", "", "paused_wanted")
	}
	// Pause is OwnTone stop, never a pipe left on pause.
	if have.SpotifyHere && (have.SpotifyState == "play" || have.SpotifyState == "pause") {
		why := "paused_wanted"
		if have.SpotifyState == "pause" {
			why = "starved_pause"
		}
		return step("owntone_stop", playerSpotify, "", why)
	}
	return step("none", "", "", "")
}

func planRadioPlaying(want desiredRoom, have reconcileHave) reconcileStep {
	// K3: Spotify must not hold the same HomePod.
	if have.EngineHere && have.EnginePlaying {
		return step("librespot_pause", "", "", "two_senders")
	}
	if have.SpotifyHere && (have.SpotifyState == "play" || have.SpotifyState == "pause") {
		return step("owntone_stop", playerSpotify, "", "two_senders")
	}
	if !have.RadioHere {
		return step("radio_play", "", "", "radio_stopped")
	}
	if !have.RadioKnown {
		return step("wait", "", "", "radio_unobserved")
	}
	if have.RadioOutput == "" {
		return step("wait", "", "", "output_missing")
	}
	if !have.RadioSelected {
		return step("select_output", playerRadio, have.RadioOutput, "wrong_output")
	}
	if len(have.RadioOthers) > 0 {
		return step("deselect_output", playerRadio, have.RadioOthers[0], "wrong_output")
	}
	if have.RadioState == "pause" {
		return step("owntone_stop", playerRadio, "", "starved_pause")
	}
	if have.RadioState != "play" {
		return step("owntone_play", playerRadio, "", "output_stopped")
	}
	if have.RadioStill >= reconcileStarveAfter {
		return step("owntone_stop", playerRadio, "", "no_progress")
	}
	if s, ok := volumeStep(want, have.RadioVolume, playerRadio, have.RadioOutput); ok {
		return s
	}
	return step("none", "", "", "")
}

func volumeStep(want desiredRoom, observed int, player, output string) (reconcileStep, bool) {
	if want.Volume < 0 || observed < 0 || abs(observed-want.Volume) <= volTol {
		return reconcileStep{}, false
	}
	s := step("set_volume", player, output, "volume")
	s.Volume = want.Volume
	return s, true
}

// --- the shadow loop ------------------------------------------------------------

type reconcileRoomPlan struct {
	committed    string // want + next last logged
	pending      string
	pendingSince time.Time
	since        time.Time // when the committed plan was first seen
	want         string
	next         string
	have         string
}

type reconcileRoomState struct {
	Want string `json:"want"`
	Next string `json:"next"`
	// Owner is "reconciler" for a room the single_owner option names (its
	// only writer), State "acting", "holding" or "gave_up" there.
	Owner string `json:"owner,omitempty"`
	State string `json:"state,omitempty"`
}

type reconcileCounters struct {
	Mode           string                        `json:"mode"`
	Evaluations    uint64                        `json:"evaluations"`
	PlanChanges    uint64                        `json:"plan_changes"`
	WouldAct       uint64                        `json:"would_act"`
	Actual         uint64                        `json:"actual"`
	DesiredChanges uint64                        `json:"desired_changes"`
	Sent           uint64                        `json:"sent"` // always 0 in shadow mode
	Failed         uint64                        `json:"failed,omitempty"`
	GaveUp         uint64                        `json:"gave_up,omitempty"`
	Owned          []string                      `json:"owned,omitempty"` // the single_owner rooms
	Rooms          map[string]reconcileRoomState `json:"rooms"`
}

type reconciler struct {
	mode    string
	desired *desiredStore
	// observe reads every configured room's actual state (from memory).
	observe func(now time.Time, desired map[string]desiredRoom) map[string]reconcileHave
	now     func() time.Time
	logf    func(format string, args ...any)

	engineEvents chan engineEvent

	// owners are the rooms the reconciler acts for (nil: shadow everywhere).
	owners *reconcileOwners

	mu          sync.Mutex
	plans       map[string]*reconcileRoomPlan
	evaluations uint64
	planChanges uint64
	wouldAct    uint64
	actual      uint64
}

// reconcile is the running reconciler, nil when reconcile_mode is off.
var reconcileRunning atomic.Pointer[reconciler]

func newReconciler(mode string, desired *desiredStore, observe func(time.Time, map[string]desiredRoom) map[string]reconcileHave) *reconciler {
	return &reconciler{mode: mode, desired: desired, observe: observe, now: time.Now, logf: log.Printf, plans: map[string]*reconcileRoomPlan{}, engineEvents: make(chan engineEvent, 64)}
}

// evaluate plans every room once. Shadow mode only logs and counts; a room
// the single_owner option names gets its step sent (reconcile_act.go).
func (r *reconciler) evaluate() {
	r.desired.expire()
	if r.owners != nil {
		r.desired.commitPauses()
	}
	now := r.now()
	desired := r.desired.snapshot()
	haves := r.observe(now, desired)
	ids := make([]string, 0, len(haves))
	for id := range haves {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var acts []reconcileAct
	defer func() { r.dispatch(acts) }() // after the lock is released
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evaluations++
	for id := range r.plans {
		if _, ok := haves[id]; !ok {
			delete(r.plans, id) // the room was removed
		}
	}
	for _, id := range ids {
		want, ok := desired[id]
		if !ok {
			want = noDesire()
		}
		have := haves[id]
		next := planReconcile(want, have)
		p := r.plans[id]
		if p == nil {
			p = &reconcileRoomPlan{committed: "none|none"}
			r.plans[id] = p
		}
		p.have = have.String()
		key := want.String() + "|" + next.String()
		owned := r.owners.owns(id)
		if key == p.committed {
			p.pending = ""
			if owned {
				acts = append(acts, reconcileAct{room: id, want: want, step: next, held: now.Sub(p.since)})
			}
			continue
		}
		if key != p.pending {
			p.pending, p.pendingSince = key, now
		}
		if now.Sub(p.pendingSince) < reconcileSettle {
			continue
		}
		p.committed, p.pending, p.since = key, "", p.pendingSince
		p.want, p.next = want.String(), next.String()
		r.planChanges++
		if next.acts() {
			r.wouldAct++
		}
		r.logf("reconcile[%s] want=%s have=%s next=%s", id, want, have, next)
		if owned {
			acts = append(acts, reconcileAct{room: id, want: want, step: next, held: now.Sub(p.since)})
		}
	}
}

// did logs an action the existing watchdog/bridge actually took, in the plan's format.
func (r *reconciler) did(roomID string, s reconcileStep, by string, ok bool) {
	if roomID == "" {
		roomID = "-"
	}
	want := r.desired.get(roomID)
	r.mu.Lock()
	r.actual++
	have := "unobserved"
	if p := r.plans[roomID]; p != nil && p.have != "" {
		have = p.have
	}
	r.mu.Unlock()
	r.logf("reconcile[%s] want=%s have=%s did=%s by=%s ok=%t", roomID, want, have, s, by, ok)
}

func (r *reconciler) counters() *reconcileCounters {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := &reconcileCounters{Mode: r.mode, Evaluations: r.evaluations, PlanChanges: r.planChanges, WouldAct: r.wouldAct, Actual: r.actual, DesiredChanges: r.desired.changes.Load(), Rooms: map[string]reconcileRoomState{}}
	for id, p := range r.plans {
		want, next := p.want, p.next
		if want == "" {
			want, next = "none", "none"
		}
		c.Rooms[id] = reconcileRoomState{Want: want, Next: next}
	}
	r.owners.count(c)
	return c
}

// run evaluates on every room change and once a second until stop closes.
func (r *reconciler) run(stop <-chan struct{}) {
	t := time.NewTicker(reconcileTick)
	defer t.Stop()
	for {
		wake := roomsChanged.wait()
		select {
		case <-stop:
			return
		case <-t.C:
		case <-wake:
			// One burst of events (a start sends several) becomes one evaluation.
			select {
			case <-stop:
				return
			case <-time.After(roomsSettle):
			}
		}
		r.evaluate()
	}
}

// --- hooks: explicit commands and actual actions -----------------------------------

func desiredCommand(roomID, source string, playing bool, by string) {
	if rc := reconcileRunning.Load(); rc != nil {
		rc.desired.command(roomID, source, playing, by)
	}
}

func desiredVolume(roomID string, volume int, by string) {
	if rc := reconcileRunning.Load(); rc != nil {
		// In an owned room the HomePod's own level is checked against the
		// owner's writes first: its echo is no command.
		if by == "homepod" && rc.owners.owns(roomID) && !rc.owners.volumeFrom(roomID, volume, volumeByHomePod) {
			return
		}
		rc.desired.volume(roomID, volume, by)
	}
}

// desiredSource is the room's current desired source ("" when none).
func desiredSource(roomID string) string {
	if rc := reconcileRunning.Load(); rc != nil {
		if d := rc.desired.get(roomID); d.Source != sourceNone {
			return d.Source
		}
	}
	return ""
}

// reconcileDid logs an action the watchdog or the bridge actually took.
func reconcileDid(roomID, kind, player, output, by string, ok bool) {
	if rc := reconcileRunning.Load(); rc != nil {
		rc.did(roomID, reconcileStep{Kind: kind, Player: player, Output: output}, by, ok)
	}
}

func reconcileDidVolume(roomID, player, output string, volume int, by string) {
	if rc := reconcileRunning.Load(); rc != nil {
		rc.did(roomID, reconcileStep{Kind: "set_volume", Player: player, Output: output, Volume: volume}, by, true)
	}
}

type engineEvent struct {
	typ    string
	st     glStatus
	roomID string // the engine's own room
}

// queueEngineEvent hands an engine event to the reconciler in order (called
// under the live state's lock: never blocks, never reads files).
func queueEngineEvent(typ string, st glStatus, roomID string) {
	rc := reconcileRunning.Load()
	if rc == nil {
		return
	}
	switch typ {
	case "playing", "paused", "stopped", "not_playing", "inactive", "volume":
	default:
		return
	}
	if st.AliasBinding != nil {
		binding := *st.AliasBinding
		st.AliasBinding = &binding
	}
	select {
	case rc.engineEvents <- engineEvent{typ, st, roomID}:
	default:
		rc.logf("reconcile: engine event %s dropped (queue full)", typ)
	}
}

// queueVolumeAction hands an explicit engine volume (the Spotify app's slider
// or another API caller, never the manager's own write and never a restored
// level) to the reconciler. Only while single_owner names rooms: it is the
// owned room's volume command. Called under the live state's lock.
func queueVolumeAction(data map[string]any, st glStatus, roomID string) {
	rc := reconcileRunning.Load()
	if rc == nil || rc.owners == nil {
		return
	}
	origin, _ := data["origin"].(string)
	process, _ := data["manager_process"].(string)
	request, _ := data["request_id"].(string)
	value, ok := numField(data, "value")
	if origin != "spotify_connect" && origin != "api" || process != "" || request != "" || !ok || value < 0 || value > 100 {
		return
	}
	if st.AliasBinding != nil {
		binding := *st.AliasBinding
		st.AliasBinding = &binding
	}
	st.HasVol, st.VolPct = true, int(value)
	select {
	case rc.engineEvents <- engineEvent{"volume_action", st, roomID}:
	default:
		rc.logf("reconcile: engine event volume_action dropped (queue full)")
	}
}

// consumeEngineEvents records the queued engine events, one at a time.
func (r *reconciler) consumeEngineEvents(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case e := <-r.engineEvents:
			desiredFromEngineEvent(e.typ, e.st, e.roomID)
		}
	}
}

// bridgeRoomID is the room the one engine routes to, else fallback.
func bridgeRoomID(gl glStatus, fallback string) string {
	if reconcileRunning.Load() == nil {
		return fallback
	}
	if id := spotifyRouteRoomID(gl, loadRooms()); id != "" {
		return id
	}
	return fallback
}

// desiredFromEngineEvent turns the Spotify app's play/pause/volume (go-librespot
// events) into commands for the room the engine routes to, else the engine's own
// room (the Native route has no alias), the same rule as the bridge's hooks.
func desiredFromEngineEvent(typ string, st glStatus, engineRoomID string) {
	rc := reconcileRunning.Load()
	if rc == nil {
		return
	}
	roomID := bridgeRoomID(st, engineRoomID)
	owned := rc.owners.owns(roomID)
	if typ == "volume_action" {
		// The Spotify app moved the level in an owned room: the owner puts it on
		// the HomePod now; the engine (and Spotify) already have it.
		if owned && !duckActive() && rc.desired.get(roomID).Source != sourceRadio && rc.owners.volumeFrom(roomID, st.VolPct, volumeBySpotify) {
			rc.desired.volume(roomID, st.VolPct, "spotify")
		}
		return
	}
	applyEngineEvent(rc.desired, roomID, typ, st, typ == "volume" && duckActive(), owned)
}

// applyEngineEvent records one engine event for roomID (the engine's room).
// debounce (an owned room): a pause is a command only when no "playing"
// follows within pauseDebounce (a track change is pause + play within ~1 s).
func applyEngineEvent(s *desiredStore, roomID, typ string, st glStatus, duck bool, debounce ...bool) {
	if roomID == "" {
		return
	}
	held := len(debounce) > 0 && debounce[0]
	switch typ {
	case "playing":
		if held && s.cancelPause(roomID) {
			return // the same wish as before the track change
		}
		s.command(roomID, sourceSpotify, true, "spotify")
	case "paused", "stopped", "not_playing", "inactive":
		// A Spotify pause does not undo a newer radio start in the room.
		if s.get(roomID).Source == sourceSpotify {
			if held && typ != "inactive" && s.get(roomID).Playing {
				s.pendPause(roomID)
				return
			}
			s.command(roomID, sourceSpotify, false, "spotify")
		}
	case "volume":
		// An owned room takes only explicit volume actions as wishes: a generic
		// volume event also carries a restored or remembered level (often 100 %).
		if st.HasVol && !duck && !held && s.get(roomID).Source != sourceRadio {
			s.volume(roomID, st.VolPct, "spotify")
		}
	}
}

// duckActive: a voice duck is a temporary ceiling, never a wish.
func duckActive() bool {
	primary := primaryRoom()
	if primary == nil || mgr == nil {
		return false
	}
	if rt := mgr.runtime(primary.ID); rt != nil {
		return rt.att.snapshot(time.Now()).Active
	}
	return false
}

// desiredFromRoomControl records a /api/room-control command.
func desiredFromRoomControl(roomID, action string, volume *int, radio bool) {
	source := sourceSpotify
	if radio {
		source = sourceRadio
	}
	switch action {
	case "pause":
		desiredCommand(roomID, source, false, "room-control")
	case "resume":
		if !radio {
			desiredCommand(roomID, source, true, "room-control")
		}
	case "volume":
		if volume != nil {
			desiredVolume(roomID, *volume, "room-control")
		}
	}
}

// desiredFromRadio records a radio action (start, stop, move, volume).
func desiredFromRadio(q radioCommand, room *Room, before radioState) {
	switch q.Action {
	case "start", "move":
		if q.Action == "move" && before.TargetID != "" && room != nil && before.TargetID != room.ID {
			desiredCommand(before.TargetID, sourceRadio, false, "radio")
		}
		if room != nil {
			desiredCommand(room.ID, sourceRadio, true, "radio")
			if q.VolumePercent != nil {
				desiredVolume(room.ID, *q.VolumePercent, "radio")
			}
		}
	case "stop":
		if before.TargetID != "" {
			desiredCommand(before.TargetID, sourceRadio, false, "radio")
		}
	case "volume":
		if before.TargetID != "" && q.VolumePercent != nil {
			desiredVolume(before.TargetID, *q.VolumePercent, "radio")
		}
	}
}
