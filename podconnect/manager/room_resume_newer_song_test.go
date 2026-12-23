package main

import (
	"strings"
	"testing"
	"time"
)

const newerTrack = "spotify:track:0000000000000000000NEW"

// A new song can reach the engine without passing room-control (a start, the queue, somebody's phone). A resume still
// working on the old song leaves it alone: it is not replaced, not moved to the old song's position and not paused.
func TestResumeLeavesANewerSongAlone(t *testing.T) {
	for _, test := range []struct {
		name  string
		pause time.Duration
		after string // the new song lands once this was sent
	}{
		{"while it waits for sound", time.Minute, "POST localhost:3678/player/resume"},
		{"while it loads the old song again", 31 * time.Minute, "POST localhost:3678/player/play "},
		{"while it finds the old position", 31 * time.Minute, "POST localhost:3678/player/resume"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSoundFixture(t)
			f.pausedSince(test.pause)
			f.staleStream = true
			f.seeksIgnoredAfterLoad = 100
			reloadSeekWait, reloadPausedSeekWait = 100*time.Millisecond, 100*time.Millisecond
			oldReply := resumeReplyWait
			resumeReplyWait = 20 * time.Millisecond
			t.Cleanup(func() { resumeReplyWait = oldReply })
			if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
				t.Fatalf("%d %+v", code, reply)
			}
			for deadline := time.Now().Add(2 * time.Second); countSent(f.sent(), test.after) == 0; time.Sleep(time.Millisecond) {
				if !time.Now().Before(deadline) {
					t.Fatalf("never sent %s: %q", test.after, f.sent())
				}
			}
			f.mu.Lock()
			f.track, f.positionMS, f.enginePaused, f.writes = newerTrack, 0, false, nil
			f.mu.Unlock()
			time.Sleep(900 * time.Millisecond)
			sent := f.sent()
			if n := countSent(sent, "POST localhost:3678/player/play ") + countSent(sent, "POST localhost:3678/player/seek") + countSent(sent, "POST localhost:3678/player/pause"); n != 0 {
				t.Errorf("the newer song was touched: %q", sent)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.enginePaused || f.track != newerTrack {
				t.Errorf("the newer song does not play: paused=%t", f.enginePaused)
			}
			roomRecoveries.Lock()
			defer roomRecoveries.Unlock()
			for _, recovery := range roomRecoveries.byRoom {
				if recovery.State == recoveryStopped {
					t.Error("the room was reported as stopped")
				}
			}
		})
	}
}

// The pause was in the song's last second: after play it ends, and the list's own next song begins before the speaker
// is started. That is the family's music going on, not a newer wish: it is left alone, but it must be heard.
func TestResumeAtTheEndOfASongStartsTheSpeaker(t *testing.T) {
	f := newSoundFixture(t)
	f.pausedSince(time.Minute)
	f.staleStream = true // the sound follows with the next song only
	old := resumeReplyWait
	resumeReplyWait = 20 * time.Millisecond
	t.Cleanup(func() { resumeReplyWait = old })
	code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`)
	f.mu.Lock()
	f.track, f.positionMS, f.staleStream = "spotify:track:00000000000000000NEXT01", 0, false
	f.pcmBytes += 1 << 20
	f.mu.Unlock()
	time.Sleep(1200 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enginePaused || f.ownTone != "play" {
		t.Fatalf("play answered %d ok=%t, the engine plays, and the speaker is at %s", code, reply.OK, f.ownTone)
	}
	for _, write := range f.writes {
		if strings.Contains(write, "seek") || strings.Contains(write, "3678/player/play") || strings.Contains(write, "pause") {
			t.Fatal("the next song was touched", f.writes)
		}
	}
}
