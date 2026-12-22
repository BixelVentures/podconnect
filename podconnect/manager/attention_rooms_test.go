package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// duckHouse is a two-room house (kitchen r0 = output 101, Frida r7 = output 107)
// on one fake OwnTone that answers the native attention contract per output.
type duckHouse struct {
	mu       sync.Mutex
	selected map[string]bool
	lease    map[string]string
	base     map[string]int
	level    map[string]int
	op       int
	writes   []string // "<action> <output> <cap>"
	other    []string // every other write
}

func newDuckHouse(selected ...string) *duckHouse {
	h := &duckHouse{selected: map[string]bool{}, lease: map[string]string{"101": "0", "107": "0"},
		base: map[string]int{"101": 35, "107": 20}, level: map[string]int{"101": 35, "107": 20}}
	for _, id := range selected {
		h.selected[id] = true
	}
	return h
}

func (h *duckHouse) identity(id string) nativeAttentionIdentity {
	return nativeAttentionIdentity{testNativeProcess, id, "1", "1", "1", fmt.Sprint(h.op), "1", h.lease[id], h.base[id], h.level[id], false}
}

func (h *duckHouse) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/outputs":
		rows := []map[string]any{}
		for _, o := range [][2]string{{"101", "Køkken HomePod"}, {"107", "Fridas HomePod"}} {
			rows = append(rows, map[string]any{"id": o[0], "name": o[1], "type": "AirPlay 2", "selected": h.selected[o[0]],
				"volume": h.base[o[0]], "attention_identity": h.identity(o[0])})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"outputs": rows})
	case r.Method == http.MethodGet && r.URL.Path == "/api/player":
		fmt.Fprint(w, `{"state":"play"}`)
	case len(parts) == 4 && parts[3] == "attention" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(nativeAttentionObservation{h.identity(parts[2]), "0"})
	case len(parts) == 4 && parts[3] == "attention" && r.Method == http.MethodPut:
		var c nativeAttentionCommand
		if json.NewDecoder(r.Body).Decode(&c) != nil || c.Expected != h.identity(parts[2]) {
			http.Error(w, "stale", http.StatusBadRequest)
			return
		}
		id := parts[2]
		h.op++
		h.writes = append(h.writes, fmt.Sprintf("%s %s %d", c.Action, id, c.Cap))
		switch c.Action {
		case "begin":
			h.lease[id], h.level[id] = fmt.Sprint(h.op), min(c.Cap, h.base[id])
		case "update":
			h.level[id] = min(c.Cap, h.base[id])
		case "release":
			h.level[id] = h.base[id]
		}
		result := nativeAttentionResult{Identity: h.identity(id), RequestID: c.RequestID, Operation: fmt.Sprint(h.op),
			Action: c.Action, Outcome: "protocol_accepted", ResponseCode: 200, CSeq: h.op, Current: true}
		if c.Action == "release" {
			h.lease[id] = "0"
		}
		_ = json.NewEncoder(w).Encode(result)
	default:
		raw, _ := io.ReadAll(r.Body)
		h.other = append(h.other, r.Method+" "+r.URL.String()+" "+string(raw))
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *duckHouse) attention(id string) (actions []string, level int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, line := range h.writes {
		if f := strings.Fields(line); f[1] == id {
			actions = append(actions, f[0]+" "+f[2])
		}
	}
	return actions, h.level[id]
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

// duckHouseFixture runs the real bridge; music is bound to musicRoom ("" = no session).
func duckHouseFixture(t *testing.T, h *duckHouse, musicRoom string) *releasedStartFixture {
	t.Helper()
	f := releasedURIFixture(t)
	_ = os.Remove(releasedPath(f.room))
	http.DefaultTransport = &http.Transport{}
	f.room.Name, f.room.HomepodID, f.room.HomepodName = "Kitchen", "101", "Køkken HomePod"
	frida := &Room{ID: "r7", Idx: 7, Name: "Frida", HomepodID: "107", HomepodName: "Fridas HomePod"}
	frida.fill()
	backend := httptest.NewServer(h)
	t.Cleanup(backend.Close)
	f.room.OwnTone = backend.URL
	store.mu.Lock()
	err := store.saveLocked(&roomsFile{NextIdx: 8, Rooms: []*Room{f.room, frida}})
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := aliasEntriesForRooms([]*Room{f.room, frida}, []string{"Kitchen", "Frida"})
	binding := f.rt.live.Get().AliasBinding
	binding.Registry, binding.Ready = aliasRegistryHash(entries), true
	alias := 1
	if musicRoom == "r7" {
		binding.RoomID, alias = "r7", 2
	}
	f.rt.live.set(glStatus{Active: musicRoom != "", HasVol: true, VolPct: 35, SelAlias: alias, AliasBinding: binding})
	return f
}

// duckConversation is one conversation in a room, over the HTTP contract PodVoice uses.
type duckConversation struct {
	t        *testing.T
	room     string
	session  string
	expected attentionChallenge
}

func beginDuck(t *testing.T, room, session string) *duckConversation {
	t.Helper()
	var states struct {
		Rooms map[string]attSnapshot `json:"rooms"`
	}
	got := callAttention(attentionHandler, http.MethodGet, "/api/attention", "", nil)
	if err := json.Unmarshal(got.Body.Bytes(), &states); err != nil {
		t.Fatal(err)
	}
	row, ok := states.Rooms[room]
	if !ok {
		t.Fatalf("room %s offers no attention challenge: %s", room, got.Body.String())
	}
	c := &duckConversation{t: t, room: room, session: session, expected: row.Challenge}
	c.beat(true)
	c.expected = c.state().Challenge
	return c
}

func (c *duckConversation) beat(begin bool) {
	c.t.Helper()
	body, _ := json.Marshal(map[string]any{"room": c.room, "level": 0, "owner": "voice", "ttl_ms": 4000,
		"session": c.session, "expected": c.expected, "begin": begin})
	rec := httptest.NewRecorder()
	attentionHandler(rec, httptest.NewRequest(http.MethodPost, "/api/attention", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		c.t.Fatalf("duck %s: %d %s", c.room, rec.Code, rec.Body.String())
	}
}

func (c *duckConversation) release() {
	c.t.Helper()
	body, _ := json.Marshal(map[string]any{"room": c.room, "session": c.session, "expected": c.expected})
	rec := httptest.NewRecorder()
	attentionReleaseHandler(rec, httptest.NewRequest(http.MethodPost, "/api/attention/release", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		c.t.Fatalf("release %s: %d %s", c.room, rec.Code, rec.Body.String())
	}
}

func (c *duckConversation) state() attSnapshot {
	c.t.Helper()
	var states struct {
		Rooms map[string]attSnapshot `json:"rooms"`
	}
	got := callAttention(attentionHandler, http.MethodGet, "/api/attention", "", nil)
	if err := json.Unmarshal(got.Body.Bytes(), &states); err != nil {
		c.t.Fatal(err)
	}
	return states.Rooms[c.room]
}

// runDuckCase runs body in a child process: the real bridge has no stop seam.
func runDuckCases(t *testing.T, cases map[string]func(t *testing.T)) {
	name := t.Name()
	if mode := os.Getenv("PC_DUCK_CASE"); mode != "" {
		cases[mode](t)
		return
	}
	for mode := range cases {
		t.Run(mode, func(t *testing.T) {
			command := exec.Command(os.Args[0], "-test.run=^"+name+"$", "-test.timeout=20s")
			command.Env = append(os.Environ(), "PC_DUCK_CASE="+mode)
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, output)
			}
		})
	}
}

// A conversation ducks the speaker in the room where one speaks, and no other.
func TestConversationDucksOnlyItsOwnRoom(t *testing.T) {
	runDuckCases(t, map[string]func(t *testing.T){
		"kitchen_music_kitchen_talk": func(t *testing.T) {
			h := newDuckHouse("101")
			f := duckHouseFixture(t, h, "r0")
			go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
			talk := beginDuck(t, "r0", testConversationA)
			eventually(t, "kitchen ducked", func() bool { _, level := h.attention("101"); return level == 0 })
			talk.release()
			eventually(t, "kitchen restored", func() bool {
				_, level := h.attention("101")
				return level == 35 && talk.state().Outcome == "released"
			})
		},
		"frida_music_kitchen_talk": func(t *testing.T) {
			h := newDuckHouse("107")
			f := duckHouseFixture(t, h, "r7")
			go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
			talk := beginDuck(t, "r0", testConversationA)
			time.Sleep(900 * time.Millisecond)
			if actions, level := h.attention("107"); len(actions) != 0 || level != 20 {
				t.Fatalf("talking in the kitchen changed Frida's speaker: %v level=%d", actions, level)
			}
			talk.release()
			eventually(t, "released", func() bool { return talk.state().Outcome == "released" })
			if len(h.writes) != 0 || len(h.other) != 0 {
				t.Fatalf("a conversation without music in the room wrote %v %v", h.writes, h.other)
			}
		},
		"frida_music_frida_talk": func(t *testing.T) {
			h := newDuckHouse("107")
			f := duckHouseFixture(t, h, "r7")
			go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
			talk := beginDuck(t, "r7", testConversationA)
			eventually(t, "Frida ducked", func() bool { _, level := h.attention("107"); return level == 0 })
			talk.release()
			eventually(t, "Frida restored", func() bool {
				_, level := h.attention("107")
				return level == 20 && talk.state().Outcome == "released"
			})
		},
		"both_rooms_talk_at_once": func(t *testing.T) {
			h := newDuckHouse("107")
			f := duckHouseFixture(t, h, "r7")
			go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
			kitchen, frida := beginDuck(t, "r0", testConversationA), beginDuck(t, "r7", testConversationB)
			eventually(t, "Frida ducked", func() bool { _, level := h.attention("107"); return level == 0 })
			kitchen.release()
			eventually(t, "kitchen done", func() bool { return kitchen.state().Outcome == "released" })
			if _, level := h.attention("107"); level != 0 {
				t.Fatalf("the kitchen's end restored Frida mid-conversation: %d", level)
			}
			frida.release()
			eventually(t, "Frida restored", func() bool { _, level := h.attention("107"); return level == 20 })
		},
	})
}
