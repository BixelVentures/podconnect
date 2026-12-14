package main

// One way into sound for a room (owner's rule, 30 Nov: sleeping children).
//
// A play, resume or start addressed to a room makes sound ONLY on that room's
// HomePod. Green 30 Nov 15:08: Frida's paused Spotify (r7, an alias room on the
// one engine) sat on the engine; Afspil on the wall's Køkkenalrum (r0) switched
// the engine's alias to r0 and played, while Spotify's OwnTone still had Frida's
// HomePod selected. »Last Christmas« played in Frida's room for 33 s until the
// watchdog reset the engines.
//
// So every path that makes the engine play for a room goes through playInRoom:
//
//  1. the engine's alias is the addressed room. Without a Native route binding,
//     paused content of another room moves here with it; with one, a session
//     that belongs to another room's route is refused (never resumed there);
//  2. (an engine without a Native route binding, or one whose engine proves it
//     is idle: nothing a start could move) the room's saved HomePod is
//     the ONLY selected output on Spotify's OwnTone
//     (others deselected), seated at the room's start level before selection,
//     and confirmed by reading the outputs back;
//  3. only then play.
//
// If 1 or 2 cannot be made and confirmed, nothing is played and the command
// fails cleanly. The watchdog never decides where sound goes: it only keeps
// already-playing sound where playInRoom put it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var errRoomOutput = errors.New("the room's HomePod could not be made the only output; nothing played")

// roomOutputRefused names the step that refused: a refused start used to leave
// no line at all (Green 10 Dec 11:38, 0.26.126: every Spotify start refused,
// the log silent). errors.Is(err, errRoomOutput) still holds.
func roomOutputRefused(stage string) error { return fmt.Errorf("%w (stage=%s)", errRoomOutput, stage) }

// roomOutputStage is the stage a refusal names ("" when none).
func roomOutputStage(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if i := strings.Index(msg, "(stage="); i >= 0 {
		return strings.TrimSuffix(msg[i+len("(stage="):], ")")
	}
	return "other"
}

// roomSelectHold keeps a freshly selected HomePod at its level (replaced in tests).
var roomSelectHold = holdLevelAfterSelect

// roomAliasSettle bounds how long the engine may take to report the new alias.
var roomAliasSettle = 2 * time.Second

// playInRoom prepares the room's output (alias + HomePod alone, confirmed) and
// then runs play. play is never run when the preparation fails.
func playInRoom(primary, room *Room, play func() error) error {
	if err := prepareRoomOutput(primary, room); err != nil {
		id := ""
		if room != nil {
			id = room.ID
		}
		log.Printf("room-play[%s]: output not prepared (%v); nothing played", id, err)
		return err
	}
	return play()
}

// prepareRoomOutput makes room the engine's room and its HomePod the only
// selected output. Writes only what differs: a room that already is the
// engine's room with its HomePod alone selected gets no write.
func prepareRoomOutput(primary, room *Room) error {
	if primary == nil || room == nil || room.HomepodID == "" {
		return roomOutputRefused("no_room")
	}
	gl := librespotStatus(primary.Librespot)
	if gl.AliasBinding != nil && gl.AliasBinding.valid() {
		// A bound Native engine owns its AirPlay route: on its start it moves the
		// route itself (room_move, OwnTone's move protocol). A plain output write
		// here bypasses that binding: Green 30 Nov 16:10 the kitchen start then
		// stayed silent (»alias_conflict«, »START state rejected: move_source«).
		// So only the alias is chosen here, and only while the engine holds no
		// session elsewhere: paused or playing content that belongs to another
		// room's route is never resumed or moved by a play addressed to this room.
		if spotifyRouteRoomID(gl, loadRooms()) != room.ID && gl.Active && !gl.Stopped {
			return roomOutputRefused("engine_busy_elsewhere")
		}
		if err := alignEngineAlias(primary, room); err != nil {
			return err
		}
		if fileExists(releasedPath(primary)) {
			// A released route is no longer the engine's: it is claimed again at the
			// room's start level, exactly as the released-resume barrier did.
			return selectRoomOutputAlone(primary.OwnTone, room.HomepodID, true)
		}
		if nativeEngineProvenIdle(primary.Librespot, room.ID, gl.AliasBinding) {
			// Green 3 Dec 13:06: the engine had no session, but OwnTone still had
			// Frida's HomePod selected from a pause three hours earlier. A start
			// in Køkkenalrum is then an ordinary pipe start (no move, no route of
			// its own) and sounded in Frida's room until the watchdog re-selected.
			// The engine's own idle proof (no session, no START/MOVE custody, no
			// writer) rules out the move that 0.26.116 protects, so the room's
			// HomePod is made the only output before the start answers. A START
			// that follows deselects everything and selects the same HomePod.
			// No level hold here: a START owns the level (it seats 35 itself), and a
			// manual level write during it would reject it (base revision).
			err := selectRoomOutputAloneHold(primary.OwnTone, room.HomepodID, false, false)
			log.Printf("room-play[%s]: engine proven idle; HomePod made the only output: %s", room.ID, orStage(err))
			return err
		}
		return nil
	}
	if err := alignEngineAlias(primary, room); err != nil {
		return err
	}
	// A released HomePod was given away: whatever another sender left on it, it
	// is seated at the room's start level again before the engine sends sound.
	return selectRoomOutputAlone(primary.OwnTone, room.HomepodID, fileExists(releasedPath(primary)))
}

// alignEngineAlias moves the engine's alias to room and waits until the engine
// reports it. A different alias would make Spotify, Control and the watchdog
// attribute the playback to another room.
func alignEngineAlias(primary, room *Room) error {
	gl := librespotStatus(primary.Librespot)
	if spotifyRouteRoomID(gl, loadRooms()) == room.ID {
		return nil
	}
	if gl.AliasBinding == nil || !gl.AliasBinding.valid() ||
		!selectIdleStartAlias(primary.Librespot, room.ID, gl.AliasBinding) {
		return roomOutputRefused("alias_not_selectable")
	}
	for deadline := time.Now().Add(roomAliasSettle); ; {
		if spotifyRouteRoomID(librespotStatus(primary.Librespot), loadRooms()) == room.ID {
			return nil
		}
		if !time.Now().Before(deadline) {
			return roomOutputRefused("alias_not_settled")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// selectRoomOutputAlone makes outputID the only selected output on OwnTone and
// confirms it. A newly selected (or released) HomePod is first seated at the
// room's start level, so the room never starts loud; an already selected one
// keeps its level.
func selectRoomOutputAlone(base, outputID string, released bool) error {
	return selectRoomOutputAloneHold(base, outputID, released, true)
}

// selectRoomOutputAloneHold is selectRoomOutputAlone; hold=false leaves out the
// level hold after a fresh selection.
func selectRoomOutputAloneHold(base, outputID string, released, holdLevel bool) error {
	devs, ok := fetchOutputsFrom(base)
	if !ok {
		return roomOutputRefused("outputs_unreadable")
	}
	found, alone := false, true
	for _, d := range devs {
		if d.ID == outputID {
			found = d.Selected
		} else if d.Selected {
			alone = false
		}
	}
	fresh := !found || released
	if !fresh && alone {
		return nil
	}
	if fresh && holdLevel {
		defer beginLevelHold()()
	}
	level := startLevelForOutput(outputID)
	if fresh && !primeConfiguredStartVolume(base, outputID, false) {
		return roomOutputRefused("start_level_prime")
	}
	if !(found && alone) && !selectOnOwntoneAt(base, outputID) {
		return roomOutputRefused("output_select")
	}
	volume, selected, exact := knownStartOutput(base, outputID)
	if exact && selected && fresh && volume > level {
		// A HomePod comes back at its own earlier level a moment after its
		// selection (Green check 29 Nov). Green 10 Dec 11:38: after a clean
		// boot the kitchen came back louder than its start level, this readback
		// refused, and every Spotify start in the room answered 409 with
		// nothing played. Seat it at the level again, then read once more.
		setOwntoneOutputVolume(base, outputID, level)
		log.Printf("room-play: HomePod %s came back at %d%% after its selection; set back to the start level %d%%", outputID, volume, level)
		volume, selected, exact = knownStartOutput(base, outputID)
	}
	if !exact || !selected || (fresh && !startLevelAccepted(volume, level)) {
		return roomOutputRefused("output_readback")
	}
	if fresh && holdLevel {
		// A HomePod can come back at its own earlier level a moment after its
		// selection (Green check 29 Nov): hold it at the room's level meanwhile.
		hold := roomSelectHold
		finish := beginLevelHold()
		go func() { defer finish(); hold(base, outputID, level) }()
	}
	return nil
}

// nativeEngineProvenIdle asks the engine for its own idle proof (GET
// /player/aliases?idle_only=1): no session, no stream, no START or MOVE
// custody, no opened writer, and C's absence predicate. Only then can a plain
// output write not bypass a Native route (0.26.116: a write ahead of a MOVE
// left the kitchen silent). Any other answer, an old engine included, is "not
// proven" and nothing is written.
func nativeEngineProvenIdle(base, roomID string, binding *aliasBinding) bool {
	if binding == nil || !binding.valid() || roomID == "" {
		return false
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(base + "/player/aliases?idle_only=1")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16385))
	if err != nil || len(raw) > 16384 {
		return false
	}
	var reply struct {
		IdleOnly bool          `json:"idle_only"`
		Binding  *aliasBinding `json:"binding"`
	}
	return json.Unmarshal(raw, &reply) == nil && reply.IdleOnly && reply.Binding.valid() &&
		reply.Binding.RoomID == roomID && reply.Binding.Registry == binding.Registry &&
		reply.Binding.Incarnation == binding.Incarnation
}

func orStage(err error) string {
	if err == nil {
		return "ok"
	}
	return "refused stage=" + roomOutputStage(err)
}
