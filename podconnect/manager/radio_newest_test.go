package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// slowStation starts a station that never begins to play and returns once it waits for sound.
func slowStation(t *testing.T, p *radioPlayer, fake *fakeRadioPlayer, station, target string) chan error {
	t.Helper()
	fake.mu.Lock()
	fake.neverPlay = true
	fake.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := p.execute(context.Background(), radioCommand{ActionID: "slow", Action: "start", StationID: station, TargetID: target})
		done <- err
	}()
	eventually(t, "the station is queued", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.queue) == 1
	})
	fake.mu.Lock()
	fake.neverPlay = false
	fake.mu.Unlock()
	return done
}

func TestANewStationTakesOverAtOnce(t *testing.T) {
	p, fake, _ := newTestRadio(t)
	first := slowStation(t, p, fake, "p3", "r7")
	if !slices.Contains(p.snapshot().Actions, "start") {
		t.Fatal("another station is not offered while the first one starts")
	}
	if slices.Contains(p.snapshot().Actions, "stop") { // PodVoice throws such an answer away: nothing plays yet
		t.Fatal("stop is offered before the radio plays")
	}
	pressed := time.Now()
	if err := radioStart(t, p, "new", "p1", "r7", nil); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(pressed); took > time.Second {
		t.Fatalf("the new station waited %v for the old one", took)
	}
	if err := <-first; err != nil {
		t.Fatalf("a replaced station is not a failure: %v", err)
	}
	s := p.snapshot()
	if s.State != "playing" || s.StationID != "p1" || s.TargetID != "r7" || fake.queue[0] != radioStreamURLs["p1"] {
		t.Fatalf("not on the newest station: %+v %v", s, fake.queue)
	}
	if result := p.results["slow"]; result.Outcome != "preempted" || !result.Terminal {
		t.Fatalf("the replaced start reads %+v", result)
	}
}

func TestOnlyTheNewestOfSeveralWaitingStationsStarts(t *testing.T) {
	p, fake, _ := newTestRadio(t)
	first := slowStation(t, p, fake, "p3", "r7")
	second := make(chan error, 1)
	go func() {
		_, err := p.execute(context.Background(), radioCommand{ActionID: "second", Action: "start", StationID: "p1", TargetID: "r7"})
		second <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := radioStart(t, p, "third", "p8-jazz", "r0", nil); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if s := p.snapshot(); s.StationID != "p8-jazz" || s.TargetID != "r0" || !slices.Equal(fake.selected, []string{"101"}) {
		t.Fatalf("the newest choice does not play: %+v %v", s, fake.selected)
	}
}

func TestStopDuringARadioStartStopsIt(t *testing.T) {
	for _, path := range []string{"radio", "room"} {
		t.Run(path, func(t *testing.T) {
			setupAttentionRoom(t)
			p, fake, _ := newTestRadio(t)
			first := slowStation(t, p, fake, "p3", "r0")
			pressed := time.Now()
			if path == "radio" {
				if _, err := p.execute(context.Background(), radioCommand{ActionID: "stop", Action: "stop"}); err != nil {
					t.Fatal(err)
				}
			} else if w := callAttention(roomControlHandler, http.MethodPost, "/api/room-control", `{"room_id":"r0","action":"pause"}`, nil); w.Code != http.StatusOK {
				t.Fatalf("pause during the start: %d %s", w.Code, w.Body.String())
			}
			if took := time.Since(pressed); took > time.Second {
				t.Fatalf("stop waited %v", took)
			}
			if err := <-first; err != nil {
				t.Fatal(err)
			}
			if s := p.snapshot(); s.State != "stopped" || len(fake.selected) != 0 || len(fake.queue) != 0 {
				t.Fatalf("the station still holds the speaker: %+v %v", s, fake.selected)
			}
		})
	}
}

// Spotify is chosen in a room while the radio's first station there still starts: Spotify is the newer choice.
func TestSpotifyWithdrawsAStationThatStillStarts(t *testing.T) {
	p, fake, _ := newTestRadio(t)
	first := slowStation(t, p, fake, "p3", "r0")
	spotifyTakesOver(func(http.ResponseWriter, *http.Request) {})(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/api/room-switch?room=r0", nil))
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if s := p.snapshot(); s.State == "playing" || len(fake.selected) != 0 || len(fake.queue) != 0 {
		t.Fatalf("the station still takes the speaker: %s %v %v", s.State, fake.selected, fake.queue)
	}
}
