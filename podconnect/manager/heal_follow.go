package main

// Self-healing follows the room's CURRENT desired state.
//
// A heal step (fresh Spotify engine, engine pair) may only continue the
// playback that is still wanted when the step finishes, never a snapshot taken
// when the fault was detected. The heal never writes the desired state itself:
// teardown echoes of the engines it replaces, and the pause of an honest give
// up, are kept out of desired[room]. A user command arriving mid-heal always
// wins: it is never blocked, and the heal then resumes nothing.

import (
	"sync"
	"time"
)

var roomHeals struct {
	sync.Mutex
	userGen  map[string]uint64    // user commands per room (monotonic)
	healing  map[string]int       // heal steps in flight per room
	echoTill map[string]time.Time // the heal's own pause echo is ignored until
	stats    map[string]*healStats
}

// healStats is the room's self-healing counter, exposed in /api/state.
type healStats struct {
	Incidents  int    `json:"incidents"` // violations detected
	Steps      int    `json:"steps"`     // heal steps taken
	Resumed    int    `json:"resumed"`   // steps that resumed the wanted playback
	Withheld   int    `json:"withheld"`  // steps that resumed nothing because the user's wish changed
	GaveUp     int    `json:"gave_up"`   // circuit breaker opened (honest pause)
	Cleared    int    `json:"cleared"`   // incidents that ended with sound
	LastReason string `json:"last_reason,omitempty"`
	LastStep   string `json:"last_step,omitempty"`
	LastResult string `json:"last_result,omitempty"`
	LastAt     int64  `json:"last_at,omitempty"`
}

func healLocked(roomID string) *healStats {
	if roomHeals.stats == nil {
		roomHeals.stats = map[string]*healStats{}
	}
	s := roomHeals.stats[roomID]
	if s == nil {
		s = &healStats{}
		roomHeals.stats[roomID] = s
	}
	return s
}

// healCount updates the room's counter.
func healCount(roomID string, update func(*healStats)) {
	roomHeals.Lock()
	defer roomHeals.Unlock()
	s := healLocked(roomID)
	update(s)
	s.LastAt = time.Now().Unix()
}

// roomHealStats returns a copy of the room's counter (nil before any incident).
func roomHealStats(roomID string) *healStats {
	roomHeals.Lock()
	defer roomHeals.Unlock()
	if s := roomHeals.stats[roomID]; s != nil {
		c := *s
		return &c
	}
	return nil
}

// noteUserCommand records an explicit user command for a room.
func noteUserCommand(roomID string) {
	cancelInterruption()
	if roomID == "" {
		return
	}
	roomHeals.Lock()
	defer roomHeals.Unlock()
	if roomHeals.userGen == nil {
		roomHeals.userGen = map[string]uint64{}
	}
	roomHeals.userGen[roomID]++
}

func userCommandGen(roomID string) uint64 {
	roomHeals.Lock()
	defer roomHeals.Unlock()
	return roomHeals.userGen[roomID]
}

// healBegin marks a heal step in flight; the returned func ends it.
func healBegin(roomID string) func() {
	roomHeals.Lock()
	if roomHeals.healing == nil {
		roomHeals.healing = map[string]int{}
	}
	roomHeals.healing[roomID]++
	roomHeals.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			roomHeals.Lock()
			if roomHeals.healing[roomID]--; roomHeals.healing[roomID] <= 0 {
				delete(roomHeals.healing, roomID)
			}
			roomHeals.Unlock()
		})
	}
}

// healEchoUntil ignores the heal's own pause echo from the engine until t.
func healEchoUntil(roomID string, t time.Time) {
	roomHeals.Lock()
	defer roomHeals.Unlock()
	if roomHeals.echoTill == nil {
		roomHeals.echoTill = map[string]time.Time{}
	}
	roomHeals.echoTill[roomID] = t
}

// healEngineEcho reports an engine event the heal itself caused: the teardown
// of a replaced engine ("stopped", "not_playing", "inactive") while a step is
// in flight, or the honest give-up pause. Such an event is not the user's wish.
// A "paused" or "playing" while a step is in flight is the user's (the app).
func healEngineEcho(roomID, typ string, now time.Time) bool {
	roomHeals.Lock()
	defer roomHeals.Unlock()
	if until, ok := roomHeals.echoTill[roomID]; ok && now.Before(until) && typ != "playing" {
		return true
	}
	if roomHeals.healing[roomID] > 0 {
		switch typ {
		case "stopped", "not_playing", "inactive":
			return true
		}
	}
	return false
}

// healStillWanted answers, at the moment a heal step finishes, whether the
// room's current desired state still wants exactly snap: the user gave no
// command since gen, desired[room] (when the reconciler runs) is Spotify
// playing, radio does not hold the speaker, and the engine is not already
// playing something else or logged in as somebody else. The reason names why not.
func healStillWanted(snap playbackSnapshot, gen uint64, engine func() (engineStatus, bool)) (bool, string) {
	if userCommandGen(snap.RoomID) != gen {
		return false, "user_command"
	}
	if rc := reconcileRunning.Load(); rc != nil {
		d := rc.desired.get(snap.RoomID)
		switch {
		case d.Source == sourceNone || d.Source == "":
			return false, "desired_none"
		case d.Source != sourceSpotify:
			return false, "desired_" + d.Source
		case !d.Playing:
			return false, "desired_paused"
		}
	}
	if radioOwner != nil && radioOwner.playingOn(snap.RoomID) {
		return false, "radio_took_speaker"
	}
	if engine != nil {
		st, ok := engine()
		if now := canonicalUsernameDigest(st.Username); ok && snap.Account != "" && now != "" && now != snap.Account {
			return false, "account_changed"
		}
		if ok && st.Track != nil && !st.Stopped && st.Track.URI != "" && st.Track.URI != snap.TrackURI {
			return false, "new_content"
		}
	}
	return true, ""
}
