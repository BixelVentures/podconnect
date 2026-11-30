package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The owner's rule (30 Nov, sleeping children): a play, resume or start
// addressed to a room makes sound ONLY on that room's HomePod.

// writesBefore reports whether every write matching first comes before the first write matching then.
func writesBefore(writes []string, first, then string) bool {
	firstAt, thenAt := -1, -1
	for i, w := range writes {
		if strings.Contains(w, first) {
			firstAt = i
		}
		if thenAt < 0 && strings.Contains(w, then) {
			thenAt = i
		}
	}
	return firstAt >= 0 && thenAt >= 0 && firstAt < thenAt
}

func countWrites(writes []string, part string) int {
	n := 0
	for _, w := range writes {
		if strings.Contains(w, part) {
			n++
		}
	}
	return n
}

// Green 30 Nov 15:08:13: Frida's paused Spotify sat on the one engine (output
// Frida's HomePod). Afspil on Køkkenalrum must move it to the kitchen first:
// Frida's HomePod deselected, the kitchen's selected alone at its start level,
// the engine's alias the kitchen, and only then the engine resumes.
func TestResumeOnKitchenWhileFridasOutputIsSelectedMovesBeforePlaying(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.bindingRoom, f.ownTone = true, "r7", "stop"
	code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`)
	if code != 200 || !reply.OK {
		t.Fatalf("resume on the kitchen: %d %+v", code, reply)
	}
	f.mu.Lock()
	selected, alias, binding := f.selected, f.alias, f.bindingRoom
	f.mu.Unlock()
	if !selected["101"] || selected["107"] || selected["106"] {
		t.Fatalf("outputs after resume: %v (want the kitchen's HomePod alone)", selected)
	}
	if alias != 1 || binding != "r0" {
		t.Fatalf("engine alias %d/%s, want the kitchen", alias, binding)
	}
	got := f.sent()
	if !writesBefore(got, `/api/outputs/set {"outputs":["101"]}`, "/player/resume") ||
		!writesBefore(got, "/player/aliases", "/player/resume") ||
		!writesBefore(got, "/api/player/volume?output_id=101", "/api/outputs/set") {
		t.Fatalf("the kitchen was not prepared (level, alias, output alone) before the engine resumed: %q", got)
	}
	if countWrites(got, "/player/resume") != 1 {
		t.Fatalf("engine resumed %d times: %q", countWrites(got, "/player/resume"), got)
	}
	if f.volumes["101"] > 35 {
		t.Fatalf("the kitchen started at %d%%", f.volumes["101"])
	}
}

// Green 30 Nov 15:08:16: OwnTone refused the output selection (500). The
// command fails cleanly and nothing plays anywhere.
func TestResumeWhoseOutputCannotBeSelectedPlaysNothing(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.bindingRoom, f.ownTone, f.selectRefused = true, "r7", "stop", true
	code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`)
	if code != http.StatusConflict || reply.OK || reply.Error != "room_output_unavailable" {
		t.Fatalf("failed selection reported as %d %+v", code, reply)
	}
	got := f.sent()
	for _, w := range got {
		if strings.Contains(w, "/player/resume") || strings.Contains(w, "/player/play") || strings.Contains(w, "/api/player/play") {
			t.Fatalf("something was played after a failed selection: %q", got)
		}
	}
	if !f.enginePaused {
		t.Fatal("engine plays after a failed selection")
	}
}

// An alias the engine will not take is the same: nothing plays.
func TestResumeWhoseAliasCannotMovePlaysNothing(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.bindingRoom, f.ownTone, f.aliasRefused = true, "r7", "stop", true
	if code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`); code != http.StatusConflict || reply.OK {
		t.Fatalf("refused alias reported as %d %+v", code, reply)
	}
	if got := f.sent(); countWrites(got, "/player/resume") != 0 || countWrites(got, "/api/outputs/set") != 0 {
		t.Fatalf("played or moved output without the alias: %q", got)
	}
}

// Alias rooms (Svend r6, Frida r7) run on the primary engine r0: a resume on
// Svend's room while the kitchen's output is selected plays on Svend's HomePod
// alone; the kitchen's is deselected first.
func TestResumeOnAnAliasRoomPlaysOnlyThere(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.ownTone = true, "stop"
	f.alias, f.bindingRoom, f.selected = 1, "r0", map[string]bool{"101": true}
	if code, reply := roomControl(t, `{"room_id":"r6","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("resume on Svend's room: %d %+v", code, reply)
	}
	f.mu.Lock()
	selected, binding := f.selected, f.bindingRoom
	f.mu.Unlock()
	if !selected["106"] || selected["101"] || selected["107"] || binding != "r6" {
		t.Fatalf("outputs %v alias %s, want Svend's HomePod alone", selected, binding)
	}
	if got := f.sent(); !writesBefore(got, `/api/outputs/set {"outputs":["106"]}`, "/player/resume") {
		t.Fatalf("Svend's output not selected before playback: %q", got)
	}
}

// The room that already owns the paused session with its HomePod alone gets
// no output write: its own level stays (TestRoomControlSendsOneDirectCommandToTheEngine
// covers the playing room).
func TestResumeInTheRoomThatHasItChangesNoOutput(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.bindingRoom, f.ownTone = true, "r7", "stop"
	if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	got := f.sent()
	if countWrites(got, "/api/outputs/set") != 0 || countWrites(got, "/player/aliases") != 0 || countWrites(got, "/api/player/volume") != 0 {
		t.Fatalf("own room's output was touched: %q", got)
	}
}

// Two outputs selected (the kitchen and Frida's): a resume on the kitchen
// deselects Frida's before the engine plays.
func TestResumeDeselectsEveryOtherOutput(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.ownTone = true, "stop"
	f.alias, f.bindingRoom, f.selected = 1, "r0", map[string]bool{"101": true, "107": true}
	if code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	f.mu.Lock()
	selected := f.selected
	f.mu.Unlock()
	if !selected["101"] || selected["107"] {
		t.Fatalf("outputs %v, want the kitchen alone", selected)
	}
	if got := f.sent(); !writesBefore(got, `/api/outputs/set {"outputs":["101"]}`, "/player/resume") {
		t.Fatalf("Frida's output still selected when the engine resumed: %q", got)
	}
}

// Music that plays in another room is not taken by a resume elsewhere.
func TestResumeNeverTakesMusicThatPlaysInAnotherRoom(t *testing.T) {
	f := newControlFixture(t)
	f.bindingRoom = "r7" // engine plays on Frida's HomePod
	if code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`); code != http.StatusConflict || reply.Error != "room_not_playing" {
		t.Fatalf("%d %+v", code, reply)
	}
	if got := f.sent(); len(got) != 0 {
		t.Fatalf("sent %q", got)
	}
}

// A start in a room (Control: room-switch, then Spotify plays on the engine)
// succeeds only once that room's HomePod is the engine's only output. Green
// 30 Nov 15:08:12: the switch answered at once and »Last Christmas« started on
// Frida's still-selected HomePod.
func TestStartSwitchSelectsTheRoomsOutputBeforeAnswering(t *testing.T) {
	f := newControlFixture(t)
	rooms := loadRooms()
	entries, ok := aliasEntriesForRooms(rooms, connectAliasesForRooms(rooms))
	if !ok {
		t.Fatal("no registry")
	}
	f.registry = aliasRegistryHash(entries)
	f.enginePaused, f.bindingRoom, f.ownTone = true, "r7", "stop"
	primary := primaryRoom()
	prepare := func(roomID string) error { return prepareRoomOutput(primary, roomByID(roomID)) }
	body := fmt.Sprintf(`{"room_id":"r0","expected_incarnation":"inc","expected_registry":%q}`, f.registry)
	out := httptest.NewRecorder()
	roomSwitchAt(out, httptest.NewRequest(http.MethodPost, "/api/room-switch", strings.NewReader(body)), primary.Librespot, prepare)
	if out.Code != http.StatusOK {
		t.Fatalf("switch %d %s", out.Code, out.Body.String())
	}
	f.mu.Lock()
	selected := f.selected
	f.mu.Unlock()
	if !selected["101"] || selected["107"] {
		t.Fatalf("switch answered with outputs %v, want the kitchen alone", selected)
	}

	f.mu.Lock()
	f.selectRefused, f.selected, f.alias, f.bindingRoom = true, map[string]bool{"107": true}, 3, "r7"
	f.mu.Unlock()
	out = httptest.NewRecorder()
	roomSwitchAt(out, httptest.NewRequest(http.MethodPost, "/api/room-switch", strings.NewReader(body)), primary.Librespot, prepare)
	if out.Code != http.StatusConflict {
		t.Fatalf("a switch whose output failed answered %d: Control would start on Frida's HomePod", out.Code)
	}
}

// fakeOutputs is Spotify's OwnTone outputs API for the reset tests.
type fakeOutputs struct {
	mu       sync.Mutex
	selected map[string]bool
	volumes  map[string]int
	refuse   bool
	effects  []string
}

func (o *fakeOutputs) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		defer o.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/outputs":
			rows := []string{}
			for _, id := range []string{"101", "106"} {
				rows = append(rows, fmt.Sprintf(`{"id":%q,"name":"HomePod %s","type":"AirPlay 2","selected":%t,"volume":%d}`, id, id, o.selected[id], o.volumes[id]))
			}
			fmt.Fprintf(w, `{"outputs":[%s]}`, strings.Join(rows, ","))
		case r.Method == http.MethodPut && r.URL.Path == "/api/player/volume":
			v, _ := strconv.Atoi(r.URL.Query().Get("volume"))
			o.volumes[r.URL.Query().Get("output_id")] = v
			o.effects = append(o.effects, "level "+r.URL.Query().Get("output_id"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/api/outputs/set":
			if o.refuse {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			var set struct {
				Outputs []string `json:"outputs"`
			}
			_ = json.NewDecoder(r.Body).Decode(&set)
			o.selected = map[string]bool{}
			for _, id := range set.Outputs {
				o.selected[id] = true
			}
			o.effects = append(o.effects, "select "+strings.Join(set.Outputs, ","))
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// resetRooms stores r0 (HomePod 101) and r6 (HomePod 106) and returns the
// primary engine at engineURL with a fake OwnTone whose selected output is
// Svend's (106).
func resetRooms(t *testing.T, engineURL string) (*Room, *fakeOutputs) {
	t.Helper()
	oldDir, oldStore, oldHold := dataDir, store, roomSelectHold
	dataDir = t.TempDir()
	store = newRoomStore()
	roomSelectHold = func(string, string, int) {}
	t.Cleanup(func() { dataDir, store, roomSelectHold = oldDir, oldStore, oldHold })
	rooms := []*Room{{ID: "r0", Idx: 0, Name: "Køkkenalrum", HomepodID: "101", HomepodName: "HomePod 101"},
		{ID: "r6", Idx: 6, Name: "Svends", HomepodID: "106", HomepodName: "HomePod 106"}}
	store.mu.Lock()
	err := store.saveLocked(&roomsFile{NextIdx: 7, Rooms: rooms})
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	outputs := &fakeOutputs{selected: map[string]bool{"106": true}, volumes: map[string]int{"101": 30, "106": 30}}
	server := httptest.NewServer(outputs.handler())
	t.Cleanup(server.Close)
	return &Room{ID: "r0", Idx: 0, Librespot: engineURL, OwnTone: server.URL}, outputs
}
