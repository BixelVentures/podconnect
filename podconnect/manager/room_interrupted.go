package main

// A dead paused START still has to retire its writer. Only carry a short-lived
// description across that one replacement. Nothing here loads or plays music.
import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type interruptionHint struct {
	ID            string    `json:"id"`
	Track         roomTrack `json:"track"`
	AccountSHA256 string    `json:"account_sha256"`
	Incarnation   string    `json:"incarnation"`
	Registry      string    `json:"registry"`
}

type interruptedPause struct {
	hint                   interruptionHint
	room, output, previous string
	expires                time.Time
	cancelled              <-chan struct{}
}

// One Spotify engine is shared by all rooms. A newer command on any of them
// invalidates even a pending replacement, including a switch away and back.
var interruptCommands changeSignal

func cancelInterruption() {
	if interruptCommands.signal() {
		roomsChanged.signal()
	}
}

func soleInterruptedOutput(devs []device, room *Room) *device {
	target := boundRoomOutput(devs, room)
	if target == nil || !target.Selected || target.NeedsAuth {
		return nil
	}
	for i := range devs {
		if devs[i].Selected && &devs[i] != target {
			return nil
		}
	}
	return target
}

// Read track, time, binding and login from one Native response. Never project
// an old status from the event cache as the paused track.
func (rt *roomRuntime) captureInterruption(obs watchdogObservation, cancel <-chan struct{}) (*interruptedPause, bool) {
	before, intent := rt.live.transportSnapshot()
	if before.Active && !before.Paused && !before.Stopped {
		return nil, false
	}
	if !obs.Active || obs.Playing || !obs.Selected || obs.Emission != routeLost {
		return nil, true
	}
	if !before.Active || !before.Paused || before.Stopped || !before.AliasBinding.valid() {
		return nil, true
	}
	rooms := loadRooms()
	room := roomByIDIn(rooms, before.AliasBinding.RoomID)
	if room == nil || room.HomepodID != obs.OutputID || radioOwner.playingOn(room.ID) {
		return nil, true
	}
	entries, ok := aliasEntriesForRooms(rooms, connectAliasesForRooms(rooms))
	if !ok || aliasRegistryHash(entries) != before.AliasBinding.Registry {
		return nil, true
	}
	devs, ok := fetchOutputsFrom(rt.room.OwnTone)
	d := soleInterruptedOutput(devs, room)
	if d != nil && d.emission != routeLost {
		return nil, false
	}
	if !ok || d == nil {
		return nil, true
	}
	st, raw, ok := librespotSnapshot(context.Background(), rt.room.Librespot)
	// These two reads give a controller time to resume or change the
	// selection. A stale observation must not retire a newer session.
	if !rt.live.startIntentCurrent(intent) || (ok && st.Active && (!st.Paused && !st.Stopped ||
		!sameAliasBinding(st.AliasBinding, before.AliasBinding))) {
		return nil, false
	}
	t := currentTrack(raw)
	var pos struct {
		Position *int64 `json:"position"`
	}
	if !ok || !st.Paused || st.Stopped || !sameAliasBinding(st.AliasBinding, before.AliasBinding) ||
		t == nil || !resumeTrackURI.MatchString(t.URI) || !strings.HasPrefix(t.URI, "spotify:track:") ||
		json.Unmarshal(raw, &pos) != nil || pos.Position == nil || t.PositionMS < 0 || t.PositionMS >= int64(t.DurationMS) {
		return nil, true
	}
	account := st.accountSHA
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil || account == "" {
		return nil, true
	}
	return &interruptedPause{
		room: room.ID, output: room.HomepodID, previous: st.AliasBinding.Incarnation,
		expires: time.Now().Add(30 * time.Minute), cancelled: cancel,
		hint: interruptionHint{ID: hex.EncodeToString(nonce[:]), Registry: st.AliasBinding.Registry, AccountSHA256: account,
			Track: *t},
	}, true
}

func (p *interruptedPause) current(now time.Time) bool {
	return p != nil && now.Before(p.expires) && !sourceStopped(p.cancelled)
}

func (rt *roomRuntime) rememberInterruption(p *interruptedPause) {
	if !p.current(time.Now()) {
		return
	}
	rt.mu.Lock()
	rt.interrupted = p
	rt.mu.Unlock()
	roomsChanged.signal()
	time.AfterFunc(time.Until(p.expires), func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		if rt.interrupted == p {
			rt.interrupted = nil
			roomsChanged.signal()
		}
	})
}

// Sample the pointer before network reads so an older poll cannot qualify
// or cancel a successor. Never project an interrupted track as a live one.
func (rt *roomRuntime) pendingInterruption() *interruptedPause {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.interrupted
}

func (rt *roomRuntime) interruptedRoom(p *interruptedPause, rows []roomInfo, rooms []*Room, gl glStatus, devs []device) {
	if p == nil {
		return
	}
	entries, ok := aliasEntriesForRooms(rooms, connectAliasesForRooms(rooms))
	registry := aliasRegistryHash(entries)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.interrupted != p {
		return
	}
	if !p.current(time.Now()) || sourceStopped(rt.stop) {
		rt.interrupted = nil
		return
	}
	b := gl.AliasBinding
	// During the actual replacement /status can be unavailable. The old
	// actor and an unverified login can never produce a hint.
	if !b.valid() || b.Incarnation == p.previous {
		if p.hint.Incarnation != "" {
			rt.interrupted = nil
		}
		return
	}
	if !ok || registry != p.hint.Registry || b.Registry != p.hint.Registry ||
		b.RoomID != p.room || !gl.Stopped || gl.trackURI != "" || gl.accountSHA != p.hint.AccountSHA256 ||
		(p.hint.Incarnation != "" && p.hint.Incarnation != b.Incarnation) {
		rt.interrupted = nil
		return
	}
	d := soleInterruptedOutput(devs, roomByIDIn(rooms, p.room))
	if d == nil || d.ID != p.output || d.emission == routeLost || !d.hasVolume {
		if p.hint.Incarnation != "" {
			rt.interrupted = nil
		}
		return
	}
	var target *roomInfo
	for i := range rows {
		if rows[i].State != "idle" || rows[i].Source != "" || rows[i].Playing {
			rt.interrupted = nil
			return
		}
		if rows[i].ID == p.room {
			target = &rows[i]
		}
	}
	if target == nil || target.Released || target.OutputMissing || rt.tonePlaying.Load() {
		rt.interrupted = nil
		return
	}
	p.hint.Incarnation = b.Incarnation
	hint := p.hint
	target.Interrupted = &hint
}

// This is only a one-shot invalidation. The authorized Control caller
// decides whether to issue a fresh user-directed Spotify start.
func claimInterruption(r *http.Request, q roomControlRequest) bool {
	if mgr == nil {
		return false
	}
	primary := primaryRoom()
	if primary == nil {
		return false
	}
	rt := mgr.runtime(primary.ID)
	if rt == nil {
		return false
	}
	for _, row := range roomRows(r, false) {
		if row.ID != q.RoomID || row.Interrupted == nil || row.Interrupted.ID != q.InterruptionID {
			continue
		}
		rt.mu.Lock()
		defer rt.mu.Unlock()
		p := rt.interrupted
		if !p.current(time.Now()) || p.hint.ID != q.InterruptionID || sourceStopped(rt.stop) || r.Context().Err() != nil {
			return false
		}
		rt.interrupted = nil
		roomsChanged.signal()
		return true
	}
	return false
}
