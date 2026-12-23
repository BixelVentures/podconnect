package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// radioDuckFixture plays a station in a room on the real radio player and runs
// the radio's duck beside the room's conversation. The last value stops that
// duck, as the end of the process does, and returns when it has let go.
func radioDuckFixture(t *testing.T, station, room string) (*radioPlayer, *duckHouse, func()) {
	t.Helper()
	sessionFixture(t)
	duckHouseFixture(t, newDuckHouse(), "")
	h := newDuckHouse()
	h.state = "stop"
	backend := httptest.NewServer(h)
	t.Cleanup(backend.Close)
	p, _, _ := newTestRadio(t)
	p.base, p.rooms = backend.URL, loadRooms
	if err := radioStart(t, p, "start-"+station, station, room, nil); err != nil {
		t.Fatal(err)
	}
	previous := radioDucks
	radioDucks = &radioDuck{}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { radioDucks.run(stop); close(done) }()
	end := sync.OnceFunc(func() { close(stop); <-done })
	t.Cleanup(func() { end(); radioDucks = previous })
	return p, h, end
}

func radioLevel(h *duckHouse, output string) int { _, level := h.attention(output); return level }

// settleConversation ends conversations the way the bridge does without Spotify.
func settleConversation(room string) {
	attentionFor(room).nativeReconcile("http://127.0.0.1:1", "", false)
}

func TestConversationDucksRadioInItsRoomAndGivesItItsOwnLevelBack(t *testing.T) {
	_, h, _ := radioDuckFixture(t, "p3", "r0")
	talk := beginDuck(t, "r0", testConversationA)
	if talk.first.Ducked {
		t.Fatal("claimed ducked before the radio was turned down")
	}
	eventually(t, "radio ducked", func() bool { return radioLevel(h, "101") == 0 })
	eventually(t, "answer says radio ducked", func() bool {
		s := talk.state()
		return s.Active && s.Ducked && s.Source == "radio"
	})
	talk.release()
	if s := talk.state(); s.Outcome == "released" {
		t.Fatal("claimed restored while the radio was still down")
	}
	settleConversation("r0")
	eventually(t, "radio restored", func() bool {
		return radioLevel(h, "101") == 35 && talk.state().Outcome == "released" && !talk.state().Ducked
	})
}

func TestRadioInAnotherRoomIsNotDucked(t *testing.T) {
	_, h, _ := radioDuckFixture(t, "p3", "r7")
	talk := beginDuck(t, "r0", testConversationA)
	time.Sleep(700 * time.Millisecond)
	if actions, level := h.attention("107"); len(actions) != 0 || level != 20 {
		t.Fatalf("kitchen conversation touched Freja's radio: %v %d", actions, level)
	}
	if s := talk.state(); s.Ducked || !s.Active {
		t.Fatalf("answer without music in the room: %+v", s)
	}
}

func TestRadioVolumeChosenDuringAConversationIsTheLevelAfterwards(t *testing.T) {
	p, h, _ := radioDuckFixture(t, "p3", "r0")
	talk := beginDuck(t, "r0", testConversationA)
	eventually(t, "radio ducked", func() bool { return radioLevel(h, "101") == 0 })
	level := 22
	if _, err := p.execute(context.Background(), radioCommand{ActionID: "volume", Action: "volume", VolumePercent: &level}); err != nil {
		t.Fatal(err)
	}
	if err := radioStart(t, p, "other", "p1", "r0", nil); err != nil { // a new station during the conversation
		t.Fatal(err)
	}
	if got := radioLevel(h, "101"); got != 0 {
		t.Fatalf("radio came up to %d during the conversation", got)
	}
	talk.release()
	settleConversation("r0")
	eventually(t, "radio at the chosen level", func() bool { return radioLevel(h, "101") == 22 })
}

// The assistant dies without a release: the lease ends by itself.
func TestRadioComesBackWhenTheConversationIsAbandoned(t *testing.T) {
	_, h, _ := radioDuckFixture(t, "p3", "r0")
	talk := beginDuck(t, "r0", testConversationA)
	eventually(t, "radio ducked", func() bool { return radioLevel(h, "101") == 0 })
	a := attentionFor("r0")
	a.mu.Lock()
	a.deadline = time.Now().Add(-time.Millisecond)
	a.mu.Unlock()
	eventually(t, "radio restored", func() bool { return radioLevel(h, "101") == 35 })
	settleConversation("r0")
	eventually(t, "released", func() bool { return talk.state().Outcome == "released" })
}

// Speakers restarts mid-conversation. OwnTone has restored the radio itself; the
// new manager retires the old lease and can duck the next conversation.
func TestRadioDuckSurvivesASpeakersRestart(t *testing.T) {
	p, h, end := radioDuckFixture(t, "p3", "r0")
	beginDuck(t, "r0", testConversationA)
	eventually(t, "radio ducked", func() bool { return radioLevel(h, "101") == 0 })
	end()

	restarted := &radioDuck{}
	restarted.att.loadCustody(filepath.Join(dataDir, "radio", "attention-custody.json"), "radio")
	if !restarted.att.custodyBlocked() {
		t.Fatal("the open lease was not in the journal")
	}
	h.expire("101")
	mgr.runtimes["r0"].att = attention{}
	if !restarted.step(p, time.Now()) || restarted.att.custodyBlocked() {
		t.Fatal("the old lease was not retired")
	}
	if got := radioLevel(h, "101"); got != 35 {
		t.Fatalf("radio level after the restart: %d", got)
	}
}
