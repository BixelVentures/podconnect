package main

// The reconciler's production observation (see reconcile.go). Everything is
// read from memory: the engine's live state, the radio state and the engine's
// PCM byte counter. The two OwnTones are read through a small cache that is
// refreshed only when OwnTone notifies a change (player, outputs, volume), or
// when no notification renewed it for reconcileCacheMaxAge. Its reads are GETs.

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

type owntoneView struct {
	read     bool
	at       time.Time
	state    string
	progress int64
	outputs  []device
}

type owntoneCache struct {
	player string // playerSpotify | playerRadio
	base   string

	mu     sync.Mutex
	dirty  bool
	volume bool // a volume notification came since the last read
	view   owntoneView

	// Replaced in tests.
	readOutputs func(base string) ([]device, bool)
	readPlayer  func(base string) (string, int64)
}

var owntoneCaches struct {
	mu     sync.Mutex
	byPort map[int]*owntoneCache
}

func newOwnToneCache(player, base string) *owntoneCache {
	return &owntoneCache{player: player, base: base, dirty: true, readOutputs: fetchOutputsFrom, readPlayer: owntonePlayerProgress}
}

// registerOwnToneCache attaches a cache to one OwnTone's notification port.
func registerOwnToneCache(wsPort int, player, base string) *owntoneCache {
	c := newOwnToneCache(player, base)
	owntoneCaches.mu.Lock()
	defer owntoneCaches.mu.Unlock()
	if owntoneCaches.byPort == nil {
		owntoneCaches.byPort = map[int]*owntoneCache{}
	}
	owntoneCaches.byPort[wsPort] = c
	return c
}

// owntoneNotified marks the OwnTone on wsPort changed. msg is its
// {"notify":[...]} message (nil on a (re)connect: anything may have changed).
func owntoneNotified(wsPort int, msg []byte) {
	owntoneCaches.mu.Lock()
	c := owntoneCaches.byPort[wsPort]
	owntoneCaches.mu.Unlock()
	if c == nil {
		return
	}
	volume := false
	if msg != nil {
		var n struct {
			Notify []string `json:"notify"`
		}
		if json.Unmarshal(msg, &n) == nil {
			for _, kind := range n.Notify {
				volume = volume || kind == "volume"
			}
		}
	}
	c.mu.Lock()
	c.dirty = true
	c.volume = c.volume || volume
	c.mu.Unlock()
}

// current returns the view, read again when notified, forced or too old. The
// second result lists outputs whose level changed with a volume notification.
func (c *owntoneCache) current(now time.Time, force bool) (owntoneView, []device) {
	if c == nil {
		return owntoneView{}, nil
	}
	c.mu.Lock()
	stale := c.dirty || force || !c.view.read || now.Sub(c.view.at) >= reconcileCacheMaxAge
	volume := c.volume
	previous := c.view
	if !stale {
		c.mu.Unlock()
		return previous, nil
	}
	c.dirty, c.volume = false, false
	c.mu.Unlock()

	outputs, ok := c.readOutputs(c.base)
	state, progress := "", int64(-1)
	if ok {
		state, progress = c.readPlayer(c.base)
	}
	view := owntoneView{read: ok, at: now, state: state, progress: progress, outputs: outputs}
	var changed []device
	if volume && previous.read && ok {
		before := map[string]int{}
		for _, d := range previous.outputs {
			if d.hasVolume {
				before[d.ID] = d.volume
			}
		}
		for _, d := range outputs {
			if v, seen := before[d.ID]; seen && d.hasVolume && v != d.volume {
				changed = append(changed, d)
			}
		}
	}
	c.mu.Lock()
	c.view = view
	c.mu.Unlock()
	return view, changed
}

// roomOutput finds a room's output in one OwnTone's outputs (by id, then name).
func roomOutput(outputs []device, room *Room) (device, bool) {
	if room == nil {
		return device{}, false
	}
	if idx, _ := matchOutput(outputs, room.HomepodID, room.HomepodName); idx >= 0 {
		return outputs[idx], true
	}
	return device{}, false
}

// selectedExcept lists the selected outputs other than id.
func selectedExcept(outputs []device, id string) []string {
	var others []string
	for _, d := range outputs {
		if d.Selected && d.ID != id {
			others = append(others, d.ID)
		}
	}
	return others
}

// flowClock measures whether something advances while it should.
type flowClock struct {
	armed   bool
	armedAt time.Time
	mark    uint64
	flowAt  time.Time
}

// still reports how long nothing advanced while armed (0 when flowing or not armed).
func (f *flowClock) still(now time.Time, armed bool, value uint64, advanced bool) time.Duration {
	if !armed {
		f.armed = false
		return 0
	}
	if !f.armed {
		f.armed, f.armedAt, f.mark, f.flowAt = true, now, value, now
		return 0
	}
	if advanced {
		f.mark, f.flowAt = value, now
		return 0
	}
	since := f.flowAt
	if f.armedAt.After(since) {
		since = f.armedAt
	}
	return now.Sub(since)
}

type reconcileObserver struct {
	spotify *owntoneCache
	radio   *owntoneCache // nil when the radio is off
	pcm     flowClock
	radioP  flowClock
}

// observe reads every configured room once.
func (o *reconcileObserver) observe(now time.Time, desired map[string]desiredRoom) map[string]reconcileHave {
	rooms := loadRooms()
	out := map[string]reconcileHave{}
	var primary *Room
	for _, r := range rooms {
		if primary == nil || r.ID == "r0" {
			primary = r
		}
	}
	if primary == nil {
		return out
	}
	var gl glStatus
	hold := ""
	if mgr != nil {
		if rt := mgr.runtime(primary.ID); rt != nil {
			gl = rt.live.Get()
			switch {
			case fileExists(releasedPath(primary)):
				hold = "released"
			case rt.tonePlaying.Load():
				hold = "tone"
			case rt.att.snapshot(now).Active:
				hold = "duck"
			}
		}
	}
	radioWanted := false
	for _, d := range desired {
		radioWanted = radioWanted || d.Source == sourceRadio && d.Playing
	}
	spot, spotChanged := o.spotify.current(now, false)
	rad, radChanged := o.radio.current(now, radioWanted)

	enginePlaying := gl.Active && !gl.Paused && !gl.Stopped
	engineRoom := spotifyRouteRoomID(gl, rooms)
	bytes, measured := enginePCMBytes(primary)
	pcmStill := o.pcm.still(now, measured && enginePlaying && spot.state == "play", bytes, bytes >= o.pcm.mark+pcmFlowBytes)
	radioRoom := ""
	if radioOwner != nil {
		for _, r := range rooms {
			if radioOwner.playingOn(r.ID) {
				radioRoom = r.ID
			}
		}
	}
	progress := uint64(max(rad.progress, 0))
	radioStill := o.radioP.still(now, radioRoom != "" && rad.read && rad.state == "play", progress, progress != o.radioP.mark)

	for _, room := range rooms {
		h := reconcileHave{Known: spot.read, Hold: hold, SpotifyVolume: -1, RadioVolume: -1}
		h.EngineActive, h.EnginePlaying = gl.Active && !gl.Stopped, enginePlaying
		h.EngineHere = engineRoom == room.ID
		h.SpotifyState = spot.state
		if d, ok := roomOutput(spot.outputs, room); ok {
			h.SpotifyOutput, h.SpotifyHere = d.ID, d.Selected
			if d.hasVolume {
				h.SpotifyVolume = d.volume
			}
		}
		h.SpotifyOthers = selectedExcept(spot.outputs, h.SpotifyOutput)
		if h.EngineHere {
			h.PCMMeasured, h.PCMStill = measured, pcmStill
		}
		h.RadioKnown = rad.read
		h.RadioHere = radioRoom == room.ID
		if d, ok := roomOutput(rad.outputs, room); ok {
			h.RadioOutput, h.RadioSelected = d.ID, d.Selected
			if d.hasVolume {
				h.RadioVolume = d.volume
			}
		}
		if h.RadioHere {
			h.RadioOthers = selectedExcept(rad.outputs, h.RadioOutput)
			h.RadioState, h.RadioStill = rad.state, radioStill
		}
		out[room.ID] = h
	}

	// The HomePod's own volume (its buttons, the Home app) is a command too;
	// a voice duck is only a temporary ceiling.
	if hold != "duck" {
		for _, d := range spotChanged {
			if id := roomForOutput(rooms, d); id != "" && desiredSource(id) != sourceRadio {
				desiredVolume(id, d.volume, "homepod")
			}
		}
		for _, d := range radChanged {
			if id := roomForOutput(rooms, d); id != "" && desiredSource(id) == sourceRadio {
				desiredVolume(id, d.volume, "homepod")
			}
		}
	}
	return out
}

func roomForOutput(rooms []*Room, d device) string {
	for _, r := range rooms {
		if r.HomepodID != "" && r.HomepodID == d.ID {
			return r.ID
		}
	}
	for _, r := range rooms {
		if r.HomepodName != "" && strings.EqualFold(r.HomepodName, d.Name) {
			return r.ID
		}
	}
	return ""
}

// startReconciler runs the shadow reconciler until stop closes (nil when off).
func startReconciler(mode string, stop <-chan struct{}) *reconciler {
	if mode != reconcileModeShadow {
		log.Printf("reconcile: off")
		if ids := readSingleOwner(); len(ids) > 0 {
			log.Printf("reconcile: single_owner %s ignored (reconcile_mode off)", strings.Join(ids, ","))
		}
		return nil
	}
	primary := primaryRoom()
	if primary == nil {
		return nil
	}
	obs := &reconcileObserver{spotify: registerOwnToneCache(primary.OTWSPort, playerSpotify, primary.OwnTone)}
	if radioOwner != nil && radioOwner.cfg.Enabled {
		obs.radio = registerOwnToneCache(radioOwner.cfg.WSPort, playerRadio, radioOwner.base)
	}
	rc := newReconciler(mode, newDesiredStore(desiredPath(), time.Now, log.Printf), obs.observe)
	rc.owners = newReconcileOwners(readSingleOwner(), productionReconcileActions(), time.Now, log.Printf)
	reconcileRunning.Store(rc)
	if rc.owners != nil {
		log.Printf("reconcile: act for %s (the only writer there: watchdog and bridge stand down, volume is local); shadow elsewhere", strings.Join(rc.owners.ids, ","))
	} else {
		log.Printf("reconcile: shadow (plans and logs, sends nothing)")
	}
	go rc.consumeEngineEvents(stop)
	go rc.run(stop)
	return rc
}
