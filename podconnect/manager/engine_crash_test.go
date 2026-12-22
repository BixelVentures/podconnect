package main

import (
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// crashingEngine is a room whose Spotify engine dies on its own the moment die is called. The next engine is fresh.
func crashingEngine(t *testing.T, engine *fakeFreshEngine) (rt *roomRuntime, die func(login int, before func(*roomRuntime))) {
	t.Helper()
	fastResume(t)
	server := httptest.NewServer(engine.handler(t))
	t.Cleanup(server.Close)
	primary, _ := resetRooms(t, server.URL)
	roomRecoveries.Lock()
	roomRecoveries.byRoom = nil
	roomRecoveries.Unlock()
	rt = &roomRuntime{room: primary, stop: make(chan struct{}), freshNativePending: true}
	source, _ := rt.live.beginPhase(rt.live.beginRun(rt.stop))
	started := make(chan *exec.Cmd, 8)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		rt.keepAlive("go-librespot", &rt.glCmd, func() *exec.Cmd {
			cmd := exec.Command("sleep", "60")
			started <- cmd
			return cmd
		})
	}()
	t.Cleanup(func() {
		close(rt.stop)
		rt.mu.Lock()
		cmd := rt.glCmd
		rt.mu.Unlock()
		if cmd != nil {
			_ = cmd.Process.Kill()
		}
		<-ended
	})
	return rt, func(login int, before func(*roomRuntime)) {
		t.Helper()
		cmd := <-started
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
			rt.mu.Lock()
			running := rt.glCmd == cmd
			rt.mu.Unlock()
			if running {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the engine did not start")
			}
		}
		rt.live.refreshStatus(source, primary.Librespot) // the manager's own regular read
		if before != nil {
			before(rt)
		}
		engine.mu.Lock()
		engine.playingURI, engine.positionMS, engine.reads, engine.loginAfter = "", 0, 0, login
		engine.mu.Unlock()
		_ = cmd.Process.Kill()
	}
}

func recoveryWithin(d time.Duration) *roomRecovery {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got := lastRoomRecovery("r0"); got != nil {
			return got
		}
	}
	return nil
}

func TestTheMusicGoesOnAfterTheEngineCrashed(t *testing.T) {
	engine := &fakeFreshEngine{bindingRoom: "r0", playingURI: lastChristmas, positionMS: 31_000}
	rt, die := crashingEngine(t, engine)
	rt.live.applyEvent("playing", map[string]any{"context_uri": xmasPlaylist, "uri": lastChristmas})
	die(2, nil)
	if got := recoveryWithin(5 * time.Second); got == nil || got.State != recoveryResumed {
		t.Fatalf("the music is gone: %+v", got)
	}
	engine.mu.Lock()
	if len(engine.plays) != 1 || engine.plays[0]["uri"] != xmasPlaylist || engine.plays[0]["skip_to_uri"] != lastChristmas ||
		engine.positionMS != 31_000 {
		t.Errorf("not the same place in the same list: %v at %d ms", engine.plays, engine.positionMS)
	}
	engine.mu.Unlock()

	// A song that takes the engine down again is not started over and over.
	roomRecoveries.Lock()
	roomRecoveries.byRoom = nil
	roomRecoveries.Unlock()
	die(2, nil)
	if got := recoveryWithin(5 * time.Second); got == nil || got.State != recoveryStopped || got.Reason != "engine_crashed" {
		t.Fatalf("second crash: %+v", got)
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if len(engine.plays) != 1 {
		t.Errorf("the song was started again: %v", engine.plays)
	}
}

// A guest's login ends with the engine; the next one is the house's own. The guest's song is not started on it.
func TestACrashNeverMovesASongToAnotherAccount(t *testing.T) {
	engine := &fakeFreshEngine{bindingRoom: "r0", playingURI: lastChristmas, user: "guest"}
	_, die := crashingEngine(t, engine)
	die(2, func(*roomRuntime) {
		engine.mu.Lock()
		engine.user = "house"
		engine.mu.Unlock()
	})
	time.Sleep(4 * time.Second)
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if len(engine.plays) != 0 {
		t.Fatalf("the guest's song plays on the house's account: %v", engine.plays)
	}
}

func TestACrashStartsNothingThatIsNotWanted(t *testing.T) {
	event := func(typ string, data map[string]any) func(*roomRuntime) {
		return func(rt *roomRuntime) { rt.live.applyEvent(typ, data) }
	}
	for name, tc := range map[string]struct {
		playing string
		before  func(*roomRuntime) // between the engine's last answer and the crash
		after   func()
	}{
		"nothing played":      {"", nil, nil},
		"paused just before":  {lastChristmas, event("paused", nil), nil},
		"another song chosen": {lastChristmas, event("will_play", map[string]any{"uri": "spotify:track:" + strings.Repeat("B", 22)}), nil},
		"the family pressed something meanwhile": {lastChristmas, nil, func() {
			time.Sleep(50 * time.Millisecond)
			noteUserCommand("r0")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			engine := &fakeFreshEngine{bindingRoom: "r0", playingURI: tc.playing}
			_, die := crashingEngine(t, engine)
			die(40, tc.before)
			if tc.after != nil {
				tc.after()
			}
			time.Sleep(500 * time.Millisecond)
			engine.mu.Lock()
			defer engine.mu.Unlock()
			if len(engine.plays) != 0 {
				t.Fatalf("started by itself: %v", engine.plays)
			}
		})
	}
}
