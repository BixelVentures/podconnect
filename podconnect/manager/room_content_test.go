package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func contentStateFixture(t *testing.T) (*nativeRoomContentControls, *roomContentBinding) {
	t.Helper()
	primary, runtime, rooms, scope := contentBindingFixture(t)
	binding, ok := roomContentBindingFor(primary, runtime, rooms, scope)
	if !ok {
		t.Fatal("binding unavailable")
	}
	state := &nativeRoomContentControls{
		Schema: "podconnect.native_room_content_controls.v1", Ready: true, Scope: scope,
		Actions:  []string{"play_track", "play_context"},
		Offer:    roomContentOffer{"podconnect.room_content_offer.v1", strings.Repeat("b", 32), strings.Repeat("c", 64), strings.Repeat("d", 32), roomContentPolicy, 35, 5000},
		Registry: binding.Registry, InputDigest: binding.PipeDigest, OutputURL: binding.OutputURL,
	}
	oldBinding, oldRPC := roomContentBindingNow, roomContentRPC
	t.Cleanup(func() { roomContentBindingNow, roomContentRPC = oldBinding, oldRPC })
	roomContentBindingNow = func(s roomTransportScope) (roomContentBinding, bool) { return binding, s == scope }
	roomContentRPC = func(ctx context.Context, base, method, path string, body []byte) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if base != binding.NativeURL || method != http.MethodGet || !strings.HasPrefix(path, "/player/room_content/controls?") || body != nil {
			t.Fatalf("unexpected effect/client path %s %s %s", base, method, path)
		}
		return json.Marshal(state)
	}
	return state, &binding
}

func TestContentStateUsesActualIdleEngineDestinationWithoutProviderDeviceInference(t *testing.T) {
	state, binding := contentStateFixture(t)
	q := url.Values{"account_user_id": {binding.Scope.Account}, "target_id": {binding.Scope.Target}, "room_id": {binding.Scope.Room}, "homepod_id": {binding.Scope.Homepod}}
	w := httptest.NewRecorder()
	roomContentStateHandler(w, httptest.NewRequest("GET", "/api/room-content/state?"+q.Encode(), nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got map[string]json.RawMessage
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 5 {
		t.Fatal("public state shape", w.Body.String())
	}
	for _, private := range []string{"alias_registry", "input_path_digest", "own_tone_url", "session_id", "name", "volume_percent"} {
		if _, ok := got[private]; ok {
			t.Fatal("invented/private field exposed", private)
		}
	}
	if !strings.Contains(w.Body.String(), state.Offer.ID) {
		t.Fatal("actual native offer lost")
	}
}

func TestContentStateRejectsMixedOwnerConfigurationAndUnavailableSchemas(t *testing.T) {
	for name, mutate := range map[string]func(*nativeRoomContentControls){
		"foreign account":   func(s *nativeRoomContentControls) { s.Scope.Account = "other" },
		"other room":        func(s *nativeRoomContentControls) { s.Scope.Room = "r0" },
		"stale registry":    func(s *nativeRoomContentControls) { s.Registry = strings.Repeat("e", 64) },
		"foreign pipe":      func(s *nativeRoomContentControls) { s.InputDigest = strings.Repeat("e", 64) },
		"different C owner": func(s *nativeRoomContentControls) { s.OutputURL = "http://127.0.0.1:3690" },
		"old schema":        func(s *nativeRoomContentControls) { s.Schema = "podconnect.native_room_content_controls.v0" },
		"wrong policy":      func(s *nativeRoomContentControls) { s.Offer.Policy = strings.Repeat("e", 64) },
		"not ready":         func(s *nativeRoomContentControls) { s.Ready = false },
		"duplicate actions": func(s *nativeRoomContentControls) { s.Actions = []string{"play_track", "play_track"} },
		"other action":      func(s *nativeRoomContentControls) { s.Actions = []string{"resume"} },
	} {
		t.Run(name, func(t *testing.T) {
			state, binding := contentStateFixture(t)
			mutate(state)
			if _, _, err := readRoomContent(context.Background(), binding.Scope); err == nil {
				t.Fatal("mixed/unavailable native owner admitted")
			}
		})
	}
	t.Run("configuration changes while read awaits", func(t *testing.T) {
		state, binding := contentStateFixture(t)
		roomContentRPC = func(context.Context, string, string, string, []byte) ([]byte, error) {
			roomContentBindingNow = func(roomTransportScope) (roomContentBinding, bool) { return roomContentBinding{}, false }
			return json.Marshal(state)
		}
		if _, _, err := readRoomContent(context.Background(), binding.Scope); err == nil {
			t.Fatal("replaced runtime/configuration admitted")
		}
	})
	t.Run("closed native shape", func(t *testing.T) {
		state, binding := contentStateFixture(t)
		roomContentRPC = func(context.Context, string, string, string, []byte) ([]byte, error) {
			raw, _ := json.Marshal(state)
			return []byte(fmt.Sprintf("%s,\"authorized\":true}", raw[:len(raw)-1])), nil
		}
		if _, _, err := readRoomContent(context.Background(), binding.Scope); err == nil {
			t.Fatal("extra asserted authority accepted")
		}
	})
}

func TestContentStateFailureStagesPreserveReadOnlyContractAndPrivateData(t *testing.T) {
	for _, stage := range []string{"configured_binding", "native_read", "closed_schema", "native_not_ready", "scope_binding", "offer_policy", "actions", "configuration_changed", "offer_expired", ""} {
		t.Run(stage, func(t *testing.T) {
			state, binding := contentStateFixture(t)
			var lines bytes.Buffer
			writer, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
			log.SetOutput(&lines)
			log.SetFlags(0)
			log.SetPrefix("")
			t.Cleanup(func() { log.SetOutput(writer); log.SetFlags(flags); log.SetPrefix(prefix) })
			originalRead := roomContentRPC
			reads := 0
			roomContentRPC = func(ctx context.Context, base, method, path string, body []byte) ([]byte, error) {
				reads++
				raw, err := originalRead(ctx, base, method, path, body)
				switch stage {
				case "native_read":
					return nil, fmt.Errorf("private-native-error-with-account-and-content")
				case "closed_schema":
					return []byte(`{"private-native-body-with-content":true}`), nil
				case "configuration_changed":
					roomContentBindingNow = func(roomTransportScope) (roomContentBinding, bool) { return roomContentBinding{}, false }
				case "offer_expired":
					time.Sleep(5 * time.Millisecond)
				}
				return raw, err
			}
			switch stage {
			case "configured_binding":
				roomContentBindingNow = func(roomTransportScope) (roomContentBinding, bool) { return roomContentBinding{}, false }
			case "native_not_ready":
				state.Ready = false
			case "scope_binding":
				state.Scope.Account = "private-foreign-account"
			case "offer_policy":
				state.Offer.Policy = "private-foreign-policy"
			case "actions":
				state.Actions = []string{"private-invalid-action"}
			case "offer_expired":
				state.Offer.Expires = 1
			}
			q := url.Values{"account_user_id": {binding.Scope.Account}, "target_id": {binding.Scope.Target}, "room_id": {binding.Scope.Room}, "homepod_id": {binding.Scope.Homepod}}
			w := httptest.NewRecorder()
			roomContentStateHandler(w, httptest.NewRequest("GET", "/api/room-content/state?"+q.Encode(), nil))
			if stage == "" {
				if w.Code != 200 || lines.Len() != 0 {
					t.Fatal("valid idle read changed or logged", w.Code, lines.String())
				}
			} else {
				if w.Code != 409 || w.Body.String() != "content unavailable\n" {
					t.Fatal("failure response changed", w.Code, w.Body.String())
				}
				if lines.String() != "content_read_failed stage="+stage+"\n" {
					t.Fatal("wrong stage or private data logged", lines.String())
				}
			}
			wantReads := 1
			if stage == "configured_binding" {
				wantReads = 0
			}
			if reads != wantReads {
				t.Fatal("passive read count changed", reads)
			}
		})
	}
}

// Green 13 Nov 14:56: Køkkenalrum set to 8 % while quiet, then started from the
// queue and from Find musik: it played at 35 %. Queue, Find musik and play_media
// all start through this offer. Policy v2: the offer carries the room's own
// level as OwnTone reports it, and the result must report that level. Session
// volume (27 Nov): within a session that level is the room's current volume
// (up to 100 %); the 35 % ceiling is put on the output after 15 min of silence.
func TestRoomContentStartCarriesTheRoomsOwnLevel(t *testing.T) {
	offer := func(percent int) roomContentOffer {
		return roomContentOffer{"podconnect.room_content_offer.v1", strings.Repeat("b", 32), strings.Repeat("c", 64), strings.Repeat("d", 32), roomContentPolicy, percent, 5000}
	}
	for _, tc := range []struct {
		percent int
		ok      bool
	}{{8, true}, {0, true}, {35, true}, {60, true}, {100, true}, {101, false}, {-1, false}} {
		if got := validRoomContentOffer(offer(tc.percent)); got != tc.ok {
			t.Fatalf("offer at %d%% valid=%t, want %t", tc.percent, got, tc.ok)
		}
	}
	old := offer(35)
	old.Policy = "7fc3239b1c5e65cdb49cca308ad9368c50ef0a90d4cd5fd537a9f97de488625d"
	if validRoomContentOffer(old) {
		t.Fatal("policy v1 (fixed 35 %) offer accepted")
	}
	record := &roomContentRecord{Request: roomContentRequest{Scope: roomTransportScope{Room: "r0", Homepod: "101"}, Offer: offer(8)}}
	result := func(percent int) []byte {
		return []byte(fmt.Sprintf(`{"schema":"podconnect.native_room_content_commit.v1","ok":true,"offer_id":%q,"binding_id":%q,"state":"complete","accepted_selected_content":true,"start_operation_id":%q,"start_volume_percent":%d,"room_id":"r0","homepod_id":"101","physical_result_verified":false}`,
			record.Request.Offer.ID, record.Request.Offer.Binding, record.Request.Offer.ID, percent))
	}
	if _, err := decodeRoomContentResult(result(8), "commit", record); err != nil {
		t.Fatalf("start at the room's 8 %% refused: %v", err)
	}
	if _, err := decodeRoomContentResult(result(35), "commit", record); err == nil {
		t.Fatal("start at 35 % accepted for a room offered at 8 %")
	}
}

// The engine still offers a list of tracks; Control is offered only the room
// START actions (one track, episode or context), never a list start.
func TestContentStateNeverOffersAListStart(t *testing.T) {
	state, binding := contentStateFixture(t)
	state.Actions = []string{"play_track", "play_context", "play_episode", "play_tracks"}
	q := url.Values{"account_user_id": {binding.Scope.Account}, "target_id": {binding.Scope.Target}, "room_id": {binding.Scope.Room}, "homepod_id": {binding.Scope.Homepod}}
	w := httptest.NewRecorder()
	roomContentStateHandler(w, httptest.NewRequest("GET", "/api/room-content/state?"+q.Encode(), nil))
	var got struct {
		Actions []string `json:"actions"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		strings.Join(got.Actions, ",") != "play_track,play_context,play_episode" {
		t.Fatal(w.Code, w.Body.String())
	}
}
