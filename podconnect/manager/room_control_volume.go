package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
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

// roomVolumeSent is when the engine last got a level, guarded by roomVolumeMu.
var (
	roomVolumeMu   sync.Mutex
	roomVolumeSent time.Time
)

// roomVolumeGap is the least time between two volume levels sent to the engine.
const roomVolumeGap = 300 * time.Millisecond

// roomVolumeWait is how long a volume waits for the room's speaker; Control allows 10 s (a variable for tests).
var roomVolumeWait = 8 * time.Second

// roomVolumeWish is one wanted level for a room. It belongs to the room, not to the song or the session: whatever
// happens to the music meanwhile (another song, a jump, a resume, a move, another profile), it goes to what sounds in
// the room when it can be sent. Only a newer level retires it, from the panel or from the phone.
type roomVolumeWish struct {
	latest               *atomic.Uint64
	seq, connectRevision uint64
	live                 *glLive
	primary, room        *Room
	pct                  int
	pressed              time.Time
	// What the HomePod was when the engine got the level, the engine's action before it, and how often it was sent again.
	sentOn *nativeAttentionIdentity
	before uint64
	again  int
}

func newRoomVolumeWish(primary, room *Room, pct int) *roomVolumeWish {
	w := &roomVolumeWish{latest: volumeSequence(room.ID), live: primaryLive(primary), primary: primary, room: room, pct: pct, pressed: time.Now()}
	w.seq = w.latest.Add(1)
	if w.live != nil {
		w.connectRevision = w.live.remoteVolumeRevision()
	}
	return w
}

// manualVolumeOrdinal is the engine's latest explicit volume action.
func (l *glLive) manualVolumeOrdinal() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.manualOrdinal
}

func (l *glLive) remoteVolumeRevision() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.remoteVolumeSeq
}

// superseded: a newer level for the room was chosen. phoneTurned: the volume was turned on the phone since the press.
func (w *roomVolumeWish) superseded() bool { return w.latest.Load() != w.seq }
func (w *roomVolumeWish) phoneTurned() bool {
	return w.live != nil && w.live.remoteVolumeRevision() != w.connectRevision
}

// roomControlVolume answers 200 when the level was sent, or when a newer one took its place.
func roomControlVolume(w http.ResponseWriter, r *http.Request, primary, room *Room, pct int, fail func(int, string, string, string)) {
	desiredFromRoomControl(room.ID, "volume", &pct, radioOwner.playingOn(room.ID))
	ctx, cancel := context.WithTimeout(r.Context(), roomVolumeWait)
	defer cancel()
	source, err := newRoomVolumeWish(primary, room, pct).deliver(ctx)
	switch {
	case err == nil:
		writeJSON(w, roomControlReply{OK: true, Source: source})
	case errors.Is(err, errRoomOutput):
		fail(http.StatusConflict, source, "room_output_unavailable", roomOutputStage(err))
	default:
		fail(http.StatusBadGateway, source, "speaker_unavailable", roomControlCause(err))
	}
}

// deliver asks again what sounds in the room until the level can be sent. No transport lock is held or waited for.
func (w *roomVolumeWish) deliver(ctx context.Context) (string, error) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if w.superseded() {
			return "", nil
		}
		source, waits, err := w.try(ctx)
		if err != nil || waits == "" {
			return source, err
		}
		select {
		case <-ctx.Done():
			return source, roomOutputRefused(waits)
		case <-ticker.C:
		}
	}
}

// try sends the level where the room's sound is now. waits names what is not ready yet ("" when done).
func (w *roomVolumeWish) try(ctx context.Context) (source, waits string, err error) {
	room := w.room
	if radioOwner.startingOn(room.ID) {
		return "radio", "volume_radio_starts", nil
	}
	if radioOwner.playingOn(room.ID) {
		pct := w.pct
		_, err := radioOwner.execute(ctx, radioCommand{ActionID: roomControlActionID(), Action: "volume", VolumePercent: &pct})
		if errors.Is(err, errRadioInvalid) { // it stopped, or changes station, meanwhile
			return "radio", "volume_radio_starts", nil
		}
		return "radio", "", err
	}
	// A HomePod can come back loud when it is selected: no level is sent while a start holds it, nor on what was read
	// before or during that.
	hold := levelHold.revision.Load()
	var request *nativeManualObservation
	if w.live != nil {
		request = w.live.nativeCatalogRequest()
	}
	gl, known := librespotStatusContext(ctx, w.primary.Librespot)
	if !known {
		return "", "volume_engine_unknown", nil // it loads a song: never guess whose level this is
	}
	devices, known := fetchOutputsContext(ctx, w.primary.OwnTone)
	if !known {
		return "", "volume_outputs_unknown", nil
	}
	playsHere, waits := w.playsHere(gl, devices, request)
	if waits != "" {
		return "spotify", waits, nil
	}
	if !roomVolumeMu.TryLock() {
		return "", "volume_other_level", nil
	}
	defer roomVolumeMu.Unlock()
	if !levelHold.TryLock() {
		return "", "volume_start_guard", nil
	}
	defer levelHold.Unlock()
	if hold != levelHold.revision.Load() {
		return "", "volume_start_guard", nil
	}
	if w.superseded() {
		return "", "", nil
	}
	if !playsHere {
		// A quiet room always accepts its volume: it goes on the room's HomePod output, which is also the room's start
		// level. Remembered first, so nothing puts the old level back in between.
		setRoomSessionLevel(room.ID, w.pct)
		waits, err := retryVolume(setQuietRoomVolume(ctx, w.primary, room, w.pct))
		return "idle", waits, err
	}
	if w.phoneTurned() {
		return "spotify", "", nil // the latest hand decides
	}
	if time.Since(roomVolumeSent) < roomVolumeGap {
		return "spotify", "volume_gap", nil
	}
	if gl.AliasBinding != nil {
		if !admitRoomAliasRoute(room, &request.Binding, w.live, request.Alias, request.AliasRevision) {
			return "spotify", "volume_route", nil
		}
		w.live.observeNativeDevices(devices, request)
		w.sentOn, w.before = boundRoomOutput(devices, room).AttentionIdentity, w.live.manualVolumeOrdinal()
	}
	defer func() { roomVolumeSent = time.Now() }()
	waits, err = retryVolume(postVolume(ctx, w.primary.Librespot, w.pct, gl.volumeSteps, false))
	if err != nil || waits != "" {
		return "spotify", waits, err
	}
	if gl.Paused {
		setRoomSessionLevel(room.ID, w.pct)
	} else {
		markRoomAudible(room.ID, w.pct) // the next song starts at this level, not at the one seen seconds ago
	}
	if w.sentOn != nil {
		owner := attentionFor(w.primary.ID)
		volumeFollowers.Add(1)
		go func() {
			defer volumeFollowers.Done()
			w.follow(owner)
		}()
	}
	return "spotify", "", nil
}

var volumeFollowers sync.WaitGroup // waited for by tests

// follow sends the level again when the HomePod refused it although the engine took it. The HomePod is told a moment
// after the engine, by what it was before the press; a conversation that begins, is renewed or ends in that moment
// changes that, and the level was lost without a word. Only then: when its own level changed too, a later hand did it.
func (w *roomVolumeWish) follow(owner *attention) {
	for end := time.Now().Add(3 * time.Second); owner != nil && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if w.superseded() || w.phoneTurned() {
			return
		}
		report := owner.snapshot(time.Now()).ManualResult
		if report == nil || report.Origin != "api" {
			continue
		}
		if ordinal, err := strconv.ParseUint(report.Ordinal, 10, 64); err != nil || ordinal <= w.before {
			continue
		}
		if report.Fault == "" || w.again == 3 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), roomVolumeWait)
		defer cancel()
		devices, _ := fetchOutputsContext(ctx, w.primary.OwnTone)
		own := boundRoomOutput(devices, w.room)
		if own == nil || own.AttentionIdentity == nil || own.AttentionIdentity.Process != w.sentOn.Process ||
			own.AttentionIdentity.Incarnation != w.sentOn.Incarnation || own.AttentionIdentity.BaseRevision != w.sentOn.BaseRevision {
			return
		}
		w.again++
		log.Printf("room-control: the HomePod did not take the volume (%s); sent again (%d)", report.Fault, w.again)
		_, _ = w.deliver(ctx)
		return
	}
}

// playsHere tells whether the engine's own volume is this room's now. The two halves of a move, or an output not open
// yet, are waited out: a level must reach neither the other room's music nor a HomePod in the middle of its start.
func (w *roomVolumeWish) playsHere(gl glStatus, devices []device, request *nativeManualObservation) (bool, string) {
	own := boundRoomOutput(devices, w.room)
	var selected *device
	for i := range devices {
		if devices[i].Selected {
			if selected != nil {
				return false, "volume_output_changed"
			}
			selected = &devices[i]
		}
	}
	// A write in the middle of a start makes OwnTone reject that start. One that failed can leave the output like that.
	if own != nil && (own.emission == "starting" || own.emission == "gated") && time.Since(w.pressed) < roomVolumeWait/2 {
		return false, "volume_output_starts"
	}
	if !gl.Active || gl.Stopped || fileExists(releasedPath(w.primary)) {
		return false, ""
	}
	here := activeRouteRoomID(loadRooms(), devices, gl) == w.room.ID
	if gl.AliasBinding != nil && (gl.AliasBinding.RoomID == w.room.ID) != here {
		return false, "volume_room_moves"
	}
	if !here || gl.Paused && selected == nil {
		return false, ""
	}
	if selected == nil || selected != own || own.NeedsAuth || !gl.Paused && own.emission != "" && own.emission != "open" {
		return false, "volume_output_starts"
	}
	if gl.AliasBinding != nil && (own.AttentionIdentity == nil || request == nil || request.Binding != *gl.AliasBinding ||
		request.Alias != gl.SelAlias || request.HomepodID != w.room.HomepodID) {
		return false, "volume_binding"
	}
	return true, ""
}

// playerRefusal is a player's own HTTP answer that it did not do it.
type playerRefusal struct {
	call string
	code int
}

func (e playerRefusal) Error() string { return fmt.Sprintf("%s returned HTTP %d", e.call, e.code) }

// retryVolume tells a refusal from what passes by itself: no answer in time (the engine answers late while it loads a
// song), or an engine between two sessions. The same level again changes nothing if the first one did arrive.
func retryVolume(err error) (string, error) {
	var refused playerRefusal
	var unanswered *url.Error
	if errors.As(err, &unanswered) ||
		errors.As(err, &refused) && (refused.code == http.StatusNoContent || refused.code == http.StatusConflict) {
		return "volume_unanswered", nil
	}
	return "", err
}
