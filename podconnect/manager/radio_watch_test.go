package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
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
