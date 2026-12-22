package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Control tells the wall why a start did not begin, so a refusal carries its cause.
func TestRefusedRoomSwitchCarriesItsReason(t *testing.T) {
	_, binding := setupLocalAliasRooms(t)
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted_local": true, "id": 1, "binding": binding})
	}))
	defer engine.Close()
	raw, _ := json.Marshal(aliasSelectionRequest{RoomID: binding.RoomID, ExpectedIncarnation: binding.Incarnation, ExpectedRegistry: binding.Registry})
	for stage, want := range map[string]string{
		"engine_busy_elsewhere": "other_room_busy",
		"output_readback":       "room_output_unavailable",
	} {
		rec := httptest.NewRecorder()
		roomSwitchAt(rec, httptest.NewRequest(http.MethodPost, "/api/room-switch", bytes.NewReader(raw)), engine.URL,
			func(string) error { return roomOutputRefused(stage) })
		var reply roomControlReply
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusConflict || reply.OK || reply.Error != want {
			t.Fatalf("%s: %d %q %v", stage, rec.Code, rec.Body.String(), err)
		}
	}
	engine.Close()
	rec := httptest.NewRecorder()
	roomSwitchAt(rec, httptest.NewRequest(http.MethodPost, "/api/room-switch", bytes.NewReader(raw)), engine.URL, relayOnly)
	var reply roomControlReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusBadGateway || reply.Error != "speaker_unavailable" {
		t.Fatalf("unreachable engine: %d %q %v", rec.Code, rec.Body.String(), err)
	}
}
