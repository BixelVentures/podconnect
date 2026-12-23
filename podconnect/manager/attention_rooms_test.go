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

// duckHouse is a two-room house (kitchen r0 = output 101, Freja r7 = output 107)
// on one fake OwnTone that answers the native attention contract per output.
type duckHouse struct {
	gone     string // an output whose HomePod has no power
	mu       sync.Mutex
	selected map[string]bool
	lease    map[string]string
	base     map[string]int
	level    map[string]int
	cap      map[string]int
	op       int
	state    string                  // the player's state (radio: "stop" until a station starts)
	restored *nativeRecoveryTerminal // OwnTone's own record of the last restore (lease ran out)
	writes   []string                // "<action> <output> <cap>"
	other    []string                // every other write
}

func newDuckHouse(selected ...string) *duckHouse {
	h := &duckHouse{selected: map[string]bool{}, lease: map[string]string{"101": "0", "107": "0"},
		base: map[string]int{"101": 35, "107": 20}, level: map[string]int{"101": 35, "107": 20},
		cap: map[string]int{"101": 100, "107": 100}, state: "play"}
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
	if len(parts) > 2 && parts[2] == h.gone {
		http.NotFound(w, r)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/outputs":
		rows := []map[string]any{}
		for _, o := range [][2]string{{"101", "Køkken HomePod"}, {"107", "Frejas HomePod"}} {
			rows = append(rows, map[string]any{"id": o[0], "name": o[1], "type": "AirPlay 2", "selected": h.selected[o[0]],
				"volume": h.base[o[0]], "attention_identity": h.identity(o[0])})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"outputs": rows})
	case r.Method == http.MethodGet && r.URL.Path == "/api/player":
		fmt.Fprintf(w, `{"state":%q,"volume":50}`, h.state)
	case r.Method == http.MethodPut && r.URL.Path == "/api/outputs/set":
		var body struct {
			Outputs []string `json:"outputs"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		h.selected = map[string]bool{}
		for _, id := range body.Outputs {
			h.selected[id] = true
		}
		h.other = append(h.other, fmt.Sprint("select ", body.Outputs))
	case r.Method == http.MethodPut && len(parts) == 3 && parts[1] == "outputs":
		var body struct {
			Volume int `json:"volume"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		h.base[parts[2]] = body.Volume
		h.level[parts[2]] = min(h.cap[parts[2]], body.Volume)
	case r.Method == http.MethodPost && r.URL.Path == "/api/queue/items/add":
		h.state = "play"
		fmt.Fprint(w, `{"count":1}`)
	case r.Method == http.MethodPut && r.URL.Path == "/api/player/stop":
		h.state = "stop"
	case len(parts) == 4 && parts[3] == "attention" && r.Method == http.MethodGet:
		idle := true
		_ = json.NewEncoder(w).Encode(nativeRecoveryObservation{
			nativeAttentionObservation: nativeAttentionObservation{h.identity(parts[2]), "0"}, Idle: &idle})
	case len(parts) == 4 && parts[3] == "attention" && r.Method == http.MethodPut:
		var c nativeRecoveryCommand
		if json.NewDecoder(r.Body).Decode(&c) != nil || c.Expected != h.identity(parts[2]) {
			http.Error(w, "stale", http.StatusBadRequest)
			return
		}
		id := parts[2]
		h.op++
		h.writes = append(h.writes, fmt.Sprintf("%s %s %d", c.Action, id, c.Cap))
		if c.Action == "recover" {
			_ = json.NewEncoder(w).Encode(nativeRecoveryResult{nativeAttentionResult: nativeAttentionResult{Identity: h.identity(id),
				RequestID: c.RequestID, Operation: fmt.Sprint(h.op), Action: c.Action, Outcome: "no_effect", Current: true},
				Origin: c.Origin, State: "already_retired",
				Proof: &nativeRecoveryProof{Database: testConversationB, LedgerComplete: true, Terminal: h.restored}})
			return
		}
		switch c.Action {
		case "begin":
			h.lease[id], h.level[id] = fmt.Sprint(h.op), min(c.Cap, h.base[id])
			h.cap[id] = c.Cap
		case "update":
			h.level[id], h.cap[id] = min(c.Cap, h.base[id]), c.Cap
		case "release":
			h.level[id], h.cap[id] = h.base[id], 100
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

// expire is OwnTone's own end of a lease nobody renewed.
func (h *duckHouse) expire(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.op++
	h.level[id], h.cap[id] = h.base[id], 100
	h.restored = &nativeRecoveryTerminal{Identity: h.identity(id), RequestID: testConversationB,
		Operation: fmt.Sprint(h.op), Action: "release", ResponseCode: 200, CSeq: h.op}
	h.lease[id] = "0"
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
	freja := &Room{ID: "r7", Idx: 7, Name: "Freja", HomepodID: "107", HomepodName: "Frejas HomePod"}
	freja.fill()
	backend := httptest.NewServer(h)
	t.Cleanup(backend.Close)
	f.room.OwnTone = backend.URL
	store.mu.Lock()
	err := store.saveLocked(&roomsFile{NextIdx: 8, Rooms: []*Room{f.room, freja}})
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := aliasEntriesForRooms([]*Room{f.room, freja}, []string{"Kitchen", "Freja"})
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
	first    attSnapshot // the answer to the request that began it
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
	c.first = c.beat(true)
	c.expected = c.first.Challenge
	return c
}

func (c *duckConversation) beat(begin bool) attSnapshot {
	c.t.Helper()
	body, _ := json.Marshal(map[string]any{"room": c.room, "level": 0, "owner": "voice", "ttl_ms": 4000,
		"session": c.session, "expected": c.expected, "begin": begin})
	rec := httptest.NewRecorder()
	attentionHandler(rec, httptest.NewRequest(http.MethodPost, "/api/attention", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		c.t.Fatalf("duck %s: %d %s", c.room, rec.Code, rec.Body.String())
	}
	var state attSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		c.t.Fatal(err)
	}
	return state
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
		os.Exit(0) // passed; the bridge still runs, so its fixture is not taken down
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
		"freja_music_kitchen_talk": func(t *testing.T) {
			h := newDuckHouse("107")
			f := duckHouseFixture(t, h, "r7")
			go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
			talk := beginDuck(t, "r0", testConversationA)
			time.Sleep(900 * time.Millisecond)
			if actions, level := h.attention("107"); len(actions) != 0 || level != 20 {
				t.Fatalf("talking in the kitchen changed Freja's speaker: %v level=%d", actions, level)
			}
			talk.release()
			eventually(t, "released", func() bool { return talk.state().Outcome == "released" })
			if len(h.writes) != 0 || len(h.other) != 0 {
				t.Fatalf("a conversation without music in the room wrote %v %v", h.writes, h.other)
			}
		},
		"freja_music_freja_talk": func(t *testing.T) {
			h := newDuckHouse("107")
			f := duckHouseFixture(t, h, "r7")
			go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
			talk := beginDuck(t, "r7", testConversationA)
			eventually(t, "Freja ducked", func() bool { _, level := h.attention("107"); return level == 0 })
			talk.release()
			eventually(t, "Freja restored", func() bool {
				_, level := h.attention("107")
				return level == 20 && talk.state().Outcome == "released"
			})
		},
		"both_rooms_talk_at_once": func(t *testing.T) {
			h := newDuckHouse("107")
			f := duckHouseFixture(t, h, "r7")
			go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
			kitchen, freja := beginDuck(t, "r0", testConversationA), beginDuck(t, "r7", testConversationB)
			eventually(t, "Freja ducked", func() bool { _, level := h.attention("107"); return level == 0 })
			kitchen.release()
			eventually(t, "kitchen done", func() bool { return kitchen.state().Outcome == "released" })
			if _, level := h.attention("107"); level != 0 {
				t.Fatalf("the kitchen's end restored Freja mid-conversation: %d", level)
			}
			freja.release()
			eventually(t, "Freja restored", func() bool { _, level := h.attention("107"); return level == 20 })
		},
	})
}

// The power went during a conversation in Freja's room and her HomePod does not come back. The kitchen still listens.
func TestARoomWithoutPowerDoesNotHoldTheOthers(t *testing.T) {
	afterPowerCut := func(t *testing.T, musicRoom string) *duckHouse {
		h := newDuckHouse("107")
		f := duckHouseFixture(t, h, "r7")
		beginDuck(t, "r7", testConversationA)
		attentionFor("r7").nativeReconcile(f.room.OwnTone, "107", false)
		if _, level := h.attention("107"); level != 0 {
			t.Fatal("Freja is not ducked")
		}
		h.expire("107")
		h.mu.Lock()
		h.gone = "107"
		if musicRoom == "r0" {
			h.selected = map[string]bool{"101": true}
			binding := *f.rt.live.Get().AliasBinding
			binding.RoomID = "r0"
			f.rt.live.set(glStatus{Active: true, HasVol: true, VolPct: 35, SelAlias: 1, AliasBinding: &binding})
		}
		h.mu.Unlock()
		mgr.mu.Lock()
		mgr.aliasDucks = nil // a new manager reads the journals
		mgr.mu.Unlock()
		if !mgr.aliasAttention("r7").custodyBlocked() {
			t.Fatal("Freja's journal has nothing unfinished")
		}
		go roomBridge(f.room, &boolFlag{}, &f.rt.live, &f.rt.att)
		return h
	}
	runDuckCases(t, map[string]func(t *testing.T){
		"music_and_talk_in_the_kitchen": func(t *testing.T) {
			h := afterPowerCut(t, "r0")
			talk := beginDuck(t, "r0", testConversationB)
			eventually(t, "kitchen ducked", func() bool { _, level := h.attention("101"); return level == 0 })
			talk.release()
			eventually(t, "kitchen restored", func() bool { _, level := h.attention("101"); return level == 35 })
		},
		"gone_without_a_restart": func(t *testing.T) {
			h := newDuckHouse("107")
			f := duckHouseFixture(t, h, "r7")
			talk := beginDuck(t, "r7", testConversationA)
			owners := roomAttentions(f.room, &f.rt.att)
			if held, settled := reconcileRoomDucks(f.room, &f.rt.live, f.rt.live.Get(), owners); !held || !settled {
				t.Fatalf("Freja is not ducked: held=%v settled=%v", held, settled)
			}
			h.mu.Lock()
			h.gone = "107"
			h.mu.Unlock()
			talk.release()
			if _, settled := reconcileRoomDucks(f.room, &f.rt.live, f.rt.live.Get(), owners); settled {
				t.Fatal("the bridge touches Freja's room before her speaker answered")
			}
			h.mu.Lock()
			h.selected = map[string]bool{"101": true}
			h.mu.Unlock()
			binding := *f.rt.live.Get().AliasBinding
			binding.RoomID = "r0"
			f.rt.live.set(glStatus{Active: true, HasVol: true, VolPct: 35, SelAlias: 1, AliasBinding: &binding})
			if _, settled := reconcileRoomDucks(f.room, &f.rt.live, f.rt.live.Get(), owners); !settled {
				t.Fatal("the kitchen waits for Freja's speaker")
			}
		},
		"her_own_room_waits_for_its_speaker": func(t *testing.T) {
			h := afterPowerCut(t, "r7")
			time.Sleep(600 * time.Millisecond)
			if len(h.other) != 0 || !attentionFor("r7").custodyBlocked() {
				t.Fatalf("Freja's unfinished journal was passed over: %v", h.other)
			}
			h.mu.Lock()
			h.gone = ""
			h.mu.Unlock()
			eventually(t, "settled", func() bool { return !attentionFor("r7").custodyBlocked() })
		},
	})
}
