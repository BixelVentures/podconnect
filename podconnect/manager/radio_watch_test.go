package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// The radio's own player is busy for a moment (one read without an answer) while the station plays on.
func TestOneUnansweredReadDoesNotStopTheRadio(t *testing.T) {
	p, fake, _ := newTestRadio(t)
	var busy atomic.Bool
	answer := fake.handler(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if busy.Load() && r.Method == http.MethodGet {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		answer.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	p.base = server.URL
	if err := radioStart(t, p, "a1", "p3", "r7", nil); err != nil {
		t.Fatal(err)
	}
	for range 5 { // busy now and then, never for long
		busy.Store(true)
		p.watch(context.Background())
		busy.Store(false)
		p.watch(context.Background())
	}
	if s := p.snapshot(); s.State != "playing" || len(fake.selected) != 1 {
		t.Fatalf("the radio was stopped: %s, speakers %v", s.State, fake.selected)
	}

	// A player that says it does not play has ended; so has one that never answers again.
	fake.mu.Lock()
	fake.state = "stop"
	fake.mu.Unlock()
	p.watch(context.Background())
	if s := p.snapshot(); s.State != "stopped" {
		t.Fatalf("an ended station is still %s", s.State)
	}
	if err := radioStart(t, p, "a2", "p3", "r7", nil); err != nil {
		t.Fatal(err)
	}
	busy.Store(true)
	for range radioUnansweredMax {
		p.watch(context.Background())
	}
	if s := p.snapshot(); s.State != "stopped" {
		t.Fatalf("a dead player is still %s", s.State)
	}
}

// The radio's own player process dies in the middle of a station. The next one knows no speakers for a moment.
func TestTheStationGoesOnAfterTheRadioPlayerCrashed(t *testing.T) {
	stop := func(p *radioPlayer) error {
		_, err := p.execute(context.Background(), radioCommand{ActionID: "stop", Action: "stop"})
		return err
	}
	for name, tc := range map[string]struct {
		died, plays bool
		meanwhile   func(*radioPlayer) error
	}{
		"the player died":                      {true, true, nil},
		"the speaker was taken, nothing died":  {false, false, nil},
		"the family stopped the radio instead": {true, false, stop},
	} {
		t.Run(name, func(t *testing.T) {
			p, fake, _ := newTestRadio(t)
			if err := radioStart(t, p, "a1", "p3", "r7", nil); err != nil {
				t.Fatal(err)
			}
			crash := func() {
				if tc.died {
					radioPlayerDies(t, p)
				}
				fake.mu.Lock()
				fake.state, fake.selected, fake.queue, fake.undiscovered = "stop", nil, nil, tc.died
				fake.mu.Unlock()
			}
			crash()
			if tc.meanwhile != nil {
				if err := tc.meanwhile(p); err != nil {
					t.Fatal(err)
				}
			}
			p.watch(context.Background())
			fake.mu.Lock()
			fake.undiscovered = false
			fake.mu.Unlock()
			p.watch(context.Background())
			s := p.snapshot()
			if (s.State == "playing") != tc.plays || (fake.state == "play") != tc.plays {
				t.Fatalf("radio is %s, its player %s", s.State, fake.state)
			}
			if !tc.plays {
				return
			}
			if s.StationID != "p3" || s.TargetID != "r7" || !slices.Equal(fake.selected, []string{"107"}) {
				t.Fatalf("not the same station in the same room: %+v %v", s, fake.selected)
			}
			crash() // again at once: it is not started over and over
			fake.mu.Lock()
			fake.undiscovered = false
			fake.mu.Unlock()
			p.watch(context.Background())
			if s := p.snapshot(); s.State != "stopped" || fake.state != "stop" {
				t.Fatalf("after a second crash the radio is %s, its player %s", s.State, fake.state)
			}
		})
	}
}

// radioPlayerDies runs the real process owner around a player that exits at once.
func radioPlayerDies(t *testing.T, p *radioPlayer) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "owntone"), []byte("#!/bin/sh\necho >> "+bin+"/ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	p.cfg.Root = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); _ = p.runProcess(ctx) }()
	eventually(t, "the player ran", func() bool { _, err := os.Stat(filepath.Join(bin, "ran")); return err == nil })
	time.Sleep(100 * time.Millisecond) // it exits by itself; runProcess waits 2 s before the next
	cancel()
	<-ended
}
