package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Green 10 Dec 11:38 (0.26.126): every Spotify start from PodView in
// Køkkenalrum was refused, and the add-on log held no line about it: the
// room-switch answered 409 without saying which step refused. Every refused
// room-switch now names its stage, and a refused prepare names its sub-step.
func TestRefusedRoomSwitchNamesItsStage(t *testing.T) {
	_, binding := setupLocalAliasRooms(t)
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted_local": true, "id": 1, "binding": binding})
	}))
	defer engine.Close()
	var out bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(previous) })
	request := aliasSelectionRequest{RoomID: binding.RoomID, ExpectedIncarnation: binding.Incarnation, ExpectedRegistry: binding.Registry}
	raw, _ := json.Marshal(request)

	refuse := func(string) error { return roomOutputRefused("output_readback") }
	rec := httptest.NewRecorder()
	roomSwitchAt(rec, httptest.NewRequest(http.MethodPost, "/api/room-switch", bytes.NewReader(raw)), engine.URL, refuse)
	if rec.Code != http.StatusConflict || !strings.Contains(out.String(), "room-switch["+binding.RoomID+"]: refused stage=prepare_output_readback") {
		t.Fatalf("silent refusal: %d %q", rec.Code, out.String())
	}

	out.Reset()
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusConflict) }))
	defer busy.Close()
	rec = httptest.NewRecorder()
	roomSwitchAt(rec, httptest.NewRequest(http.MethodPost, "/api/room-switch", bytes.NewReader(raw)), busy.URL, relayOnly)
	if rec.Code != http.StatusConflict || !strings.Contains(out.String(), "refused stage=engine_status_409") {
		t.Fatalf("engine refusal silent: %d %q", rec.Code, out.String())
	}

	out.Reset()
	stale := request
	stale.ExpectedRegistry = strings.Repeat("0", 64)
	raw, _ = json.Marshal(stale)
	rec = httptest.NewRecorder()
	roomSwitchAt(rec, httptest.NewRequest(http.MethodPost, "/api/room-switch", bytes.NewReader(raw)), engine.URL, relayOnly)
	if rec.Code != http.StatusConflict || !strings.Contains(out.String(), "refused stage=registry") {
		t.Fatalf("registry refusal silent: %d %q", rec.Code, out.String())
	}
}

func TestRoomOutputRefusalKeepsItsKind(t *testing.T) {
	err := roomOutputRefused("output_select")
	if !errors.Is(err, errRoomOutput) || roomOutputStage(err) != "output_select" || roomOutputStage(errRoomOutput) != "other" || roomOutputStage(nil) != "" {
		t.Fatalf("%v %q", err, roomOutputStage(err))
	}
}

// ROOT CAUSE, Green 10 Dec 11:38 (0.26.126). After an add-on restart the
// kitchen's HomePod is not selected on Spotify's OwnTone, and since 0.26.126
// OwnTone boots clean (no stale START journal), so the engine's idle proof
// holds for the first time after a restart and prepareRoomOutput seats and
// selects the HomePod itself (0.26.121). The HomePod came back at its own
// earlier, louder level a moment after the selection; the readback refused it,
// the room-switch answered 409, and no Spotify start in the room played. Before
// 0.26.126 the boot quarantine made the idle proof fail after every restart, so
// this branch never ran there.
func TestCleanBootStartWhenTheHomePodComesBackLouder(t *testing.T) {
	f := newControlFixture(t)
	f.bindingRoom, f.alias, f.selected = "r0", 1, map[string]bool{} // nothing selected after boot
	f.ownTone, f.engineStopped, f.engineIdle = "stop", true, true   // a clean C: idle proof holds
	f.volumes["101"] = 8                                            // the room's quiet level
	f.selectRaises = map[string]int{"101": 19}                      // its own earlier level
	var out bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(previous) })
	if code := startInRoom(t, f, "r0"); code != http.StatusOK {
		t.Fatalf("start refused %d: %s", code, out.String())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.selectedAtPlay) != 1 || !f.selectedAtPlay[0]["101"] || len(f.selectedAtPlay[0]) != 1 {
		t.Fatalf("played with %v selected", f.selectedAtPlay)
	}
	if f.volumes["101"] != 8 {
		t.Fatalf("the kitchen started at %d %%, want its 8 %%", f.volumes["101"])
	}
	if !strings.Contains(out.String(), "engine proven idle; HomePod made the only output: ok") {
		t.Fatalf("log %q", out.String())
	}
}
