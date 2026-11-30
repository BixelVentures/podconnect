package main

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Green 29 Nov 18:27 (Køkkenalrum): »Ain't No Mountain High Enough« was paused
// through HA, and play 54 min later gave no sound while the room showed
// playing. These tests drive /api/room-control with the engine and OwnTone
// fixtures, a measured PCM byte count, and a stream that is stale after a long
// pause (it writes nothing until the track is loaded again).

const resumeTrack = "spotify:track:7tqhbajSfrz2F7E1Z75ASX"

func newSoundFixture(t *testing.T) *controlFixture {
	t.Helper()
	f := newControlFixture(t)
	f.track, f.positionMS = resumeTrack, 33700
	oldBytes, oldWaits := enginePCMBytes, []time.Duration{resumeFirstPCMWait, resumeReloadPCMWait, resumeOutputWait, resumeSoundPoll}
	oldSeek := []time.Duration{reloadSeekWait, resumePoll, reloadPausedSeekWait}
	reloadSeekWait, resumePoll, reloadPausedSeekWait = 40*time.Millisecond, 10*time.Millisecond, 40*time.Millisecond
	enginePCMBytes = func(*Room) (uint64, bool) { f.mu.Lock(); defer f.mu.Unlock(); return f.pcmBytes, true }
	resumeFirstPCMWait, resumeReloadPCMWait, resumeOutputWait, resumeSoundPoll = 150*time.Millisecond, 300*time.Millisecond, 150*time.Millisecond, 10*time.Millisecond
	spotifyPause.observe(false, time.Now())
	roomRecoveries.Lock()
	roomRecoveries.byRoom = nil
	roomRecoveries.Unlock()
	t.Cleanup(func() {
		enginePCMBytes = oldBytes
		resumeFirstPCMWait, resumeReloadPCMWait, resumeOutputWait, resumeSoundPoll = oldWaits[0], oldWaits[1], oldWaits[2], oldWaits[3]
		spotifyPause.observe(false, time.Now())
		reloadSeekWait, resumePoll, reloadPausedSeekWait = oldSeek[0], oldSeek[1], oldSeek[2]
	})
	return f
}

// pausedSince puts the fixture in the state a pause leaves: engine paused and,
// since R2, OwnTone stopped.
func (f *controlFixture) pausedSince(d time.Duration) {
	f.mu.Lock()
	f.enginePaused, f.ownTone = true, "stop"
	f.mu.Unlock()
	spotifyPause.observe(false, time.Now())
	spotifyPause.observe(true, time.Now().Add(-d))
}

func captureLog(t *testing.T) *strings.Builder {
	t.Helper()
	var out strings.Builder
	previous := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &out
}

func countSent(sent []string, prefix string) int {
	n := 0
	for _, s := range sent {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}
	return n
}

// G2 (pause): OwnTone ends stopped, never suspended on the pipe; the pause is
// not an underrun.
func TestG2PauseStopsOwnToneInsteadOfSuspendingThePipe(t *testing.T) {
	f := newSoundFixture(t)
	if code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	if !f.enginePaused || f.ownTone != "stop" {
		t.Fatalf("after pause: engine paused=%t, OwnTone %q (want stop)", f.enginePaused, f.ownTone)
	}
	if spotifyPause.pausedFor(time.Now().Add(time.Second)) <= 0 {
		t.Fatal("the pause start was not remembered")
	}
}

// G3 (short resume): play after 10 s continues the same stream, at once, and
// OwnTone is started only once PCM is in the FIFO. No reload.
func TestG3ShortResumeContinuesTheSameStream(t *testing.T) {
	f := newSoundFixture(t)
	f.pausedSince(10 * time.Second)
	if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	want := "POST localhost:3678/player/resume|PUT localhost:3689/api/player/play"
	if got := strings.Join(f.sent(), "|"); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	if f.enginePaused || f.ownTone != "play" || f.positionMS != 33700 {
		t.Fatalf("not playing the same position: paused=%t owntone=%s pos=%d", f.enginePaused, f.ownTone, f.positionMS)
	}
}

// G4 (resume after a long pause, the incident): the old stream is stale. The
// track is loaded again at its position, once, and only then does OwnTone play.
func TestG4ResumeAfterLongPauseReloadsTheTrackAtItsPosition(t *testing.T) {
	f := newSoundFixture(t)
	f.pausedSince(54 * time.Minute)
	f.staleStream = true
	out := captureLog(t)
	if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	sent := f.sent()
	if countSent(sent, `POST localhost:3678/player/play {"paused":true,"uri":"`+resumeTrack+`"}`) != 1 {
		t.Fatalf("track not reloaded paused, once: %q", sent)
	}
	if countSent(sent, `POST localhost:3678/player/seek {"position":33700}`) != 1 {
		t.Fatalf("reload not at the paused position: %q", sent)
	}
	if f.enginePaused || f.ownTone != "play" || f.staleStream {
		t.Fatalf("no sound after the reload: paused=%t owntone=%s stale=%t", f.enginePaused, f.ownTone, f.staleStream)
	}
	if strings.Count(out.String(), "reloading the track at its position") != 1 {
		t.Fatalf("reload not logged exactly once:\n%s", out.String())
	}
	if strings.Contains(out.String(), resumeTrack) {
		t.Fatal("a track URI reached the log")
	}
}

// Green 30 Nov 08:41: after a 31 min pause the reload played »Hey Mor« from 0 s instead of 37 s. The engine
// answers 200 to a seek it did not take right after the load; the position is read back and the seek sent again,
// so the reloaded track plays at its paused position (within 1 s). OwnTone's bound-state is not read meanwhile.
func TestReloadAfterLongPauseResumesAtThePausedPosition(t *testing.T) {
	for _, ignored := range []int{0, 1, 2} {
		f := newSoundFixture(t)
		f.positionMS = 37307
		f.pausedSince(31 * time.Minute)
		f.staleStream = true
		f.seeksIgnoredAfterLoad = ignored
		if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
			t.Fatalf("ignored=%d: %d %+v", ignored, code, reply)
		}
		f.mu.Lock()
		at, paused := f.positionMS, f.enginePaused
		f.mu.Unlock()
		if paused || at < 37307-1000 || at > 37307+1000 {
			t.Fatalf("ignored=%d: reloaded track at %d ms (paused=%t), want 37307 ± 1000", ignored, at, paused)
		}
		if n := countSent(f.sent(), `POST localhost:3678/player/seek {"position":37307}`); n != ignored+1 {
			t.Fatalf("ignored=%d: %d seeks, want %d", ignored, n, ignored+1)
		}
	}
}

// While a reload runs, the paused engine's bound-state is not read: OwnTone would only refuse it (409) and log it.
func TestNoBoundStateReadDuringAReload(t *testing.T) {
	rt := &roomRuntime{}
	rt.live.st = glStatus{Active: true, Paused: true, SelAlias: 1, trackURI: resumeTrack}
	quietBoundState = pausedBoundState{}
	t.Cleanup(func() { quietBoundState = pausedBoundState{} })
	calls := 0
	busy := func() ([]byte, error) { calls++; return nil, errors.New("HTTP 409") }
	release := quietBoundState.hold()
	if _, err, suppressed := quietBoundState.read(rt, "47226606268305", busy); err == nil || !suppressed || calls != 0 {
		t.Fatalf("read during a reload: err=%v suppressed=%t calls=%d", err, suppressed, calls)
	}
	release()
	rt.live.st.Paused = false
	if _, err, _ := quietBoundState.read(rt, "47226606268305", func() ([]byte, error) { calls++; return nil, nil }); err != nil || calls != 1 {
		t.Fatalf("read after the reload: err=%v calls=%d", err, calls)
	}
}

// Green 30 Nov 09:19: during a heal the engine already plays while OwnTone is not started yet; a hold keeps
// bound-state unread then too (three OwnTone 409s were logged on the resume path).
func TestNoBoundStateReadWhileAHealedEnginePlays(t *testing.T) {
	rt := &roomRuntime{}
	rt.live.st = glStatus{Active: true, SelAlias: 1, trackURI: resumeTrack}
	quietBoundState = pausedBoundState{}
	t.Cleanup(func() { quietBoundState = pausedBoundState{} })
	calls := 0
	release := quietBoundState.hold()
	if _, err, suppressed := quietBoundState.read(rt, "47226606268305", func() ([]byte, error) {
		calls++
		return nil, errors.New("HTTP 409")
	}); err == nil || !suppressed || calls != 0 {
		t.Fatalf("read during a heal: err=%v suppressed=%t calls=%d", err, suppressed, calls)
	}
	release()
}

// The room-control reply for a healing resume comes well inside Control's HTTP timeout (9 s): a heal is never
// reported as a failure (Green 30 Nov 09:19: HA answered 500 at 4 s, then the music played).
func TestHealingResumeRepliesBeforeControlTimesOut(t *testing.T) {
	if resumeReplyWait > 3*time.Second {
		t.Fatalf("resume reply waits %s; Control gives room-control 9 s", resumeReplyWait)
	}
}

// A short pause whose stream still starves right after the resume heals by a
// reload at the position (the fallback when the pause length is unknown).
func TestStarveAfterResumeHealsByReload(t *testing.T) {
	f := newSoundFixture(t)
	f.pausedSince(time.Minute)
	f.staleStream = true
	if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	sent := f.sent()
	if countSent(sent, "POST localhost:3678/player/resume") != 2 || countSent(sent, "POST localhost:3678/player/play ") != 1 {
		t.Fatalf("starved resume not healed by one reload: %q", sent)
	}
	if f.enginePaused || f.ownTone != "play" {
		t.Fatalf("no sound: paused=%t owntone=%s", f.enginePaused, f.ownTone)
	}
	// OwnTone is never started on an empty FIFO.
	for i, s := range sent {
		if s == "PUT localhost:3689/api/player/play" && countSent(sent[:i], "POST localhost:3678/player/play ") == 0 {
			t.Fatalf("OwnTone started before any PCM: %q", sent)
		}
	}
}

// When even the reload brings no PCM, the room is paused and reported as
// stopped, and the press fails: never a silent "playing".
func TestResumeWithoutSoundIsAnHonestError(t *testing.T) {
	f := newSoundFixture(t)
	f.pausedSince(time.Minute)
	f.staleStream = true
	enginePCMBytes = func(*Room) (uint64, bool) { return 0, true } // nothing ever flows
	code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`)
	if code != http.StatusBadGateway || reply.OK {
		t.Fatalf("silent room reported as resumed: %d %+v", code, reply)
	}
	if !f.enginePaused {
		t.Fatal("engine left 'playing' without sound")
	}
	if r := lastRoomRecovery("r0"); r == nil || r.State != recoveryStopped {
		t.Fatalf("recovery %+v, want stopped", r)
	}
}

// The watchdog: engine plays, OwnTone does not stream for >5 s → one reload at
// the position; when a later reset is not allowed, the room pauses honestly.
func TestWatchdogReloadsANotStreamingRoomOnceThenPausesHonestly(t *testing.T) {
	h, w := newWatchdogHarness(t)
	reloads, giveUps := 0, 0
	w.act.reload = func(watchdogObservation) bool { reloads++; return false }
	w.act.giveUp = func(string) { giveUps++ }
	h.obs = playingObs()
	h.obs.State = "pause" // OwnTone suspended on a starved pipe
	h.run(w, 8*time.Second)
	if reloads != 1 || h.rebinds != 0 || h.resets != 0 {
		t.Fatalf("after 8 s: reloads=%d rebinds=%d resets=%d, want one reload only", reloads, h.rebinds, h.resets)
	}
	h.run(w, 30*time.Second)
	if reloads != 1 || h.resets != 1 || giveUps != 0 {
		t.Fatalf("after 38 s: reloads=%d resets=%d giveUps=%d", reloads, h.resets, giveUps)
	}
	// A new silent stretch soon after that reset: reload once more, then pause.
	h.obs.State = "play"
	h.advance = true
	h.run(w, 4*time.Second)
	h.advance = false
	h.obs.State = "pause"
	h.run(w, 40*time.Second)
	if reloads != 2 || h.resets != 1 || giveUps != 1 {
		t.Fatalf("rate-limited reset: reloads=%d resets=%d giveUps=%d, want 2/1/1", reloads, h.resets, giveUps)
	}
}

// While the engine is paused, OwnTone's bound-state is read once: a refusal
// for the same paused state is not asked again (OwnTone logged a 409 every
// 2 s for 54 min), and it is read again as soon as the engine plays.
func TestNoBoundStatePollingWhilePaused(t *testing.T) {
	rt := &roomRuntime{}
	rt.live.st = glStatus{Active: true, Paused: true, SelAlias: 1, trackURI: resumeTrack}
	quietBoundState = pausedBoundState{}
	t.Cleanup(func() { quietBoundState = pausedBoundState{} })
	out := captureLog(t)
	calls := 0
	busy := func() ([]byte, error) { calls++; return nil, errors.New("HTTP 409") }
	for i := 0; i < 30; i++ {
		if _, err, _ := quietBoundState.read(rt, "47226606268305", busy); err == nil {
			t.Fatal("a refused read reported success")
		}
	}
	if calls != 1 {
		t.Fatalf("paused room asked OwnTone %d times, want once", calls)
	}
	if n := strings.Count(out.String(), "bound-state refused while the engine is paused"); n != 1 {
		t.Fatalf("logged %d times, want once per state change", n)
	}
	rt.live.st.Paused = false // resume: read every time again
	quietBoundState.read(rt, "47226606268305", busy)
	quietBoundState.read(rt, "47226606268305", busy)
	if calls != 3 {
		t.Fatalf("playing room reads = %d, want every read", calls-1)
	}
	rt.live.st.Paused = true // a new pause is a new state: one read again
	quietBoundState.read(rt, "47226606268305", busy)
	quietBoundState.read(rt, "47226606268305", busy)
	if calls != 4 {
		t.Fatalf("new pause reads = %d, want one", calls-3)
	}
}

func TestProcWrittenBytesReadsWchar(t *testing.T) {
	path := t.TempDir() + "/io"
	if err := os.WriteFile(path, []byte("rchar: 10\nwchar: 123456\nsyscr: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, ok := procWrittenBytes(path); !ok || n != 123456 {
		t.Fatalf("got %d %t", n, ok)
	}
	if _, ok := procWrittenBytes(path + ".missing"); ok {
		t.Fatal("missing file measured")
	}
}

// Function review 30 Nov §3.3: a pause pressed while a resume still heals (a reload after a long pause) is never
// overtaken by the heal. Room controls are serialised and the newer command stops the heal at its next step.
func TestPauseDuringAHealIsNotOvertakenByTheHeal(t *testing.T) {
	f := newSoundFixture(t)
	f.pausedSince(31 * time.Minute)
	f.staleStream = true
	oldReply, oldWait, oldBytes := resumeReplyWait, resumeReloadPCMWait, enginePCMBytes
	resumeReplyWait, resumeReloadPCMWait = 30*time.Millisecond, 2*time.Second
	// The reloaded stream writes nothing yet: the heal waits for PCM.
	enginePCMBytes = func(*Room) (uint64, bool) { return 0, true }
	t.Cleanup(func() { resumeReplyWait, resumeReloadPCMWait, enginePCMBytes = oldReply, oldWait, oldBytes })
	out := captureLog(t)
	if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("resume: %d %+v", code, reply)
	}
	started := time.Now()
	if code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`); code != 200 || !reply.OK {
		t.Fatalf("pause: %d %+v", code, reply)
	}
	if waited := time.Since(started); waited > time.Second {
		t.Fatalf("the pause waited %s for the heal", waited)
	}
	time.Sleep(200 * time.Millisecond)
	f.mu.Lock()
	paused, ownTone := f.enginePaused, f.ownTone
	f.mu.Unlock()
	if !paused || ownTone == "play" {
		t.Fatalf("the heal overtook the pause: paused=%t owntone=%s", paused, ownTone)
	}
	if !strings.Contains(out.String(), "resume stopped by a newer command") ||
		strings.Contains(out.String(), "resume gave no sound") {
		t.Fatalf("heal not stopped by the pause:\n%s", out.String())
	}
}
