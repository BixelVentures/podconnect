package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// roomControlRequest is the one control call for a room: POST /api/room-control.
// Last command wins: there is no prepare step, lease or token. Whatever source
// owns the room (Spotify or radio) gets the command.
type roomControlRequest struct {
	InterruptionID string `json:"interruption_id,omitempty"`
	RoomID         string `json:"room_id"`
	Action         string `json:"action"` // pause, resume, next, previous, seek, volume
	PositionMS     *int   `json:"position_ms,omitempty"`
	Volume         *int   `json:"volume,omitempty"`
}

type roomControlReply struct {
	OK     bool   `json:"ok"`
	Source string `json:"source,omitempty"`
	Error  string `json:"error,omitempty"`
}

func roomControlHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var q roomControlRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		roomControlFail(w, http.StatusBadRequest, "", "invalid_request")
		return
	}
	if reason := q.invalid(); reason != "" {
		roomControlFail(w, http.StatusBadRequest, "", reason)
		return
	}
	rooms := loadRooms()
	room := roomByIDIn(rooms, q.RoomID)
	primary := primaryRoom()
	if room == nil || primary == nil {
		roomControlFail(w, http.StatusNotFound, "", "unknown_room")
		return
	}
	if q.Action == "claim_interruption" {
		if !claimInterruption(r, q) {
			roomControlFail(w, http.StatusConflict, "", "interruption_unavailable")
			return
		}
		writeJSON(w, roomControlReply{OK: true})
		return
	}
	cancelInterruption()
	desiredFromRoomControl(room.ID, q.Action, q.Volume, radioOwner.playingOn(room.ID))
	if radioOwner.playingOn(room.ID) {
		roomControlRadio(w, r, q)
		return
	}
	ctx := r.Context()
	var wish roomVolumeWish
	if q.Action == "volume" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		wish = newRoomVolumeWish(primary, room.ID)
	}
	gl, statusKnown := librespotStatusContext(ctx, primary.Librespot)
	devs, known := fetchOutputsContext(ctx, primary.OwnTone)
	if q.Action == "volume" {
		if wish.superseded() {
			writeJSON(w, roomControlReply{OK: true})
			return
		}
		if !statusKnown || !known || ctx.Err() != nil || wish.generation != roomControlOrder.gen.Load() || radioOwner.playingOn(room.ID) {
			roomControlFail(w, http.StatusConflict, "", "room_output_unavailable")
			return
		}
		// An old selection during transfer cannot turn a bound command into
		// a quiet-room write, or grant control of the new room's engine.
		if gl.Active && !gl.Stopped && gl.AliasBinding != nil &&
			(gl.AliasBinding.RoomID == room.ID) != (activeRouteRoomID(rooms, devs, gl) == room.ID) {
			roomControlFail(w, http.StatusConflict, "spotify", "room_output_unavailable")
			return
		}
	}
	// A resume of the paused session plays in the addressed room: playInRoom
	// moves it there first, never resumes it in place on another room's HomePod.
	pausedResume := q.Action == "resume" && gl.Active && gl.Paused && !gl.Stopped
	if !pausedResume && (!gl.Active || gl.Stopped || activeRouteRoomID(rooms, devs, gl) != room.ID) {
		if q.Action == "volume" {
			// A quiet room always accepts its volume: it goes on the room's
			// HomePod output, which is also the room's start level (max 35 %).
			if err := setQuietRoomVolume(ctx, primary, room, *q.Volume); err != nil {
				log.Printf("room-control[%s]: quiet volume failed: %v", room.ID, err)
				roomControlFail(w, http.StatusBadGateway, "", "speaker_unavailable")
				return
			}
			setRoomSessionLevel(room.ID, *q.Volume)
			writeJSON(w, roomControlReply{OK: true, Source: "idle"})
			return
		}
		roomControlFail(w, http.StatusConflict, "", "room_not_playing")
		return
	}
	var err error
	if q.Action == "volume" {
		err = wish.send(ctx, primary, room, gl, *q.Volume)
	} else {
		err = roomControlSpotify(primary, room, q)
	}
	if err != nil {
		log.Printf("room-control[%s]: %s failed: %v", room.ID, q.Action, err)
		if errors.Is(err, errRoomOutput) {
			roomControlFail(w, http.StatusConflict, "spotify", "room_output_unavailable")
			return
		}
		roomControlFail(w, http.StatusBadGateway, "spotify", "speaker_unavailable")
		return
	}
	writeJSON(w, roomControlReply{OK: true, Source: "spotify"})
}

func (q roomControlRequest) invalid() string {
	if q.Action != "claim_interruption" && q.InterruptionID != "" {
		return "invalid_arguments"
	}
	switch q.Action {
	case "claim_interruption":
		if len(q.InterruptionID) != 32 || q.Volume != nil || q.PositionMS != nil {
			return "invalid_arguments"
		}
	case "pause", "resume", "next", "previous":
		if q.PositionMS != nil || q.Volume != nil {
			return "invalid_arguments"
		}
	case "seek":
		if q.PositionMS == nil || *q.PositionMS < 0 || q.Volume != nil {
			return "invalid_arguments"
		}
	case "volume":
		if q.Volume == nil || *q.Volume < 0 || *q.Volume > 100 || q.PositionMS != nil {
			return "invalid_arguments"
		}
	default:
		return "unsupported_action"
	}
	if q.RoomID == "" {
		return "unknown_room"
	}
	return ""
}

// roomControlSpotify sends the command to the one Spotify engine. Pause and
// resume are confirmed against what the players report afterwards: the room is
// paused when the engine paused and OwnTone does not play; it plays again when
// the engine resumed (a paused OwnTone is resumed with it).
//
// Room controls are serialised (one at a time, in order), and each takes a new
// place in roomControlOrder: a resume's heal still running (a reload after a
// long pause) stops at its next step when a newer command comes, so a pause
// pressed meanwhile is never overtaken by the heal (function review 30 Nov §3.3).
func roomControlSpotify(primary, room *Room, q roomControlRequest) error {
	my := roomControlOrder.gen.Add(1)
	if q.Action == "resume" {
		return roomControlResume(primary, room, healTicket(my))
	}
	roomControlOrder.mu.Lock()
	defer roomControlOrder.mu.Unlock()
	base := primary.Librespot
	switch q.Action {
	case "pause":
		return roomControlPause(primary)
	case "next":
		return librespotTransport(base, q.Action)
	case "previous":
		return librespotTransport(base, "prev")
	case "seek":
		return librespotPostJSON(base, "/player/seek", map[string]int{"position": *q.PositionMS})
	}
	return fmt.Errorf("unsupported action %q", q.Action)
}

// roomVolumeSent is guarded by roomControlOrder.mu.
var roomVolumeSent time.Time

// roomVolumeGap is the least time between two volume levels sent to the engine.
const roomVolumeGap = 300 * time.Millisecond

// roomControlOrder serialises the Spotify room controls; gen is the latest command's place.
var roomControlOrder struct {
	mu  sync.Mutex
	gen atomic.Uint64
}

// roomControlPausePoll bounds how long a pause waits for the engine to report
// it: the engine confirms a pause a moment after the command (Green 13 Nov).
const roomControlPausePoll = 1500 * time.Millisecond

// roomControlPause pauses the engine, which stops the room's sound, and also
// asks OwnTone to pause the HomePod while OwnTone still plays it (an ordinary
// route keeps playing the AirPlay buffer otherwise). A HomePod that does not
// play is never sent one. While a Native START or custody owns the output,
// OwnTone keeps reporting "play" after the engine's own pause; the patched
// OwnTone answers that plain pause with 204 and no log, because the room is
// already paused by its owner (Green check 29 Nov: 500 + »Error pausing
// playback« in 0.26.106, 409 + »JSON api request failed« in 0.26.107). The
// engine's reported pause decides the outcome.
func roomControlPause(primary *Room) error {
	engineErr := librespotTransport(primary.Librespot, "pause")
	if owntonePlayerState(primary.OwnTone) == "play" {
		if err := owntoneTransport(primary.OwnTone, "pause"); err != nil {
			log.Printf("room-control: HomePod pause not acknowledged (engine decides): %v", err)
		}
	}
	deadline := time.Now().Add(roomControlPausePoll)
	for {
		if gl := librespotStatus(primary.Librespot); gl.Active && (gl.Paused || gl.Stopped) {
			// R2: never leave OwnTone suspended on the pipe; a stopped OwnTone
			// starts cleanly again on resume (Green 29 Nov 18:27).
			spotifyPause.observe(gl.Paused, time.Now())
			stopOwnToneAfterPause(primary.OwnTone)
			return nil
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if engineErr == nil {
		engineErr = fmt.Errorf("engine still playing after pause")
	}
	return engineErr
}

// roomControlResume makes room the engine's room with its HomePod as the only
// output (playInRoom), then resumes the engine and returns once PCM flows and
// OwnTone plays it (after a long pause, or when no PCM follows, the track is
// loaded again at its position), or with an error after the room was paused
// honestly. If the room's output cannot be prepared, nothing plays
// (errRoomOutput). A heal that outlasts the reply budget finishes in the background.
func roomControlResume(primary, room *Room, t healTicket) error {
	done := make(chan error, 1)
	prepared := make(chan struct{}) // the room's output is confirmed: the reply budget starts
	go func() {
		roomControlOrder.mu.Lock()
		defer roomControlOrder.mu.Unlock()
		if t.superseded() {
			done <- errHealSuperseded // A newer command came while this one waited: it decides.
			return
		}
		done <- playInRoom(primary, room, func() error {
			close(prepared)
			return resumeWithSound(primary, t)
		})
	}()
	select {
	case err := <-done:
		return resumeOutcome(err)
	case <-prepared:
	}
	select {
	case err := <-done:
		return resumeOutcome(err)
	case <-time.After(resumeReplyWait):
		log.Printf("room-control: resume still healing; finishing in the background")
		return nil
	}
}

func resumeOutcome(err error) error {
	if errors.Is(err, errHealSuperseded) {
		return nil
	}
	return err
}

// roomControlRadio maps the room command onto the radio: pause stops the
// station, volume sets it, resume keeps it playing. Tracks do not exist on radio.
func roomControlRadio(w http.ResponseWriter, r *http.Request, q roomControlRequest) {
	command := radioCommand{ActionID: roomControlActionID()}
	switch q.Action {
	case "pause":
		command.Action = "stop"
	case "volume":
		command.Action = "volume"
		command.VolumePercent = q.Volume
	case "resume":
		writeJSON(w, roomControlReply{OK: true, Source: "radio"})
		return
	default:
		roomControlFail(w, http.StatusConflict, "radio", "unsupported_for_radio")
		return
	}
	if _, err := radioOwner.execute(r.Context(), command); err != nil {
		log.Printf("room-control[%s]: radio %s failed: %v", q.RoomID, q.Action, err)
		roomControlFail(w, http.StatusBadGateway, "radio", "speaker_unavailable")
		return
	}
	writeJSON(w, roomControlReply{OK: true, Source: "radio"})
}

func roomControlFail(w http.ResponseWriter, status int, source, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(roomControlReply{Source: source, Error: reason})
}

func roomControlActionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "room-control-" + hex.EncodeToString(b)
}

func librespotPostJSON(base, path string, body any) error {
	return librespotPostJSONContext(context.Background(), base, path, body)
}

func librespotPostJSONContext(ctx context.Context, base, path string, body any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	cl := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("go-librespot %s returned HTTP %d", path, resp.StatusCode)
	}
	return nil
}
