package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// /api/play resumes the one engine in the addressed room, once: a failed
// command is never retried (its effect may already have reached the player).
func TestTransportRoomsReportsFailureWithoutRetry(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		f := newControlFixture(t)
		f.enginePaused, f.bindingRoom, f.ownTone = true, "r7", "stop"
		f.engineRefuse["resume"] = refuse
		response := httptest.NewRecorder()
		transportRooms(response, []*Room{roomByID("r7")}, "resume")
		want := http.StatusOK
		if refuse {
			want = http.StatusBadGateway
		}
		if response.Code != want {
			t.Fatalf("refuse=%t: HTTP %d want %d: %s", refuse, response.Code, want, response.Body.String())
		}
		if got := f.sent(); countWrites(got, "/player/resume") != 1 {
			t.Fatalf("refuse=%t: resume executed %d times: %q", refuse, countWrites(got, "/player/resume"), got)
		}
		if refuse && !strings.Contains(response.Body.String(), `"ok":false`) {
			t.Fatal(response.Body.String())
		}
	}
}

// /api/play without a room resumes in the engine's own room, never in every room.
func TestPlayWithoutARoomResumesOnlyInTheEnginesRoom(t *testing.T) {
	f := newControlFixture(t)
	f.bindingRoom = "r7"
	rooms := resumeTargetRooms(httptest.NewRequest(http.MethodPost, "/api/play", nil))
	if len(rooms) != 1 || rooms[0].ID != "r7" {
		t.Fatalf("resume targets %v", rooms)
	}
}

func TestTransportRoomsMissingRoom(t *testing.T) {
	response := httptest.NewRecorder()
	transportRooms(response, nil, "resume")
	if response.Code != http.StatusNotFound {
		t.Fatalf("HTTP %d", response.Code)
	}
}

func TestStopSilencesAirPlayWhenSpotifyUnavailable(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer backend.Close()
	calls := 0
	airplay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPut || r.URL.Path != "/api/player/pause" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer airplay.Close()
	response := httptest.NewRecorder()
	transportRooms(response, []*Room{{ID: "kitchen", Librespot: backend.URL, OwnTone: airplay.URL}}, "pause")
	if response.Code != http.StatusBadGateway || calls != 1 {
		t.Fatalf("HTTP %d; AirPlay calls=%d", response.Code, calls)
	}
}

// A resume whose room output cannot be selected sends nothing to the engine.
func TestTransportRoomsConnectionFailure(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.bindingRoom, f.ownTone, f.selectRefused = true, "r7", "stop", true
	response := httptest.NewRecorder()
	transportRooms(response, []*Room{roomByID("r0")}, "resume")
	if response.Code != http.StatusBadGateway || countWrites(f.sent(), "/player/resume") != 0 {
		t.Fatalf("HTTP %d sent %q", response.Code, f.sent())
	}
}

func TestStopReportsAirPlayFailure(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer backend.Close()
	airplay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer airplay.Close()
	response := httptest.NewRecorder()
	transportRooms(response, []*Room{{ID: "kitchen", Librespot: backend.URL, OwnTone: airplay.URL}}, "pause")
	if response.Code != http.StatusBadGateway {
		t.Fatalf("HTTP %d", response.Code)
	}
}
