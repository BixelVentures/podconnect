package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRoomQueueAppend(t *testing.T) {
	const track = "spotify:track:BBBBBBBBBBBBBBBBBBBBBB"
	for _, name := range []string{"accepted", "empty", "legacy", "stale", "album", "mixed", "missing_proof", "old_revision", "duplicate_header", "autoplay", "foreign_route"} {
		t.Run(name, func(t *testing.T) {
			f := newRoomQueueFixture(t)
			f.AppendURI = track
			f.AppendFault = name
			f.PrepareOccurrence = "af1b4851a2db986692988c55"
			q := url.Values{"account_user_id": {f.Scope.Account}, "target_id": {f.Scope.Target}, "room_id": {f.Scope.Room}, "homepod_id": {f.Scope.Homepod}}
			req := httptest.NewRequest("GET", "/api/room-queue/state?"+q.Encode(), nil)
			if name != "legacy" {
				req.Header.Add("X-PodConnect-Queue-Edit", "1")
			}
			if name == "duplicate_header" {
				req.Header.Add("X-PodConnect-Queue-Edit", "1")
			}
			if name == "autoplay" {
				req.Header.Add(roomQueueAutoplayHeader, "1")
			}
			r := httptest.NewRecorder()
			roomQueueStateHandler(r, req)
			opted := name != "legacy" && name != "duplicate_header" && name != "autoplay"
			if r.Code != 200 || strings.Contains(r.Body.String(), "enqueue_track") != opted || len(f.Writes) != 0 {
				t.Fatal(r.Body.String())
			}
			if name == "empty" && strings.Contains(r.Body.String(), "play_queue_occurrence") {
				t.Fatal("empty jump offered")
			}
			selection := map[string]any{"observation_id": strings.Repeat("a", 32), "session_id": "session", "queue_revision": 7, "track_uri": track}
			switch name {
			case "stale":
				selection["queue_revision"] = 6
			case "album":
				selection["track_uri"] = strings.Replace(track, "track:", "album:", 1)
			case "mixed":
				selection["occurrence_id"] = strings.Repeat("1", 24)
			case "foreign_route":
				f.ForeignC = true
			}
			body, _ := json.Marshal(map[string]any{"scope": f.Scope, "native": f.Owner, "route": f.Route, "queue": selection})
			stage := func() *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				roomQueuePrepareHandler(w, httptest.NewRequest("POST", "/api/room-queue/prepare", bytes.NewReader(body)))
				return w
			}
			w := stage()
			if !opted || name == "stale" || name == "album" || name == "mixed" {
				if w.Code < 400 || len(f.Writes) != 0 {
					t.Fatal(w.Code, f.Writes)
				}
				return
			}
			if name == "foreign_route" {
				if w.Code != 409 || roomQueueCommit(t).Code != 409 {
					t.Fatal("foreign route committed")
				}
				return
			}
			if w.Code != 200 || !strings.Contains(w.Body.String(), track) || strings.Contains(w.Body.String(), "occurrence_id") || stage().Code != 409 {
				t.Fatal(w.Code, w.Body.String())
			}
			commit := roomQueueCommit(t)
			want := "unknown"
			if name == "accepted" || name == "empty" {
				want = "accepted"
			}
			if !strings.Contains(commit.Body.String(), `"outcome":"`+want+`"`) || roomQueueCommit(t).Code != 409 || len(f.Writes) != 3 || f.AutoplayPrepares[0] || f.Claim.Proof.OutputVolume != 27 {
				t.Fatal(commit.Body.String(), f.Writes)
			}
		})
	}
}
