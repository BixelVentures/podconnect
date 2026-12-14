package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// A quiet room's slider cannot supersede a drag in the playing room.
var roomVolumeSequences sync.Map // configured room ID -> *atomic.Uint64

func volumeSequence(id string) *atomic.Uint64 {
	v, _ := roomVolumeSequences.LoadOrStore(id, new(atomic.Uint64))
	return v.(*atomic.Uint64)
}

// A HomePod can return louder while play or the watchdog selects it. Allow
// overlapping start guards, but no manual volume dispatch during a guard.
// A selection that spans a catalog read invalidates that read as well.
var levelHold struct {
	sync.RWMutex
	revision atomic.Uint64
}

func beginLevelHold() func() {
	levelHold.RLock()
	levelHold.revision.Add(1)
	return func() { levelHold.revision.Add(1); levelHold.RUnlock() }
}

type roomVolumeWish struct {
	latest                           *atomic.Uint64
	seq, generation, connectRevision uint64
	live                             *glLive
	intent                           glTransportIntent
}

func newRoomVolumeWish(primary *Room, id string) roomVolumeWish {
	w := roomVolumeWish{latest: volumeSequence(id), generation: roomControlOrder.gen.Load(), live: primaryLive(primary)}
	w.seq = w.latest.Add(1)
	if w.live != nil {
		_, w.intent = w.live.transportSnapshot()
		w.connectRevision = w.live.remoteVolumeRevision()
	}
	return w
}
func (l *glLive) remoteVolumeRevision() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.remoteVolumeSeq
}
func (w roomVolumeWish) superseded() bool { return w.latest.Load() != w.seq }
func (w roomVolumeWish) current(primary, room *Room, request *nativeManualObservation) bool {
	if w.generation != roomControlOrder.gen.Load() || radioOwner.playingOn(room.ID) || fileExists(releasedPath(primary)) {
		return false
	}
	if request == nil {
		return true
	}
	return primaryLive(primary) == w.live && w.live.startIntentCurrent(w.intent) && w.live.remoteVolumeRevision() == w.connectRevision
}

// Wait BEFORE the only volume POST. A volume_action emitted before selection
// has no native challenge and must never be replayed against a later session.
// Do not hold the transport lock while waiting, or interrupt a resume heal.
func (w roomVolumeWish) send(ctx context.Context, primary, room *Room, initial glStatus, pct int) error {
	var request *nativeManualObservation
	if initial.AliasBinding != nil {
		if w.live == nil || room.HomepodID == "" {
			return roomOutputRefused("volume_owner")
		}
		request = w.live.nativeCatalogRequest()
		if request == nil || request.Binding != *initial.AliasBinding || request.Alias != initial.SelAlias || request.HomepodID != room.HomepodID || request.Binding.RoomID != room.ID {
			return roomOutputRefused("volume_binding")
		}
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if w.superseded() {
			return nil
		}
		if ctx.Err() != nil || !w.current(primary, room, request) {
			return roomOutputRefused("volume_retired")
		}
		if volumeDispatchDue() {
			done, err := w.trySend(ctx, primary, room, initial, pct, request)
			if done || err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return roomOutputRefused("volume_timeout")
		case <-ticker.C:
		}
	}
}

func volumeDispatchDue() bool {
	if !roomControlOrder.mu.TryLock() {
		return false
	}
	defer roomControlOrder.mu.Unlock()
	if time.Since(roomVolumeSent) < roomVolumeGap || !levelHold.TryLock() {
		return false
	}
	levelHold.Unlock()
	return true
}

// Only the exact selected output can supply the pre-action challenge to
// the existing manual owner. Wait on missing evidence, fail on a new owner.
func (w roomVolumeWish) trySend(ctx context.Context, primary, room *Room, initial glStatus, pct int, request *nativeManualObservation) (bool, error) {
	revision := levelHold.revision.Load()
	devices, ok := fetchOutputsContext(ctx, primary.OwnTone)
	if !ok {
		return false, nil
	}
	var selected *device
	for i := range devices {
		d := &devices[i]
		if !d.Selected {
			continue
		}
		if selected != nil || d.ID != room.HomepodID || d.NeedsAuth {
			return false, roomOutputRefused("volume_output_changed")
		}
		selected = d
	}
	if selected == nil || request != nil && selected.AttentionIdentity == nil || !initial.Paused && selected.emission != "" && selected.emission != "open" {
		return false, nil
	}
	gl, known := librespotStatusContext(ctx, primary.Librespot)
	if !known || !gl.Active || gl.Stopped || gl.Paused != initial.Paused || gl.accountSHA != initial.accountSHA || gl.SelAlias != initial.SelAlias || !sameAliasBinding(gl.AliasBinding, initial.AliasBinding) {
		return false, roomOutputRefused("volume_session_changed")
	}
	if !roomControlOrder.mu.TryLock() {
		return false, nil
	}
	defer roomControlOrder.mu.Unlock()
	if w.superseded() {
		return true, nil
	}
	if time.Since(roomVolumeSent) < roomVolumeGap || !levelHold.TryLock() {
		return false, nil
	}
	defer levelHold.Unlock()
	if revision != levelHold.revision.Load() {
		return false, nil
	}
	if ctx.Err() != nil || !w.current(primary, room, request) {
		return false, roomOutputRefused("volume_retired")
	}
	if request != nil {
		if !admitRoomAliasRoute(room, &request.Binding, w.live, request.Alias, request.AliasRevision) {
			return false, roomOutputRefused("volume_route")
		}
		w.live.observeNativeDevices(devices, request)
	}
	if w.superseded() {
		return true, nil
	}
	defer func() { roomVolumeSent = time.Now() }()
	return true, postVolume(ctx, primary.Librespot, pct, gl.volumeSteps, false)
}
