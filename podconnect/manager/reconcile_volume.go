package main

// Volume in an owned room (single_owner) is local: one canonical level.
//
//	a command (PodView/Control room-control)  -> HomePod now, Spotify once ~1 s after the last change
//	the Spotify app (an engine volume event)   -> HomePod now (Spotify already has it)
//	the HomePod's own buttons (OwnTone notify) -> Spotify once ~1 s after the last change
//
// The HomePod is set with OwnTone's plain per-output volume (PUT
// /api/player/volume?output_id=…): it changes the level only, never the
// selection or the route, so it works beside the engine's bound Native route
// (the route lesson of 0.26.115 is about selection), and it is the call a stock
// OwnTone has too. The engine (which "puts state" to Spotify on every change,
// 429 during a wall drag) gets the level once, trailing; its write carries the
// manager's identity, so the engine's volume_action is not re-applied as a
// manual HomePod level.
//
// Latest wins: a level a newer one replaced before it was written is never
// written. No echo: a level the owner itself wrote (HomePod or engine, within
// volumeEchoWindow, ± volTol) that comes back as an observation is not a
// command, and an observation within volTol of the canonical level changes
// nothing.

import (
	"sync"
	"time"
)

const (
	volumeByCommand    = "command"
	volumeBySpotify    = "spotify"
	volumeByHomePod    = "homepod"
	volumeByReconciler = "reconciler"
)

// volumeEngineTrail: Spotify is told this long after the last change.
// Replaced in tests.
var volumeEngineTrail = time.Second

// volumeEchoWindow: how long a written level is remembered as the owner's own.
const volumeEchoWindow = 3 * time.Second

type volumeMark struct {
	level int
	at    time.Time
}

// volumeCore is the pure volume owner of one room.
type volumeCore struct {
	level      int // canonical, -1 unknown
	homepod    int // level waiting for the HomePod, -1 none
	engineDue  time.Time
	hpSent     []volumeMark
	engineSent []volumeMark
}

func newVolumeCore() volumeCore { return volumeCore{level: -1, homepod: -1} }

func recentLevel(marks []volumeMark, level int, now time.Time) bool {
	for _, m := range marks {
		if now.Sub(m.at) <= volumeEchoWindow && abs(m.level-level) <= volTol {
			return true
		}
	}
	return false
}

func remember(marks []volumeMark, level int, now time.Time) []volumeMark {
	kept := marks[:0]
	for _, m := range marks {
		if now.Sub(m.at) <= volumeEchoWindow {
			kept = append(kept, m)
		}
	}
	return append(kept, volumeMark{level, now})
}

// apply records one level from by. false: an echo or no change (not a command).
func (c *volumeCore) apply(level int, by string, now time.Time) bool {
	if level < 0 || level > 100 {
		return false
	}
	switch by {
	case volumeBySpotify:
		if recentLevel(c.engineSent, level, now) {
			return false // our own trailing write, reported back by the engine
		}
	case volumeByHomePod:
		if recentLevel(c.hpSent, level, now) {
			return false // our own HomePod write, notified back by OwnTone
		}
	}
	switch {
	case by == volumeByReconciler:
		// A repair: the HomePod drifted from the canonical level; always written.
	case by == volumeByCommand:
		if level == c.level && c.homepod < 0 {
			return true // the same wish again: already there
		}
	case c.level >= 0 && abs(level-c.level) <= volTol:
		return false
	}
	c.level = level
	if by != volumeByHomePod {
		c.homepod = level // the newest replaces a level not yet written
	}
	switch by {
	case volumeBySpotify:
		c.engineDue = time.Time{} // Spotify has the newest already
	case volumeByReconciler:
		// The reconciler only repairs the HomePod; Spotify keeps its level.
	default:
		c.engineDue = now.Add(volumeEngineTrail) // trailing: restarts on each change
	}
	return true
}

// takeHomePod hands out the level to write to the HomePod now, if any.
func (c *volumeCore) takeHomePod(now time.Time) (int, bool) {
	if c.homepod < 0 {
		return 0, false
	}
	level := c.homepod
	c.homepod = -1
	c.hpSent = remember(c.hpSent, level, now)
	return level, true
}

// takeEngine hands out the one trailing engine level once it is due.
func (c *volumeCore) takeEngine(now time.Time) (int, bool) {
	if c.engineDue.IsZero() || now.Before(c.engineDue) || c.level < 0 {
		return 0, false
	}
	c.engineDue = time.Time{}
	c.engineSent = remember(c.engineSent, c.level, now)
	return c.level, true
}

// volumeOwner runs one room's core: one writer goroutine, latest wins.
type volumeOwner struct {
	room    string
	mu      sync.Mutex
	core    volumeCore
	now     func() time.Time
	kick    chan struct{}
	homepod func(level int) error // the room's HomePod output on OwnTone
	engine  func(level int)       // the engine (Spotify Connect), trailing
	logf    func(format string, args ...any)
}

func newVolumeOwner(room string, homepod func(int) error, engine func(int), now func() time.Time, logf func(string, ...any)) *volumeOwner {
	return &volumeOwner{room: room, core: newVolumeCore(), now: now, kick: make(chan struct{}, 1), homepod: homepod, engine: engine, logf: logf}
}

// set records a level; true when it was a command (not an echo).
func (v *volumeOwner) set(level int, by string) bool {
	v.mu.Lock()
	ok := v.core.apply(level, by, v.now())
	v.mu.Unlock()
	if ok {
		select {
		case v.kick <- struct{}{}:
		default:
		}
	}
	return ok
}

// level is the canonical level (-1 unknown).
func (v *volumeOwner) level() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.core.level
}

// step writes what is due now; false when nothing was.
func (v *volumeOwner) step() bool {
	v.mu.Lock()
	hp, okHP := v.core.takeHomePod(v.now())
	v.mu.Unlock()
	if okHP {
		if err := v.homepod(hp); err != nil {
			v.logf("volume [%s]: HomePod %d%% failed: %v (owner=reconciler)", v.room, hp, err)
		} else {
			v.logf("volume [%s]: -> HomePod %d%% (owner=reconciler)", v.room, hp)
		}
		return true
	}
	v.mu.Lock()
	eng, okEngine := v.core.takeEngine(v.now())
	v.mu.Unlock()
	if okEngine {
		v.engine(eng)
		v.logf("volume [%s]: -> Spotify %d%% once, after the last change (owner=reconciler)", v.room, eng)
		return true
	}
	return false
}

// run writes until stop closes.
func (v *volumeOwner) run(stop <-chan struct{}) {
	for {
		for v.step() {
		}
		v.mu.Lock()
		due := v.core.engineDue
		v.mu.Unlock()
		var timer <-chan time.Time
		if !due.IsZero() {
			t := time.NewTimer(max(due.Sub(v.now()), 0))
			timer = t.C
			select {
			case <-stop:
				t.Stop()
				return
			case <-v.kick:
				t.Stop()
			case <-timer:
			}
			continue
		}
		select {
		case <-stop:
			return
		case <-v.kick:
		}
	}
}

// --- the owners' volume side --------------------------------------------------------

// volume returns the room's volume owner, made on first use (nil: none).
func (o *reconcileOwners) volume(roomID string) *volumeOwner {
	if !o.owns(roomID) || o.actions.volume == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	v := o.volumes[roomID]
	if v == nil {
		v = o.actions.volume(roomID)
		if v == nil {
			return nil
		}
		o.volumes[roomID] = v
	}
	return v
}

func (o *reconcileOwners) held(roomID string) bool {
	return o.actions.hold != nil && o.actions.hold(roomID) != ""
}

// volumeFrom records an observed level (the Spotify app, the HomePod). false:
// it is the owner's own echo, not a command. While the room is held (duck,
// tone, released) the owner does not write and the level is recorded as before.
func (o *reconcileOwners) volumeFrom(roomID string, level int, by string) bool {
	v := o.volume(roomID)
	if v == nil || o.held(roomID) {
		return true
	}
	return v.set(level, by)
}

// volumeCommand puts a commanded level on the room (false: held or no owner).
func (o *reconcileOwners) volumeCommand(roomID string, level int) bool {
	v := o.volume(roomID)
	if v == nil || o.held(roomID) {
		return false
	}
	v.set(level, volumeByCommand)
	return true
}

// productionVolumeOwner writes the room's HomePod output on Spotify's OwnTone
// and, trailing, the engine when it plays to this room.
func productionVolumeOwner(roomID string) *volumeOwner {
	homepod := func(level int) error {
		primary, room := primaryRoom(), roomByID(roomID)
		if primary == nil || room == nil {
			return errRoomOutput
		}
		return setQuietRoomVolume(primary, room, level)
	}
	engine := func(level int) {
		primary := primaryRoom()
		if primary == nil || mgr == nil {
			return
		}
		rt := mgr.runtime(primary.ID)
		if rt == nil {
			return
		}
		gl := rt.live.Get()
		if !gl.Active || bridgeRoomID(gl, primary.ID) != roomID {
			return // the engine plays elsewhere: its level is not this room's
		}
		if gl.HasVol && abs(gl.VolPct-level) <= volTol {
			return // Spotify already shows it
		}
		if attentionManagerProcess() != "" {
			setLibrespotVolumePctOwned(primary.Librespot, level)
			return
		}
		setLibrespotVolumePct(primary.Librespot, level)
	}
	v := newVolumeOwner(roomID, homepod, engine, time.Now, log.Printf)
	go v.run(make(chan struct{}))
	return v
}
