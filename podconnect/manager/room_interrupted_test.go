package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Retiring the old writer is still mandatory. No command goes to either player.
func TestPausedRouteLostInterruptsOnlyTheMatchingReplacement(t *testing.T) {
	for _, tc := range []string{"claim", "command during capture", "resume during capture", "changed after offer", "new", "wrong login", "same incarnation", "other output", "missing output", "changed registry", "position", "unpaused", "expired", "new command", "new content", "failed retirement", "superseded", "other room"} {
		t.Run(tc, func(t *testing.T) {
			f := newControlFixture(t)
			rooms := loadRooms()
			aliases, _ := aliasEntriesForRooms(rooms, connectAliasesForRooms(rooms))
			binding := aliasBinding{RoomID: "r0", Ready: true, Incarnation: "old", Registry: aliasRegistryHash(aliases)}
			original := http.DefaultTransport
			f.selected = map[string]bool{"101": true}
			paused := true
			track := map[string]any{"name": "song", "uri": "spotify:track:1234567890123456789012", "position": 12345, "duration": 76543, "artist_names": []string{"artist"}}
			if tc == "position" {
				track["position"] = 76543
			}
			if tc == "unpaused" {
				paused = false
			}
			account := "own"
			stopped := false
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/outputs" && !stopped {
					switch tc {
					case "command during capture":
						noteUserCommand("r0")
					case "resume during capture":
						paused = false
					}
					w := httptest.NewRecorder()
					w.WriteString(`{"outputs":[{"id":"101","name":"kitchen","type":"AirPlay 2","volume":8,"selected":true,"emission":"route_lost"}]}`)
					return w.Result(), nil
				}
				if r.URL.Path != "/status" {
					return original.RoundTrip(r)
				}
				w := httptest.NewRecorder()
				json.NewEncoder(w).Encode(map[string]any{"username": account, "alias_binding": binding, "selected_alias_id": 1, "paused": paused, "stopped": stopped, "track": track})
				return w.Result(), nil
			})
			old, hook := mgr, replaceEnginesHook
			mgr = newRoomManager(store)
			rt := &roomRuntime{room: primaryRoom(), stop: make(chan struct{})}
			mgr.runtimes["r0"] = rt
			t.Cleanup(func() { close(rt.stop); mgr = old; replaceEnginesHook = hook })
			rt.live.refreshStatus(glSource{}, rt.room.Librespot)
			rt.live.contextURI = "spotify:album:abcdefghijklmnopqrstuv"
			replaceEnginesHook = func(_ *roomRuntime, pair bool) bool {
				if pair {
					t.Error("unexpected pair restart")
				}
				return tc != "failed retirement"
			}
			if tc == "superseded" {
				rt.nativeHealing = true
			}
			a := productionWatchdogActions(rt)
			retired := a.retire(watchdogObservation{Active: true, Known: true, Selected: true, OutputID: "101", Emission: routeLost})
			for deadline := time.Now().Add(time.Second); ; {
				rt.mu.Lock()
				busy := rt.nativeHealing
				rt.mu.Unlock()
				if !busy || tc == "superseded" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("replacement stuck")
				}
				time.Sleep(time.Millisecond)
			}
			if tc == "command during capture" || tc == "resume during capture" || tc == "unpaused" {
				if retired {
					t.Fatal("newer command or active playback must prevent retirement")
				}
				return
			}
			if tc != "same incarnation" {
				binding.Incarnation = "new"
			}
			paused, stopped = false, true
			track = nil
			switch tc {
			case "wrong login":
				account = "other"
			case "other output":
				f.selected["107"] = true
			case "missing output":
				f.selected["101"] = false
			case "changed registry":
				binding.Registry = "another"
			case "other room":
				binding.RoomID = "r6"
			case "expired":
				rt.mu.Lock()
				if rt.interrupted != nil {
					rt.interrupted.expires = time.Now().Add(-time.Second)
				}
				rt.mu.Unlock()
			case "new command":
				noteUserCommand("r0")
			case "new content":
				rt.live.applyEvent("playing", nil)
			}
			rt.live.refreshStatus(glSource{}, rt.room.Librespot)
			read := func() []roomInfo { return roomRows(httptest.NewRequest("GET", "/api/rooms", nil), false) }
			rows := read()
			if len(rows) != 3 || rows[0].State != "idle" || rows[0].Source != "" || rows[0].Track != nil || rows[1].Interrupted != nil || rows[2].Interrupted != nil || len(f.sent()) != 0 {
				t.Fatal("unexpected playback, writes or projection")
			}
			hint := rows[0].Interrupted
			if tc != "new" && tc != "claim" && tc != "changed after offer" {
				if hint != nil {
					t.Fatal("leaked stale hint")
				}
				return
			}
			if hint == nil || !regexp.MustCompile("^[a-f0-9]{32}$").MatchString(hint.ID) || hint.Incarnation != "new" || hint.Registry != binding.Registry || hint.AccountSHA256 != canonicalUsernameDigest("own") || hint.Track.Title != "song" || hint.Track.PositionMS != 12345 || hint.Track.URI != "spotify:track:1234567890123456789012" {
				t.Fatal("missing or incorrect interruption")
			}
			if next := read()[0].Interrupted; next == nil || next.ID != hint.ID {
				t.Fatal("unstable offer")
			}
			want := roomsRevision(rows)
			claim := func(id, room string) int {
				body, _ := json.Marshal(roomControlRequest{RoomID: room, Action: "claim_interruption", InterruptionID: id})
				w := httptest.NewRecorder()
				roomControlHandler(w, httptest.NewRequest("POST", "/api/room-control", strings.NewReader(string(body))))
				return w.Code
			}
			if tc == "claim" {
				if claim(strings.Repeat("a", 32), "r0") != 409 || claim(hint.ID, "r6") != 409 {
					t.Fatal("wrong scope accepted")
				}
				wake := roomsChanged.wait()
				gen := userCommandGen("r0")
				results := make(chan int, 2)
				for range 2 {
					go func() { results <- claim(hint.ID, "r0") }()
				}
				got := map[int]int{}
				got[<-results]++
				got[<-results]++
				if got[200] != 1 || got[409] != 1 || claim(hint.ID, "r0") != 409 || !sourceStopped(wake) || gen != userCommandGen("r0") || len(f.sent()) != 0 {
					t.Fatal("claim must only consume once", got)
				}
			} else if tc == "changed after offer" {
				account = "other"
				if claim(hint.ID, "r0") != 409 {
					t.Fatal("claim did not re-read")
				}
				account = "own"
			} else {
				wake := roomsChanged.wait()
				noteUserCommand("r0")
				if !sourceStopped(wake) {
					t.Fatal("interruption cancellation must wake rooms poll")
				}
			}
			if next := read(); next[0].Interrupted != nil || roomsRevision(next) == want {
				t.Fatal("command did not retire interruption")
			}
		})
	}
}
