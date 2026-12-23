package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// A room's start level has one source: its HomePod output's own volume in
// OwnTone, never above the shared start ceiling (startVolumePercent, 35 %).
// A room set to 8 % starts at 8 %; one left at 60 % starts at 35 %. OwnTone's
// start proof (policy v2) reports the same level to the Native engine, so the
// queue, Find musik, play_media, a Spotify app transfer, radio and
// connect-recovery all start at it.

//
// Session volume (owner decision 27 Nov): the ceiling applies only when a
// listening session starts, i.e. when nothing has played in the room for
// sessionQuietAfter. Within a session (playing, or stopped less than
// sessionQuietAfter ago) a new song, playlist or radio station keeps the
// level the room has now. sessionVolumeKeeper ends a session: once a room has
// been quiet that long, its HomePod output is lowered to the ceiling, so every
// start path (OwnTone's own native start included) finds the start level there.

// sessionQuietAfter is the silence that ends a listening session.
const sessionQuietAfter = 15 * time.Minute

// sessionKeeperTick is how often the keeper looks at the rooms.
const sessionKeeperTick = 5 * time.Second

// roomSessions holds when each room last played (in this process) and at what
// level. A room the manager has not seen play is quiet: after a restart the
// ceiling applies.
var roomSessions = struct {
	sync.Mutex
	rooms map[string]roomSession
}{rooms: map[string]roomSession{}}

type roomSession struct {
	lastAudible time.Time
	level       int // the level the room last played at, -1 when unknown
}

// sessionClock is the keeper's clock (replaced in tests).
var sessionClock = time.Now

// markRoomAudible records that the room plays now, at level (-1: unknown,
// keep the level seen before).
func markRoomAudible(roomID string, level int) {
	if roomID == "" {
		return
	}
	roomSessions.Lock()
	defer roomSessions.Unlock()
	session, ok := roomSessions.rooms[roomID]
	if !ok {
		session.level = -1
	}
	session.lastAudible = sessionClock()
	if level >= 0 {
		session.level = clampPct(level)
	}
	roomSessions.rooms[roomID] = session
}

// setRoomSessionLevel records an explicit volume set on a quiet room: within a
// session it is the room's level for the next start (the latest explicit wish
// wins over the level the room last played at). It is never above the start ceiling, unless the room played louder: then
// a quieter choice stands as it is.
// A room without a session needs nothing: its output volume is the level.
func setRoomSessionLevel(roomID string, pct int) {
	roomSessions.Lock()
	defer roomSessions.Unlock()
	session, ok := roomSessions.rooms[roomID]
	if !ok || sessionClock().Sub(session.lastAudible) >= sessionQuietAfter {
		return
	}
	session.level = min(clampPct(pct), max(session.level, startVolumePercent))
	roomSessions.rooms[roomID] = session
}

// roomSessionLevel is the level of the room's current session: ok when the room
// played less than sessionQuietAfter ago (level -1 when its level is unknown).
func roomSessionLevel(roomID string) (level int, ok bool) {
	roomSessions.Lock()
	session, found := roomSessions.rooms[roomID]
	roomSessions.Unlock()
	if !found || sessionClock().Sub(session.lastAudible) >= sessionQuietAfter {
		return -1, false
	}
	return session.level, true
}

// roomSessionActive reports whether the room played less than
// sessionQuietAfter ago.
func roomSessionActive(roomID string) bool {
	_, ok := roomSessionLevel(roomID)
	return ok
}

// roomIDForOutput is the configured room whose HomePod is this output.
func roomIDForOutput(outputID string) string {
	if outputID == "" {
		return ""
	}
	for _, r := range loadRooms() {
		if r.HomepodID == outputID {
			return r.ID
		}
	}
	return ""
}

// startLevelFor caps an output volume at the start ceiling (a fresh session).
func startLevelFor(volume int) int {
	return min(clampPct(volume), startVolumePercent)
}

// startLevelForRoomVolume is the start level of a room whose output is at this
// volume: within a session the level the room plays at (the current volume),
// else the output volume capped at the ceiling.
func startLevelForRoomVolume(roomID string, volume int) int {
	if level, ok := roomSessionLevel(roomID); ok && roomID != "" {
		if level >= 0 {
			return level
		}
		return clampPct(volume)
	}
	return startLevelFor(volume)
}

// startLevelForOutput is the start level of this HomePod output. When OwnTone
// cannot be read the ceiling applies, never anything louder.
func startLevelForOutput(outputID string) int {
	primary := primaryRoom()
	if outputID == "" || primary == nil {
		return startVolumePercent
	}
	devs, _ := fetchOutputsFrom(primary.OwnTone)
	for _, d := range devs {
		if d.ID == outputID && d.hasVolume {
			return startLevelForRoomVolume(roomIDForOutput(outputID), d.volume)
		}
	}
	return startVolumePercent
}

// sessionOutputs are the outputs the keeper may lower (replaced in tests).
var sessionOutputs = func(base string) ([]device, bool) { return fetchOutputsFrom(base) }

// sessionSetVolume lowers one output (replaced in tests).
var sessionSetVolume = setOwntoneOutputVolume

// sessionPlayerState is OwnTone's player state (replaced in tests).
var sessionPlayerState = owntonePlayerState

// keepSessionVolumes is one keeper pass: a room that plays (Spotify's
// OwnTone playing its selected output, or radio on the room) keeps its session;
// a room quiet for sessionQuietAfter whose HomePod output is above the ceiling
// is lowered to it. It never raises a volume and never touches a playing room.
func keepSessionVolumes(rooms []*Room, radioPlaying func(string) (bool, int)) {
	states := map[string]string{}
	outputs := map[string][]device{}
	// Single-engine: every room's HomePod is an output on the primary room's OwnTone.
	primary := ""
	for _, room := range rooms {
		if room != nil && room.Idx == 0 {
			primary = room.OwnTone
		}
	}
	for _, room := range rooms {
		if room == nil || room.HomepodID == "" || room.OwnTone == "" {
			continue
		}
		base := room.OwnTone
		if primary != "" {
			base = primary
		}
		if _, ok := states[base]; !ok {
			states[base] = sessionPlayerState(base)
			devs, ok := sessionOutputs(base)
			if !ok {
				devs = nil
			}
			outputs[base] = devs
		}
		for _, d := range outputs[base] {
			if d.ID != room.HomepodID {
				continue
			}
			if playing, level := radioPlaying(room.ID); playing {
				markRoomAudible(room.ID, level)
				break
			}
			if d.Selected && states[base] == "play" {
				level := -1
				if d.hasVolume {
					level = d.volume
				}
				markRoomAudible(room.ID, level)
				break
			}
			if roomSessionActive(room.ID) || !d.hasVolume || d.volume <= startVolumePercent+volTol {
				break
			}
			sessionSetVolume(base, d.ID, startVolumePercent)
			log.Printf("session volume [%s]: quiet for %s, start level back to %d%%", room.Name,
				sessionQuietAfter, startVolumePercent)
			break
		}
	}
}

// sessionVolumeKeeper runs keepSessionVolumes until stop closes.
func sessionVolumeKeeper(stop <-chan struct{}) {
	ticker := time.NewTicker(sessionKeeperTick)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			keepSessionVolumes(loadRooms(), radioOwner.playingLevel)
		}
	}
}

// startLevelForRoom is the start level of the room's HomePod output.
func startLevelForRoom(roomID string) int {
	room := roomByID(roomID)
	if room == nil {
		return startVolumePercent
	}
	return startLevelForOutput(room.HomepodID)
}

// startLevelAccepted reports whether an observed output level is the start level
// (at most the level, within the bridge's rounding tolerance below it).
func startLevelAccepted(volume, level int) bool {
	return volume <= level && volume >= level-volTol
}

// setQuietRoomVolume puts the chosen volume on the quiet room's HomePod output.
// That output volume is the room's start level (capped at 35 % by every start).
func setQuietRoomVolume(ctx context.Context, primary, room *Room, pct int) error {
	if room.HomepodID == "" {
		return fmt.Errorf("room has no HomePod output")
	}
	query := url.Values{"volume": {strconv.Itoa(clampPct(pct))}, "output_id": {room.HomepodID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, primary.OwnTone+"/api/player/volume?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return playerRefusal{"owntone volume", resp.StatusCode}
	}
	return nil
}
