package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A room can change hands, or the client can time out, while the previous
// command holds the player. A new track in the same room is still a valid skip.
func TestQueuedRoomSkip(t *testing.T) {
	for _, tc := range []struct {
		change string
		want   int
	}{
		{"cancel", 0}, {"stopped", 0}, {"moved", 0}, {"new session", 0}, {"new track", 1},
	} {
		t.Run(tc.change, func(t *testing.T) {
			f := newControlFixture(t)
			f.bindingRoom = "r7"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequest(http.MethodPost, "/api/room-control", strings.NewReader(`{"room_id":"r7","action":"previous"}`)).WithContext(ctx)
			rec := httptest.NewRecorder()
			ready := make(chan struct{})
			roomControlOrder.mu.Lock()
			before := roomControlOrder.gen.Load()
			go func() { defer close(ready); roomControlHandler(rec, req) }()
			deadline := time.Now().Add(time.Second)
			for roomControlOrder.gen.Load() == before && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			queued := roomControlOrder.gen.Load() != before
			f.mu.Lock()
			switch tc.change {
			case "cancel":
				cancel()
			case "stopped":
				f.engineStopped = true
			case "moved":
				f.selected = map[string]bool{"106": true}
			case "new session":
				f.registry = "other"
			case "new track":
				f.track = "spotify:track:changed"
			}
			f.mu.Unlock()
			roomControlOrder.mu.Unlock()
			<-ready
			if !queued {
				t.Fatal("request did not reach the queue")
			}
			if got := len(f.sent()); got != tc.want || (rec.Code == http.StatusOK) != (tc.want == 1) {
				t.Fatalf("sent %d player requests, want %d (HTTP %d)", got, tc.want, rec.Code)
			}
		})
	}
}

func TestRoomSkipFailureTrace(t *testing.T) {
	const attempt = "aacceeff112233445566778899001122"
	for _, tc := range []struct {
		header, reason string
		status         int
	}{
		{attempt, "no_session", http.StatusNoContent},
		{"invalid-private", "timeout", 0},
		{"", "status_unavailable", http.StatusInternalServerError},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			newControlFixture(t)
			original := http.DefaultTransport
			var lines strings.Builder
			prev := log.Writer()
			log.SetOutput(&lines)
			t.Cleanup(func() { log.SetOutput(prev) })
			sent := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/player/next" {
					sent++
					if tc.status == 0 {
						return nil, context.DeadlineExceeded
					}
				} else if r.URL.Path != "/status" || tc.reason != "status_unavailable" {
					return original.RoundTrip(r)
				}
				return &http.Response{StatusCode: tc.status, Body: http.NoBody}, nil
			})
			req := httptest.NewRequest(http.MethodPost, "/api/room-control", strings.NewReader(`{"room_id":"r7","action":"next"}`))
			req.Header.Set("X-Podconnect-Attempt", tc.header)
			rec := httptest.NewRecorder()
			roomControlHandler(rec, req)
			out := lines.String()
			n := 1
			if tc.reason == "status_unavailable" {
				n = 0
			}
			if sent != n || rec.Code < 400 || strings.Count(out, "room_control event=failed") != 1 ||
				!strings.Contains(out, "action=next") || !strings.Contains(out, "reason="+tc.reason) ||
				(tc.header == attempt) != strings.Contains(out, attempt) || strings.Contains(out, "invalid-private") || strings.Contains(out, "r7") || strings.Contains(out, "localhost") {
				t.Fatalf("sent=%d status=%d invalid or missing diagnostic %q", sent, rec.Code, out)
			}
		})
	}
}

// A preceding command can finish between the two preflight reads, before
// the skip even tries the mutex. The earlier account snapshot is then stale.
func TestRoomSkipChangeDuringPreflight(t *testing.T) {
	f := newControlFixture(t)
	old := http.DefaultTransport
	first := true
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if first && r.URL.Path == "/api/outputs" {
			first = false
			f.mu.Lock()
			f.engineStopped = true
			f.mu.Unlock()
			roomControlOrder.gen.Add(1)
		}
		return old.RoundTrip(r)
	})
	code, _ := roomControl(t, `{"room_id":"r7","action":"next"}`)
	if code == http.StatusOK || len(f.sent()) != 0 {
		t.Fatal("skip used the previous session after a concurrent command")
	}
}
