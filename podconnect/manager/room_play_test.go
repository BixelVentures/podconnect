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

// Green 30 Nov 15:08:13: Frida's paused Spotify sat on the one engine (a bound
// Native route on Frida's HomePod). Afspil on Køkkenalrum never resumes it:
// the command fails cleanly and nothing is sent, so nothing sounds in Frida's
// room. (Speakers 0.26.115 moved it with a plain output write, which bypassed
// the Native route: Green 30 Nov 16:10 the kitchen then stayed silent.)
func TestResumeOnKitchenNeverResumesFridasNativeRoute(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.bindingRoom, f.ownTone = true, "r7", "stop"
	code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`)
	if code != http.StatusConflict || reply.OK {
		t.Fatalf("resume on the kitchen: %d %+v", code, reply)
	}
	if got := f.sent(); len(got) != 0 {
		t.Fatalf("sent %q", got)
	}
	if !f.enginePaused {
		t.Fatal("Frida's music resumed")
	}
}

// Without a Native route binding, a paused session moves to the addressed room:
// Frida's HomePod deselected, the kitchen's selected alone at its start level,
// and only then the engine resumes.
func TestResumeWithoutANativeRouteSelectsTheRoomAloneFirst(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.ownTone, f.alias = true, "stop", 1
	code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`)
	if code != 200 || !reply.OK {
		t.Fatalf("resume on the kitchen: %d %+v", code, reply)
	}
	f.mu.Lock()
	selected := f.selected
	f.mu.Unlock()
	if !selected["101"] || selected["107"] || selected["106"] {
		t.Fatalf("outputs after resume: %v (want the kitchen's HomePod alone)", selected)
	}
	got := f.sent()
	if !writesBefore(got, `/api/outputs/set {"outputs":["101"]}`, "/player/resume") ||
		!writesBefore(got, "/api/player/volume?output_id=101", "/api/outputs/set") {
		t.Fatalf("the kitchen was not prepared (level, output alone) before the engine resumed: %q", got)
	}
	if f.volumes["101"] > 35 {
		t.Fatalf("the kitchen started at %d%%", f.volumes["101"])
	}
}

// Green 30 Nov 15:08:16: OwnTone refused the output selection (500). The
// command fails cleanly and nothing plays anywhere.
func TestResumeWhoseOutputCannotBeSelectedPlaysNothing(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.ownTone, f.selectRefused, f.alias = true, "stop", true, 1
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
	f.alias, f.selected = 2, map[string]bool{"101": true}
	if code, reply := roomControl(t, `{"room_id":"r6","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("resume on Svend's room: %d %+v", code, reply)
	}
	f.mu.Lock()
	selected, binding := f.selected, f.bindingRoom
	f.mu.Unlock()
	if !selected["106"] || selected["101"] || selected["107"] || binding != "" {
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
	f.alias, f.selected = 1, map[string]bool{"101": true, "107": true}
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
// leaves a bound Native route to the engine, which moves it on its start. Green
// 30 Nov 16:10: Speakers 0.26.115 selected the kitchen's output with a plain
// write first; the engine's route then refused (alias_conflict, move_source)
// and the kitchen stayed silent.
func TestStartSwitchLeavesTheNativeRouteToTheEngine(t *testing.T) {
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
	if got := f.sent(); countWrites(got, "/api/outputs/set") != 0 || countWrites(got, "/api/player/volume") != 0 {
		t.Fatalf("a plain output write bypassed the Native route: %q", got)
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

// startInRoom is Control's start: room-switch (the first half), then Spotify
// plays on the engine (here the engine's own /player/play).
func startInRoom(t *testing.T, f *controlFixture, roomID string) int {
	t.Helper()
	rooms := loadRooms()
	entries, ok := aliasEntriesForRooms(rooms, connectAliasesForRooms(rooms))
	if !ok {
		t.Fatal("no registry")
	}
	f.mu.Lock()
	f.registry = aliasRegistryHash(entries)
	f.mu.Unlock()
	primary := primaryRoom()
	prepare := func(id string) error { return prepareRoomOutput(primary, roomByID(id)) }
	body := fmt.Sprintf(`{"room_id":%q,"expected_incarnation":"inc","expected_registry":%q}`, roomID, f.registry)
	out := httptest.NewRecorder()
	roomSwitchAt(out, httptest.NewRequest(http.MethodPost, "/api/room-switch", strings.NewReader(body)), primary.Librespot, prepare)
	if out.Code != http.StatusOK {
		return out.Code
	}
	resp, err := http.Post(primary.Librespot+"/player/play", "application/json", strings.NewReader(`{"uri":"spotify:track:x"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return out.Code
}

// Green 3 Dec 13:06: Frida's room (r7) was paused at 10:03 and went idle at
// 10:13 (desired none), but OwnTone kept Frida's HomePod selected. The engine
// then had no session. A start in Køkkenalrum played for 3-5 s in Frida's room
// before the watchdog selected the kitchen (13:06:33 »engine=playing@here
// out=off+1«). With the engine's idle proof, the kitchen's HomePod is the only
// output before the start answers: Frida's is never selected while the engine
// plays.
func TestStartAfterIdleNeverSoundsOnAStaleForeignOutput(t *testing.T) {
	f := newControlFixture(t)
	f.bindingRoom, f.alias, f.selected = "r7", 3, map[string]bool{"107": true}
	f.ownTone, f.engineStopped, f.engineIdle = "pause", true, true
	if code := startInRoom(t, f, "r0"); code != http.StatusOK {
		t.Fatalf("start in the kitchen answered %d", code)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.selectedAtPlay) != 1 {
		t.Fatalf("engine played %d times", len(f.selectedAtPlay))
	}
	if at := f.selectedAtPlay[0]; at["107"] || !at["101"] || len(at) != 1 {
		t.Fatalf("the engine played with outputs %v selected, want the kitchen's HomePod alone", at)
	}
	if !writesBefore(f.writes, "/api/player/volume?output_id=101", `/api/outputs/set {"outputs":["101"]}`) ||
		!writesBefore(f.writes, `/api/outputs/set {"outputs":["101"]}`, "/player/play") {
		t.Fatalf("the kitchen was not seated at its level and selected alone before the engine played: %q", f.writes)
	}
	if f.volumes["101"] > 35 {
		t.Fatalf("the kitchen started at %d%%", f.volumes["101"])
	}
}

// 0.26.116 regression guard: the engine has no playing session but holds a
// START/MOVE custody (it refuses the idle proof). Its start then moves the
// route itself and needs the old output selected and the kitchen not: a plain
// write first left the kitchen silent (Green 30 Nov 16:10: alias_conflict,
// »START state rejected: move_source«). No output is written.
func TestStartWithNativeCustodyWritesNoOutput(t *testing.T) {
	f := newControlFixture(t)
	f.bindingRoom, f.alias, f.selected = "r7", 3, map[string]bool{"107": true}
	f.ownTone, f.engineStopped, f.engineIdle = "pause", true, false
	if code := startInRoom(t, f, "r0"); code != http.StatusOK {
		t.Fatalf("start in the kitchen answered %d", code)
	}
	got := f.sent()
	if countWrites(got, "/api/outputs/set") != 0 || countWrites(got, "/api/player/volume") != 0 {
		t.Fatalf("a plain output write ahead of the engine's own move: %q", got)
	}
	if countWrites(got, "/player/play") != 1 {
		t.Fatalf("the kitchen start was not sent: %q", got)
	}
}

// An idle engine whose room's HomePod already is the only output gets no write.
func TestStartOnAnIdleEngineAlreadyOnTheRoomWritesNothing(t *testing.T) {
	f := newControlFixture(t)
	f.bindingRoom, f.alias, f.selected = "r0", 1, map[string]bool{"101": true}
	f.ownTone, f.engineStopped, f.engineIdle = "stop", true, true
	if code := startInRoom(t, f, "r0"); code != http.StatusOK {
		t.Fatalf("start answered %d", code)
	}
	got := f.sent()
	if countWrites(got, "/api/outputs/set") != 0 || countWrites(got, "/api/player/volume") != 0 {
		t.Fatalf("writes %q", got)
	}
}

// Only the engine's exact idle proof for this room and binding counts.
func TestNativeEngineProvenIdleIsExact(t *testing.T) {
	binding := &aliasBinding{Incarnation: "inc", Registry: "reg", RoomID: "r7", Ready: true}
	proof := func(room, inc string, idle bool) string {
		return fmt.Sprintf(`{"binding":{"incarnation":%q,"registry":"reg","room_id":%q,"ready":true},"aliases":[],"idle_only":%t}`, inc, room, idle)
	}
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"proof", 200, proof("r0", "inc", true), true},
		{"refused", 409, proof("r0", "inc", true), false},
		{"old engine", 200, `{}`, false},
		{"plain catalog", 200, proof("r0", "inc", false), false},
		{"other room", 200, proof("r7", "inc", true), false},
		{"other incarnation", 200, proof("r0", "new", true), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/player/aliases" || r.URL.RawQuery != "idle_only=1" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			if got := nativeEngineProvenIdle(srv.URL, "r0", binding); got != tc.want {
				t.Fatalf("proven idle %v, want %v", got, tc.want)
			}
		})
	}
}
