package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type aliasEntry struct {
	ID        uint32 `json:"id"`
	RoomID    string `json:"room_id"`
	Name      string `json:"name"`
	HomepodID string `json:"homepod_id,omitempty"`
}

type aliasBinding struct {
	Incarnation string `json:"incarnation"`
	Registry    string `json:"registry"`
	RoomID      string `json:"room_id"`
	Ready       bool   `json:"ready"`
}

func (b *aliasBinding) valid() bool {
	return b != nil && b.Ready && b.Incarnation != "" && b.Registry != "" && b.RoomID != ""
}

// Only binding value changes re-route a completed equal numeric alias; repeated
// unchanged status/events preserve the existing cadence and failed-route throttle.
func aliasRouteChanged(alias, last int, binding, previous *aliasBinding) bool {
	return alias != last || !sameAliasBinding(binding, previous)
}

func copyAliasBinding(binding *aliasBinding) *aliasBinding {
	if binding == nil {
		return nil
	}
	copied := *binding
	return &copied
}

func sameAliasBinding(a, b *aliasBinding) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func eventAliasBinding(data map[string]any) (*aliasBinding, bool) {
	raw, present := data["alias_binding"]
	if !present {
		return nil, false
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, true
	}
	var b aliasBinding
	if json.Unmarshal(encoded, &b) != nil {
		return nil, true
	}
	return &b, true
}

func aliasEntriesForRooms(rooms []*Room, names []string) ([]aliasEntry, bool) {
	if len(rooms) == 0 || len(rooms) != len(names) {
		return nil, false
	}
	seen := make(map[string]bool, len(rooms))
	entries := make([]aliasEntry, len(rooms))
	for i, room := range rooms {
		if room == nil || room.ID == "" || names[i] == "" || seen[room.ID] {
			return nil, false
		}
		seen[room.ID] = true
		entries[i] = aliasEntry{ID: uint32(i + 1), RoomID: room.ID, Name: names[i], HomepodID: room.HomepodID}
	}
	return entries, true
}

func aliasRegistryHash(entries []aliasEntry) string {
	raw, err := json.Marshal(entries)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// The lock order is always roomStore then glLive, with no network inside.
// Room mutation before this claim cannot admit an obsolete prepared target.
func admitRoomAliasRoute(prepared *Room, binding *aliasBinding, live *glLive, alias int, revision uint64) bool {
	if binding == nil {
		return live.admitRoute(alias, revision)
	} // old Spotify engine metadata
	if !binding.valid() || prepared == nil || prepared.ID != binding.RoomID {
		return false
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	rf, err := store.loadLocked()
	if err != nil {
		return false
	}
	entries, ok := aliasEntriesForRooms(rf.Rooms, connectAliasesForRooms(rf.Rooms))
	if !ok || aliasRegistryHash(entries) != binding.Registry {
		return false
	}
	matched := false
	for _, entry := range entries {
		if entry.ID == uint32(alias) && entry.RoomID == prepared.ID {
			matched = true
		}
	}
	if !matched {
		return false
	}
	for _, room := range rf.Rooms {
		if room.ID == prepared.ID && room.HomepodID == prepared.HomepodID && room.HomepodName == prepared.HomepodName {
			return live.admitRoute(alias, revision)
		}
	}
	return false
}

type aliasSelectionRequest struct {
	RoomID              string `json:"room_id"`
	ExpectedIncarnation string `json:"expected_incarnation"`
	ExpectedRegistry    string `json:"expected_registry"`
	IdleOnly            bool   `json:"idle_only,omitempty"`
}

// This is a relay to the existing engine, never a second output selector.
func roomSwitchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	primary := primaryRoom()
	if primary == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	// A plain move keeps the music, so a resume at work goes on; a start brings a new song.
	if r.Method == http.MethodPost && r.Header.Get("X-Podconnect-Start") == "1" {
		newStart()
	}
	roomSwitchAt(w, r, primary.Librespot, func(roomID string) error {
		return prepareRoomOutput(primary, roomByID(roomID))
	})
}

// roomSwitchRefuse answers a selection after which nothing plays. The stage goes
// to the log; the reply carries the few reasons a person can act on, in the
// same words as /api/room-control (Control's reasons.py reads them).
func roomSwitchRefuse(w http.ResponseWriter, status int, roomID, stage string) {
	log.Printf("room-switch[%s]: refused stage=%s", roomID, stage)
	reason := "room_output_unavailable"
	switch stage {
	case "prepare_engine_busy_elsewhere":
		reason = "other_room_busy"
	case "engine_unreachable", "engine_reply":
		reason = "speaker_unavailable"
	}
	roomControlFail(w, status, "", reason)
}

// roomSwitchAt relays the alias read or selection to the engine. A selection is
// the first half of a start in that room (Control then plays on the engine): it
// succeeds only once prepare has confirmed the room's HomePod as the engine's
// only output, so the start that follows can make sound nowhere else.
func roomSwitchAt(w http.ResponseWriter, r *http.Request, base string, prepare func(roomID string) error) {
	idleRead := false
	if r.URL.RawQuery != "" {
		values := r.URL.Query()["idle_only"]
		if r.Method != http.MethodGet || len(r.URL.Query()) != 1 || len(values) != 1 || values[0] != "1" {
			w.WriteHeader(400)
			return
		}
		idleRead = true
	}
	var body aliasSelectionRequest
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		raw, err := io.ReadAll(r.Body)
		var fields map[string]json.RawMessage
		if err != nil || queueClosedJSON(raw, &body) != nil || queueClosedJSON(raw, &fields) != nil || fields["idle_only"] != nil && string(fields["idle_only"]) != "true" || body.RoomID == "" || body.ExpectedIncarnation == "" || body.ExpectedRegistry == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// This local claim does not promise that later configuration can unsend it.
		store.mu.Lock()
		rf, err := store.loadLocked()
		valid := err == nil
		if valid {
			entries, ok := aliasEntriesForRooms(rf.Rooms, connectAliasesForRooms(rf.Rooms))
			valid = ok && aliasRegistryHash(entries) == body.ExpectedRegistry
			found := false
			for _, entry := range entries {
				if entry.RoomID == body.RoomID {
					found = true
				}
			}
			valid = valid && found
		}
		store.mu.Unlock()
		if !valid {
			roomSwitchRefuse(w, http.StatusConflict, body.RoomID, "registry")
			return
		}
	}
	encoded, _ := json.Marshal(body)
	endpoint := base + "/player/aliases"
	if idleRead {
		endpoint += "?idle_only=1"
	}
	request, err := http.NewRequestWithContext(r.Context(), r.Method, endpoint, bytes.NewReader(encoded))
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 4 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		if r.Method == http.MethodPost {
			roomSwitchRefuse(w, http.StatusBadGateway, body.RoomID, "engine_unreachable")
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 16385))
	if err != nil || len(raw) > 16384 {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if response.StatusCode == http.StatusOK {
		// Refuse misleading success from an old engine/default root route.
		var reply struct {
			AcceptedLocal bool          `json:"accepted_local"`
			IdleOnly      bool          `json:"idle_only,omitempty"`
			Binding       *aliasBinding `json:"binding"`
			Aliases       []aliasEntry  `json:"aliases"`
		}
		if json.Unmarshal(raw, &reply) != nil || reply.Binding == nil || !reply.Binding.valid() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.Method == http.MethodPost && (!reply.AcceptedLocal || body.IdleOnly && !reply.IdleOnly || reply.Binding.RoomID != body.RoomID || reply.Binding.Registry != body.ExpectedRegistry || reply.Binding.Incarnation != body.ExpectedIncarnation) {
			roomSwitchRefuse(w, http.StatusBadGateway, body.RoomID, "engine_reply")
			return
		}
		if r.Method == http.MethodPost {
			if err := prepare(body.RoomID); err != nil {
				roomSwitchRefuse(w, http.StatusConflict, body.RoomID, "prepare_"+roomOutputStage(err))
				return
			}
		}
		if r.Method == http.MethodPost {
			// The first half of a start in that room (reconciler).
			desiredCommand(body.RoomID, sourceSpotify, true, "room-switch")
		}
		if r.Method == http.MethodGet && (idleRead && !reply.IdleOnly || len(reply.Aliases) == 0 || aliasRegistryHash(reply.Aliases) != reply.Binding.Registry) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
	}
	if r.Method == http.MethodPost && response.StatusCode != http.StatusOK {
		roomSwitchRefuse(w, response.StatusCode, body.RoomID, fmt.Sprintf("engine_status_%d", response.StatusCode))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(raw)
}
