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
//  2. (an engine without a Native route binding) the room's saved HomePod is
//     the ONLY selected output on Spotify's OwnTone
//     (others deselected), seated at the room's start level before selection,
//     and confirmed by reading the outputs back;
//  3. only then play.
//
// If 1 or 2 cannot be made and confirmed, nothing is played and the command
// fails cleanly. The watchdog never decides where sound goes: it only keeps
// already-playing sound where playInRoom put it.

import (
	"errors"
	"time"
)

var errRoomOutput = errors.New("the room's HomePod could not be made the only output; nothing played")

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
		return errRoomOutput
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
			return errRoomOutput
		}
		if err := alignEngineAlias(primary, room); err != nil {
			return err
		}
		if fileExists(releasedPath(primary)) {
			// A released route is no longer the engine's: it is claimed again at the
			// room's start level, exactly as the released-resume barrier did.
			return selectRoomOutputAlone(primary.OwnTone, room.HomepodID, true)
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
		return errRoomOutput
	}
	for deadline := time.Now().Add(roomAliasSettle); ; {
		if spotifyRouteRoomID(librespotStatus(primary.Librespot), loadRooms()) == room.ID {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errRoomOutput
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// selectRoomOutputAlone makes outputID the only selected output on OwnTone and
// confirms it. A newly selected (or released) HomePod is first seated at the
// room's start level, so the room never starts loud; an already selected one
// keeps its level.
func selectRoomOutputAlone(base, outputID string, released bool) error {
	devs, ok := fetchOutputsFrom(base)
	if !ok {
		return errRoomOutput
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
	level := startLevelForOutput(outputID)
	if fresh && !primeConfiguredStartVolume(base, outputID, false) {
		return errRoomOutput
	}
	if !(found && alone) && !selectOnOwntoneAt(base, outputID) {
		return errRoomOutput
	}
	volume, selected, exact := knownStartOutput(base, outputID)
	if !exact || !selected || (fresh && !startLevelAccepted(volume, level)) {
		return errRoomOutput
	}
	if fresh {
		// A HomePod can come back at its own earlier level a moment after its
		// selection (Green check 29 Nov): hold it at the room's level meanwhile.
		hold := roomSelectHold
		go hold(base, outputID, level)
	}
	return nil
}
