package main

import (
	"path/filepath"
	"sync"
	"time"
)

// Radio plays on its own OwnTone, so a conversation needs a second lease there.
// It is the same native lease as Spotify's: OwnTone caps the output and gives the
// radio its own level back on release, and by itself when the lease runs out
// (crash, lost network, restart). The radio's level is never written here.
type radioDuck struct {
	att     attention // the lease on the radio's OwnTone; it follows the room's conversation
	seen    uint64    // the conversation revision the lease last followed (loop only)
	retryAt time.Time // next explicit release when a restore was not accepted (loop only)

	mu   sync.Mutex
	room string // the room whose conversation holds, or last held, the lease
}

var radioDucks = &radioDuck{}

const (
	radioDuckTick  = 200 * time.Millisecond // the bridge's cadence
	radioDuckRetry = 3 * time.Second
)

// run follows the conversations until stop closes. It is the lease's only
// native owner and never touches Spotify.
func (d *radioDuck) run(stop <-chan struct{}) {
	d.att.loadCustody(filepath.Join(dataDir, "radio", "attention-custody.json"), "radio")
	for {
		pause := radioDuckTick
		if !d.step(radioOwner, time.Now()) {
			pause = time.Second // an unfinished restore from before a restart
		}
		select {
		case <-stop:
			return
		case <-time.After(pause):
		}
	}
}

// roomConversation is what a conversation asks of its room right now.
type roomConversation struct {
	held     bool
	level    int
	owner    string
	left     time.Duration
	revision uint64
}

// conversation also counts the room's Spotify leases: retiring one writes the
// HomePod's volume, so the radio's cap must be sent again after it.
func (a *attention) conversation(now time.Time) roomConversation {
	if a == nil {
		return roomConversation{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireLocked(now)
	left := a.deadline.Sub(now)
	return roomConversation{held: a.active && a.sessionNonce != "" && left >= time.Millisecond, level: a.level,
		owner: a.owner, left: left, revision: a.nativeRevision<<8 | uint64(len(a.nativeGrants)&0xff)}
}

// step is one tick; false means older custody must be retired first.
func (d *radioDuck) step(p *radioPlayer, now time.Time) bool {
	if !d.att.reconcileCustody() {
		return false
	}
	room, output := p.speaker()
	talk := mgr.knownAttention(room).conversation(now)
	d.att.expire(now)
	state := d.att.snapshot(now)
	d.att.mu.Lock()
	nonce := d.att.sessionNonce
	d.att.mu.Unlock()
	switch {
	case talk.held:
		if !state.Active {
			nonce = attentionUUID()
		}
		if (!state.Active || talk.revision != d.seen) &&
			d.att.engageOwned(nonce, state.Challenge, !state.Active, talk.level, talk.owner, talk.left, now) {
			d.seen = talk.revision
			d.mu.Lock()
			d.room = room
			d.mu.Unlock()
		}
	case state.Active || state.owesNative() && now.After(d.retryAt):
		d.att.releaseOwned(nonce, state.Challenge)
		d.retryAt = now.Add(radioDuckRetry)
	}
	if !talk.held {
		output = ""
	}
	if d.att.snapshot(now).owesNative() {
		d.att.nativeReconcile(p.base, output, false)
	}
	return true
}

// view reports whether the radio in roomID is held down, and whether it still
// waits for its own level back.
func (d *radioDuck) view(roomID string, now time.Time) (ducked, owes bool) {
	d.mu.Lock()
	mine := d.room == roomID
	d.mu.Unlock()
	if !mine {
		return false, false
	}
	if room, _ := radioOwner.speaker(); room != roomID {
		return false, false // nothing plays there; an open lease finishes in the background
	}
	return d.att.capped(), d.att.snapshot(now).owesNative()
}

// speaker is the room whose HomePod the radio player holds (also while a
// station starts), and that output.
func (p *radioPlayer) speaker() (roomID, output string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, out := range p.outputs {
		return id, out
	}
	return "", ""
}

// knownAttention is attentionFor without reading the room list: a room no
// conversation ever asked for has none.
func (m *roomManager) knownAttention(id string) *attention {
	if m == nil || id == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt := m.runtimes[id]; rt != nil {
		return &rt.att
	}
	return m.aliasDucks[id]
}

// attentionState is a room's duck as the API reports it. "active" is the held
// request. "ducked" is only true once the source that plays in the room is
// acknowledged at the lower level, and "released" only once it has its level back.
func attentionState(roomID string, a *attention, now time.Time) attSnapshot {
	s := a.snapshot(now)
	radioDucked, radioOwes := radioDucks.view(roomID, now)
	switch {
	case s.Active && radioDucked:
		s.Ducked, s.Source = true, playerRadio
	case s.Active && a.capped():
		s.Ducked, s.Source = true, playerSpotify
	}
	if radioOwes && s.Outcome == "released" {
		s.Outcome = "pending"
	}
	return s
}
