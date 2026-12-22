package main

import (
	"path/filepath"
	"sort"
	"time"
)

// A conversation belongs to the room where one speaks: each room owns its own
// attention, and it may only duck that room's HomePod. Every room plays through
// the primary engine's OwnTone, so the primary bridge is the serial native owner
// of all of them.
type roomAttention struct {
	roomID string
	att    *attention
}

// aliasAttention is the attention of a room without its own engine, created
// once with its durable custody.
func (m *roomManager) aliasAttention(id string) *attention {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.aliasDucks[id]; a != nil {
		return a
	}
	a := &attention{}
	a.loadCustody(filepath.Join(dataDir, "rooms", id, "attention-custody.json"), id)
	if m.aliasDucks == nil {
		m.aliasDucks = map[string]*attention{}
	}
	m.aliasDucks[id] = a
	return a
}

func (m *roomManager) forgetAliasAttention(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.aliasDucks, id)
}

// roomAttentions lists every room's attention, the primary's (att) first, in a
// fixed order: code that holds several locks takes them in this order.
func roomAttentions(primary *Room, att *attention) []roomAttention {
	owners := []roomAttention{}
	if att != nil {
		owners = append(owners, roomAttention{primary.ID, att})
	}
	if mgr == nil || primary.Idx != 0 {
		return owners
	}
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	aliases := make([]string, 0, len(mgr.aliasDucks))
	for id := range mgr.aliasDucks {
		aliases = append(aliases, id)
	}
	sort.Strings(aliases)
	for _, id := range aliases {
		owners = append(owners, roomAttention{id, mgr.aliasDucks[id]})
	}
	return owners
}

// supervisedAttentions is roomAttentions for callers outside the bridge.
func supervisedAttentions() []roomAttention {
	primary := primaryRoom()
	if primary == nil || mgr == nil {
		return nil
	}
	return roomAttentions(primary, attentionFor(primary.ID))
}

// roomDucked reports whether a conversation holds this room now.
func roomDucked(roomID string, now time.Time) bool {
	a := attentionFor(roomID)
	return a != nil && a.snapshot(now).Active
}

// anyRoomDucked reports whether a conversation holds any room now.
func anyRoomDucked(now time.Time) bool {
	for _, owner := range supervisedAttentions() {
		if owner.att.snapshot(now).Active {
			return true
		}
	}
	return false
}

// attentionForTarget is the attention that governs a route into room. A bridge
// that is not supervised has only its own (fallback).
func attentionForTarget(room *Room, fallback *attention) *attention {
	if a := attentionFor(room.ID); a != nil {
		return a
	}
	return fallback
}

// duckOutput is the selected output a conversation in the room may duck: the
// room's own HomePod, or "" when the music plays somewhere else.
func duckOutput(roomID string, rooms []*Room, devs []device) string {
	var own *Room
	owned := map[string]bool{}
	for _, room := range rooms {
		if room.ID == roomID {
			own = room
		} else if idx, _ := matchOutput(devs, room.HomepodID, room.HomepodName); idx >= 0 {
			owned[devs[idx].ID] = true
		}
	}
	if own == nil {
		return ""
	}
	if own.HomepodID != "" || own.HomepodName != "" {
		if idx, _ := matchOutput(devs, own.HomepodID, own.HomepodName); idx >= 0 && devs[idx].Selected {
			return devs[idx].ID
		}
		return ""
	}
	// A room never bound to a HomePod plays on the output no other room has.
	for _, d := range devs {
		if d.Selected && !owned[d.ID] {
			return d.ID
		}
	}
	return ""
}

// owesNative: a conversation holds the room, or its original leases are not
// all retired yet.
func (s attSnapshot) owesNative() bool {
	return s.Active || s.Contract == "native_attention_v1" && s.Outcome != "released"
}

// reconcileRoomDucks runs one bridge tick of every room's attention. held is
// true when the routed room (or an unknown one) is in a conversation, so the
// ordinary volume and transport reconcile must leave the speaker alone. A
// conversation in another room holds nothing.
func reconcileRoomDucks(primary *Room, live *glLive, gl glStatus, owners []roomAttention) (held, settled bool) {
	now := time.Now()
	var rooms []*Room
	var devs []device
	read, routed := false, ""
	targets := make([]string, len(owners))
	for i, owner := range owners {
		owner.att.expire(now)
		state := owner.att.snapshot(now)
		if !state.owesNative() {
			continue
		}
		if !read {
			read = true
			rooms = loadRooms()
			routed = spotifyRouteRoomID(gl, rooms)
			request := live.nativeCatalogRequest()
			if found, ok := fetchOutputsFrom(primary.OwnTone); ok {
				live.observeNativeDevices(found, request)
				devs = found
			}
		}
		// While radio holds the room's HomePod, the radio's own lease ducks it.
		if radioRoom, _ := radioOwner.speaker(); radioRoom != owner.roomID {
			targets[i] = duckOutput(owner.roomID, rooms, devs)
		}
		if state.Active && (routed == "" || routed == owner.roomID || targets[i] != "") {
			held = true
		}
	}
	// Each explicit action already retained its earlier catalog challenge.
	// Observations made above can only authorize a subsequently NEW action.
	settled = len(owners) == 0 || owners[0].att.nativeManualReconcile(primary.OwnTone, live)
	for i, owner := range owners {
		if !owner.att.nativeReconcile(primary.OwnTone, targets[i], false) &&
			(owner.roomID == primary.ID || routed == "" || routed == owner.roomID || targets[i] != "") {
			settled = false // a quiet room whose HomePod is gone holds only itself
		}
	}
	return held, settled
}
