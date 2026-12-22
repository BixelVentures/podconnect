package main

// Resume after an engine reset: the watchdog's last resort replaces the room's
// go-librespot and Spotify OwnTone. A fresh pair is idle, so without this the
// family's music simply vanished (Green 29 Nov 16:09:32). The reset now
// continues the same playback on the fresh engine through its own local API:
// in the same room through playInRoom (the room's alias and its HomePod as the
// only output, confirmed), play the same context at the same track, seek to
// the same position, and verify that the engine plays that track again. Only
// when that is impossible is the room stopped, and /api/state says so
// (recovery.state "stopped"), so the panel can show an honest state.
//
// Logs carry outcomes only: never a URI, account, position or payload.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	recoveryResumed = "resumed"
	recoveryStopped = "stopped"
)

// playbackSnapshot is what was playing when the watchdog reset the engines.
type playbackSnapshot struct {
	RoomID     string
	ContextURI string
	TrackURI   string
	PositionMS int64
	Account    string // whose login played it (sha256), "" if unread
}

var (
	resumeTrackURI   = regexp.MustCompile(`^spotify:(track|episode):[A-Za-z0-9]{22}$`)
	resumeContextURI = regexp.MustCompile(`^spotify:[a-z]+(:[A-Za-z0-9_.-]+)+$`)
)

// Replaced in tests: how long a fresh engine may take to log in and to play.
var (
	resumeEngineReadyWait = 25 * time.Second
	resumePlayingWait     = 10 * time.Second
	resumePoll            = 250 * time.Millisecond
)

type engineStatus struct {
	Username     string        `json:"username"`
	Paused       bool          `json:"paused"`
	Stopped      bool          `json:"stopped"`
	AliasBinding *aliasBinding `json:"alias_binding"`
	Track        *struct {
		URI      string `json:"uri"`
		Position int64  `json:"position"`
	} `json:"track"`
}

func readEngineStatus(base string) (engineStatus, bool) {
	var st engineStatus
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get(base + "/status")
	if err != nil {
		return st, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&st) != nil {
		return st, false
	}
	return st, true
}

// capturePlaybackSnapshot reads the engine's current track and position. The
// context comes from the engine's own playback events.
func capturePlaybackSnapshot(base string, live *glLive, roomID string) (playbackSnapshot, bool) {
	st, ok := readEngineStatus(base)
	if !ok || st.Track == nil || !resumeTrackURI.MatchString(st.Track.URI) || st.Stopped {
		return playbackSnapshot{}, false
	}
	snap := playbackSnapshot{RoomID: roomID, TrackURI: st.Track.URI, PositionMS: st.Track.Position,
		Account: canonicalUsernameDigest(st.Username)}
	if snap.PositionMS < 0 {
		snap.PositionMS = 0
	}
	if live != nil {
		snap.ContextURI = resumableContext(live.playbackContext())
	}
	return snap, true
}

const (
	crashAnswerAge  = 5 * time.Second  // the engine is read every second: an older answer does not say what played
	crashResumeRest = 10 * time.Minute // a song that takes the engine down again is not started over and over
)

// resumeAfterCrash continues the music when the Spotify engine died by itself in the middle of it. The dead engine
// cannot be asked, so its last answer says what played; the new one continues it like after any other reset.
func (rt *roomRuntime) resumeAfterCrash(now time.Time) {
	primary := rt.room
	if primary.Idx != 0 {
		return
	}
	rt.live.mu.Lock()
	st, at, contextURI := rt.live.answered, rt.live.answeredAt, rt.live.contextURI
	rt.live.mu.Unlock()
	if now.Sub(at) > crashAnswerAge || !st.Active || st.Paused || st.Stopped || !resumeTrackURI.MatchString(st.trackURI) {
		return
	}
	room := roomByID(spotifyRouteRoomID(st, loadRooms()))
	if room == nil || fileExists(releasedPath(primary)) || rt.tonePlaying.Load() {
		return
	}
	if now.Sub(rt.crashResumedAt) < crashResumeRest {
		log.Printf("watchdog[%s]: Spotify engine crashed again; the music is not started again", primary.ID)
		recordRoomRecovery(primary.ID, recoveryStopped, "engine_crashed")
		return
	}
	rt.crashResumedAt = now
	snap := playbackSnapshot{RoomID: room.ID, ContextURI: resumableContext(contextURI), TrackURI: st.trackURI,
		PositionMS: max(st.positionMS, 0), Account: st.accountSHA}
	gen, end := userCommandGen(room.ID), healBegin(room.ID)
	go func() {
		defer end()
		healResume(primary, snap, gen, "engine_crash")
	}()
}

// resumableContext is the list a fresh engine can continue, or "".
func resumableContext(uri string) string {
	if !resumeContextURI.MatchString(uri) || strings.HasPrefix(uri, "spotify:webapi:") {
		return ""
	}
	return uri
}

func enginePost(base, path string, body any) bool {
	raw, _ := json.Marshal(body)
	cl := &http.Client{Timeout: 30 * time.Second}
	resp, err := cl.Post(base+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// resumePlaybackAfterReset continues snap on the fresh engine at base, but
// only while still() says the room's CURRENT desired state still wants exactly
// that playback (asked after the engine is up and again right before the play
// is sent). It returns recoveryResumed, or recoveryStopped with the reason.
// A user command that arrived meanwhile always wins: nothing is resumed and a
// newer playback is never stopped.
func resumePlaybackAfterReset(primary *Room, snap playbackSnapshot, still func() (bool, string)) (string, string) {
	base := primary.Librespot
	if !resumeTrackURI.MatchString(snap.TrackURI) {
		return recoveryStopped, "playback_unreadable"
	}
	// Native can log in before OwnTone listens or discovers the room.
	// Wait on reads alone within the same budget, never retry an alias POST.
	ctx, cancel := context.WithTimeout(context.Background(), resumeEngineReadyWait)
	defer cancel()
	room := roomByID(snap.RoomID)
	if room == nil || room.HomepodID == "" {
		return recoveryStopped, "output_not_ready"
	}
	for {
		reason := "engine_not_ready"
		if st, ok := readEngineStatus(base); ok && st.Username != "" {
			outputs, _ := fetchOutputsContext(ctx, primary.OwnTone)
			if idx, _ := matchOutput(outputs, room.HomepodID, ""); idx >= 0 && ctx.Err() == nil {
				break
			}
			if ok, why := still(); !ok {
				return recoveryStopped, why
			}
			reason = "output_not_ready"
		}
		select {
		case <-ctx.Done():
			return recoveryStopped, reason
		case <-time.After(resumePoll):
		}
	}
	if ok, why := still(); !ok {
		return recoveryStopped, why
	}
	current := roomByID(snap.RoomID)
	if current == nil || current.HomepodID != room.HomepodID {
		return recoveryStopped, "output_not_ready"
	}
	// The fresh engine plays only in the same room, on its HomePod alone.
	played, refused := false, ""
	_ = playInRoom(primary, current, func() error {
		if ok, why := still(); !ok {
			refused = why
			return nil
		}
		if snap.ContextURI != "" {
			played = enginePost(base, "/player/play", map[string]any{"uri": snap.ContextURI, "skip_to_uri": snap.TrackURI, "paused": false})
		}
		if !played {
			played = enginePost(base, "/player/play", map[string]any{"uri": snap.TrackURI, "paused": false})
		}
		if played && snap.PositionMS >= 1000 {
			_ = enginePost(base, "/player/seek", map[string]any{"position": snap.PositionMS})
		}
		return nil
	})
	if refused != "" {
		return recoveryStopped, refused
	}
	if played {
		for deadline := time.Now().Add(resumePlayingWait); ; {
			if now, ok := readEngineStatus(base); ok && now.Track != nil && now.Track.URI == snap.TrackURI && !now.Paused && !now.Stopped {
				return recoveryResumed, ""
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(resumePoll)
		}
	}
	// Never leave a half-started session behind an honest "stopped", but never
	// stop what the user started meanwhile either.
	if ok, _ := still(); ok {
		_ = enginePost(base, "/player/stop", map[string]any{})
	}
	return recoveryStopped, "resume_failed"
}

// roomRecovery is the last watchdog recovery outcome per room, for /api/state.
type roomRecovery struct {
	State  string `json:"state"`            // "resumed" | "stopped"
	Reason string `json:"reason,omitempty"` // why it stopped
	At     int64  `json:"at"`               // unix seconds
}

var roomRecoveries struct {
	sync.Mutex
	byRoom map[string]roomRecovery
}

func recordRoomRecovery(roomID, state, reason string) {
	roomRecoveries.Lock()
	defer roomRecoveries.Unlock()
	if roomRecoveries.byRoom == nil {
		roomRecoveries.byRoom = map[string]roomRecovery{}
	}
	roomRecoveries.byRoom[roomID] = roomRecovery{State: state, Reason: reason, At: time.Now().Unix()}
}

// lastRoomRecovery reports the last outcome within the past 10 minutes.
func lastRoomRecovery(roomID string) *roomRecovery {
	roomRecoveries.Lock()
	defer roomRecoveries.Unlock()
	r, ok := roomRecoveries.byRoom[roomID]
	if !ok || time.Since(time.Unix(r.At, 0)) > 10*time.Minute {
		return nil
	}
	return &r
}
