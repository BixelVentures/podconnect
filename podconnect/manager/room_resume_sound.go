package main

// Pause and resume that always end in sound or in an honest error
// (Green 29 Nov 18:27: »music doesn't work«).
//
// The incident: a Spotify track was paused through HA. The engine's pause only
// stops PCM, so OwnTone saw an underrun (»Source is not providing sufficient
// data«), suspended the pipe in "pause" and dropped the HomePod's AirPlay
// session; bound-state then answered 409 for the whole pause. 54 minutes later
// the resume continued the engine's old stream (its CDN URL and audio key are
// fixed for a stream's lifetime) and OwnTone was resumed on an empty pipe: it
// suspended again at once, and our OwnTone patches block the stock
// self-restart after an underrun. Nothing was logged, nothing measured whether
// bytes flowed, and the room was silent while it claimed to play.
//
// Now (architecture review R2 + R6):
//
//   - Pause: after the engine has paused, OwnTone is stopped instead of left
//     suspended on the pipe. A stopped OwnTone starts the pipe again cleanly
//     (pipe autostart, or a plain play) with a fresh AirPlay session.
//   - Resume: the manager measures the engine's PCM bytes. After a pause of
//     resumeReloadAfterPause or more, or when no PCM follows a resume, the
//     current track is loaded again at its position (fresh stream, CDN URL and
//     audio key), once. Only then is OwnTone asked to play, so it never starts
//     on an empty pipe. If that still gives no PCM, the engine is paused and the
//     room's recovery says "stopped": never a silent "playing".
//
// Logs carry outcomes only: never a URI, account, position or payload.

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Replaced in tests.
var (
	// A pause this long or longer is resumed by loading the track again.
	resumeReloadAfterPause = 10 * time.Minute
	// How long a plain resume may take before its first PCM.
	resumeFirstPCMWait = 1500 * time.Millisecond
	// How long a reload may take before its first PCM (context, stream, seek).
	resumeReloadPCMWait = 3 * time.Second
	// How long OwnTone may take to report "play" once PCM flows.
	resumeOutputWait = 1500 * time.Millisecond
	resumeSoundPoll  = 100 * time.Millisecond
	// The room-control reply waits at most this long; a heal still running
	// finishes in the background with the same honesty. Control's HTTP
	// timeout for room-control is 9 s; 4 s here hit its old 4 s timeout
	// and HA answered 500 for a resume that then played (Green 30 Nov 09:19).
	resumeReplyWait = 2500 * time.Millisecond
)

// pcmFlowBytes is the engine output that proves PCM flows: well above its
// control traffic, below one FIFO buffer (64 KiB) so a not yet reading OwnTone
// cannot hide it.
const pcmFlowBytes = 16 * 1024

// enginePCMBytes reports how many bytes the primary engine has written so far
// (its PCM into OwnTone's FIFO dominates its writes), or false when that cannot
// be measured. Replaced in tests.
var enginePCMBytes = func(primary *Room) (uint64, bool) {
	if mgr == nil || primary == nil {
		return 0, false
	}
	rt := mgr.runtime(primary.ID)
	if rt == nil {
		return 0, false
	}
	rt.mu.Lock()
	pid := 0
	if rt.glCmd != nil && rt.glCmd.Process != nil {
		pid = rt.glCmd.Process.Pid
	}
	rt.mu.Unlock()
	if pid <= 0 {
		return 0, false
	}
	return procWrittenBytes(fmt.Sprintf("/proc/%d/io", pid))
}

// procWrittenBytes reads "wchar" from a /proc/<pid>/io file.
func procWrittenBytes(path string) (uint64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "wchar:"); ok {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// pauseClock remembers since when the one Spotify engine has been paused.
type pauseClock struct {
	mu    sync.Mutex
	since time.Time
}

var spotifyPause pauseClock

func (c *pauseClock) observe(paused bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !paused:
		c.since = time.Time{}
	case c.since.IsZero():
		c.since = now
	}
}

// pausedFor is 0 when the pause start is unknown (e.g. after a manager restart).
func (c *pauseClock) pausedFor(now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.since.IsZero() {
		return 0
	}
	return now.Sub(c.since)
}

// stopOwnToneAfterPause stops Spotify's OwnTone once the engine has paused and
// OwnTone sits suspended on the pipe ("pause"). A playing OwnTone was asked to
// pause first by the caller; one that still reports "play" belongs to a Native
// owner (its plain pause is a no-op) and is left to that owner. A refused stop
// changes nothing and is not retried: the next resume measures its PCM.
func stopOwnToneAfterPause(base string) {
	if owntonePlayerState(base) == "pause" {
		_ = owntoneTransport(base, "stop")
	}
}

// primaryLive is the primary runtime's engine observation, or nil.
func primaryLive(primary *Room) *glLive {
	if mgr == nil || primary == nil {
		return nil
	}
	if rt := mgr.runtime(primary.ID); rt != nil {
		return &rt.live
	}
	return nil
}

// resumeWithSound resumes the paused engine and returns only when PCM flows
// and OwnTone plays it, or with an error after the room was paused honestly.
// A newer room command cancels it (t): it stops at its next step and leaves the engine to that command.
func resumeWithSound(primary *Room, t healTicket) error {
	base := primary.Librespot
	var snap playbackSnapshot
	fail := func(reason string) error {
		if t.superseded() || movedOn(base, snap) {
			log.Printf("room-control: resume stopped by a newer command")
			return errHealSuperseded
		}
		return resumeGiveUp(primary, reason)
	}
	before := librespotStatus(base)
	pausedFor := spotifyPause.pausedFor(time.Now())
	haveSnap := false
	if before.Active && (before.Paused || before.Stopped) {
		snap, haveSnap = capturePlaybackSnapshot(base, primaryLive(primary), spotifyRouteRoomID(before, loadRooms()))
	}
	if before.Active && before.Paused && haveSnap && pausedFor >= resumeReloadAfterPause {
		log.Printf("room-control: resume after a %d min pause; reloading the track at its position", int(pausedFor.Minutes()))
		mark, measured := enginePCMBytes(primary)
		if reloadAtPosition(base, snap, t) && soundFollows(primary, snap, mark, measured, resumeReloadPCMWait, t) {
			log.Printf("room-control: reloaded track plays")
			return nil
		}
		return fail("reload_without_sound")
	}
	mark, measured := enginePCMBytes(primary)
	if t.superseded() {
		return errHealSuperseded
	}
	if err := librespotTransport(base, "resume"); err != nil {
		return err
	}
	if gl := librespotStatus(base); !gl.Active || gl.Paused || gl.Stopped {
		return fmt.Errorf("engine not playing after resume")
	}
	if soundFollows(primary, snap, mark, measured, resumeFirstPCMWait, t) {
		return nil
	}
	if !haveSnap || t.superseded() {
		return fail("no_pcm_after_resume")
	}
	log.Printf("room-control: no PCM after resume; reloading the track at its position")
	mark, measured = enginePCMBytes(primary)
	if reloadAtPosition(base, snap, t) && soundFollows(primary, snap, mark, measured, resumeReloadPCMWait, t) {
		log.Printf("room-control: reloaded track plays")
		return nil
	}
	return fail("reload_without_sound")
}

// healTicket is the room-control order a heal began at; a newer room command supersedes it.
type healTicket uint64

var errHealSuperseded = fmt.Errorf("heal superseded by a newer room command")

// currentHeal: a ticket for a heal that begins now (the watchdog's own heals use it too).
func currentHeal() healTicket { return healTicket(roomControlOrder.gen.Load()) }

func (t healTicket) superseded() bool { return roomControlOrder.gen.Load() != uint64(t) }

// soundFollows waits until the engine has written PCM since mark, then makes
// sure OwnTone plays it (a stopped or suspended pipe is started only now, on a
// filled FIFO). Without a byte measurement it falls back to starting OwnTone.
// Another song may have begun meanwhile, the list's next one or a newer choice: it needs the speaker just the same.
func soundFollows(primary *Room, snap playbackSnapshot, mark uint64, measured bool, wait time.Duration, t healTicket) bool {
	if t.superseded() {
		return false
	}
	if !measured {
		if otherAccount(primary.Librespot, snap) {
			return false
		}
		if state := owntonePlayerState(primary.OwnTone); state == "pause" || state == "stop" {
			return owntoneTransport(primary.OwnTone, "play") == nil
		}
		return true
	}
	deadline := time.Now().Add(wait)
	for {
		if now, ok := enginePCMBytes(primary); ok && now >= mark+pcmFlowBytes {
			break
		}
		if !time.Now().Before(deadline) || t.superseded() {
			return false
		}
		time.Sleep(resumeSoundPoll)
	}
	asked := false
	deadline = time.Now().Add(resumeOutputWait)
	for {
		state := owntonePlayerState(primary.OwnTone)
		if state == "play" {
			return true
		}
		if t.superseded() {
			return false
		}
		if !asked && (state == "pause" || state == "stop") {
			if otherAccount(primary.Librespot, snap) {
				return false
			}
			asked = true
			_ = owntoneTransport(primary.OwnTone, "play")
			continue
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(resumeSoundPoll)
	}
}

// otherAccount: somebody else is logged in than when snap was taken. Its song is not theirs to play or to pause.
func otherAccount(base string, snap playbackSnapshot) bool {
	st, ok := readEngineStatus(base)
	now := canonicalUsernameDigest(st.Username)
	return ok && snap.Account != "" && now != "" && now != snap.Account
}

// movedOn: the engine plays something else than snap. A song can get there without a room command (a start, somebody's
// phone), so a heal asks the engine itself before each step, besides the order of commands. A paused other song is what
// a load that went wrong leaves, not a newer wish.
func movedOn(base string, snap playbackSnapshot) bool {
	if otherAccount(base, snap) {
		return true
	}
	st, ok := readEngineStatus(base)
	return ok && snap.TrackURI != "" && st.Track != nil && st.Track.URI != snap.TrackURI && !st.Paused && !st.Stopped
}

// reloadAtPosition loads snap's track again (same context when known) paused,
// seeks to its position and resumes: a fresh stream, CDN URL and audio key.
func reloadAtPosition(base string, snap playbackSnapshot, t healTicket) bool {
	if !resumeTrackURI.MatchString(snap.TrackURI) || t.superseded() || movedOn(base, snap) {
		return false
	}
	roomControlMoves()
	loaded := false
	if snap.ContextURI != "" {
		loaded = enginePost(base, "/player/play", map[string]any{"uri": snap.ContextURI, "skip_to_uri": snap.TrackURI, "paused": true})
	}
	if !loaded && !t.superseded() && !movedOn(base, snap) {
		loaded = enginePost(base, "/player/play", map[string]any{"uri": snap.TrackURI, "paused": true})
	}
	roomControlMoves() // Also what was chosen while it loaded: a heal does not always hold the turn.
	if !loaded {
		return false
	}
	// The engine loads the track at 0 ms and answers a seek with 200 whether it took it or not (Green 30 Nov
	// 08:41: the reload after a 31 min pause played from 0 s instead of 37 s). The position is set and then read
	// back, before and after the resume; a seek that did not take is sent again.
	// The paused engine's output has no reader (OwnTone is stopped): the seek is sent once the engine reports
	// the reloaded track (an earlier seek has no stream to move) and read back briefly, never retried for
	// seconds (Green 30 Nov 09:19: three 1 s retries made the heal take more than 4 s). The engine seeks to its
	// state's position on play, and the position is verified again once it plays.
	seekTo := snap.PositionMS >= 1000
	if seekTo && !seekReloadedPaused(base, snap) {
		log.Printf("room-control: the reloaded track did not take its position before play")
	}
	if t.superseded() || movedOn(base, snap) || librespotTransport(base, "resume") != nil {
		return false
	}
	if seekTo && !seekReloaded(base, snap, true, t) {
		log.Printf("room-control: the reloaded track plays from another position")
	}
	st, ok := readEngineStatus(base)
	return ok && st.Track != nil && st.Track.URI == snap.TrackURI && !st.Paused && !st.Stopped
}

// Replaced in tests: how long a reloaded track's position is read back after a seek, and how many seeks are sent.
var (
	reloadSeekWait     = time.Second
	reloadSeekAttempts = 3
)

// reloadSeekTolerance: how far the reported position may be from the snapshot's (a playing track moves on).
const reloadSeekTolerance = 1000

// atReloadPosition: the engine reports the reloaded track at the snapshot's position (paused: within the tolerance;
// playing: not before it, and not more than the wait further on).
func atReloadPosition(st engineStatus, snap playbackSnapshot, playing bool) bool {
	if st.Track == nil || st.Track.URI != snap.TrackURI {
		return false
	}
	ahead := int64(reloadSeekTolerance)
	if playing {
		ahead += int64(reloadSeekAttempts) * reloadSeekWait.Milliseconds()
	}
	return st.Track.Position >= snap.PositionMS-reloadSeekTolerance && st.Track.Position <= snap.PositionMS+ahead
}

// Replaced in tests: how long a paused reload's one seek is read back.
var reloadPausedSeekWait = 300 * time.Millisecond

// seekReloadedPaused sends one seek to the paused, reloaded track once the engine reports that track, and reads
// its position back for reloadPausedSeekWait.
func seekReloadedPaused(base string, snap playbackSnapshot) bool {
	deadline := time.Now().Add(reloadPausedSeekWait)
	sent := false
	for {
		st, ok := readEngineStatus(base)
		if ok && atReloadPosition(st, snap, false) {
			return true
		}
		if ok && !sent && st.Track != nil && st.Track.URI == snap.TrackURI {
			sent = true
			_ = enginePost(base, "/player/seek", map[string]any{"position": snap.PositionMS})
			continue
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(resumePoll)
	}
}

// seekReloaded seeks the reloaded track to the snapshot's position until the engine reports it there.
func seekReloaded(base string, snap playbackSnapshot, playing bool, t healTicket) bool {
	if st, ok := readEngineStatus(base); ok && atReloadPosition(st, snap, playing) {
		return true
	}
	for attempt := 0; attempt < reloadSeekAttempts; attempt++ {
		if t.superseded() || movedOn(base, snap) {
			return false
		}
		_ = enginePost(base, "/player/seek", map[string]any{"position": snap.PositionMS})
		for deadline := time.Now().Add(reloadSeekWait); ; {
			if st, ok := readEngineStatus(base); ok && atReloadPosition(st, snap, playing) {
				return true
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(resumePoll)
		}
	}
	return false
}

// resumeGiveUp pauses the engine (it keeps the session, so the next press
// tries again) and reports the room as stopped: never a silent "playing".
func resumeGiveUp(primary *Room, reason string) error {
	_ = librespotTransport(primary.Librespot, "pause")
	stopOwnToneAfterPause(primary.OwnTone)
	log.Printf("room-control: resume gave no sound (%s); room paused", reason)
	recordRoomRecovery(primary.ID, recoveryStopped, reason)
	return fmt.Errorf("resume gave no sound")
}

// --- the HomePod route of a paused engine ------------------------------------

// pausedEngine reports an engine that is paused or stopped. A pause stops
// OwnTone (0.26.111), so its HomePod has no AirPlay session: the room's queue
// is shown read-only without asking OwnTone for the route (no refused read
// every time the queue is shown, no OwnTone log line). A jump needs the room to
// play; a transport command still asks OwnTone, once per tap.
func pausedEngine(rt *roomRuntime) bool {
	if rt == nil {
		return false
	}
	gl := rt.live.Get()
	return gl.Active && (gl.Paused || gl.Stopped)
}
