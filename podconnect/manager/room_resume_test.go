package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Native may log in before the replacement OwnTone listens or discovers
// the target. An alias POST at that point can be rejected permanently.
func TestEngineResetWaitsForRoomOutput(t *testing.T) {
	for _, scenario := range []string{"delayed", "missing", "paused"} {
		t.Run(scenario, func(t *testing.T) {
			fastResume(t)
			if scenario == "missing" {
				resumeEngineReadyWait = 100 * time.Millisecond
			}
			var reads atomic.Int32
			engine := &fakeFreshEngine{bindingRoom: "r6"}
			native := engine.handler(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && reads.Load() < 3 {
					t.Errorf("early write: %s", r.URL.Path)
					w.WriteHeader(http.StatusConflict)
					return
				}
				native.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)
			primary, outputs := resetRooms(t, server.URL)
			renderer := outputs.handler()
			ot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/api/outputs" {
					n := reads.Add(1)
					if n == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					if n == 2 || scenario == "missing" {
						fmt.Fprint(w, `{"outputs":[{"id":"106","type":"AirPlay 2"}]}`)
						return
					}
				}
				renderer.ServeHTTP(w, r)
			}))
			t.Cleanup(ot.Close)
			primary.OwnTone = ot.URL
			got, why := resumePlaybackAfterReset(primary, healSnap(), func() (bool, string) {
				if scenario == "paused" && reads.Load() > 0 {
					return false, "user_command"
				}
				return true, ""
			})
			engine.mu.Lock()
			defer engine.mu.Unlock()
			outputs.mu.Lock()
			defer outputs.mu.Unlock()
			if scenario == "delayed" {
				if got != recoveryResumed || len(engine.aliases) != 1 || engine.aliases[0] != "r0" ||
					len(engine.plays) != 1 || len(engine.seeks) != 1 || engine.stops != 0 {
					t.Fatalf("want one resume after discovery, got %s %s", got, why)
				}
				return
			}
			want := "output_not_ready"
			if scenario == "paused" {
				want = "user_command"
			}
			if got != recoveryStopped || why != want || len(outputs.effects)+len(engine.aliases)+
				len(engine.plays)+len(engine.seeks)+engine.stops != 0 {
				t.Fatalf("want no writes and %s, got %s %s", want, got, why)
			}
		})
	}
}
