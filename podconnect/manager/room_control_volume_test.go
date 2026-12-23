package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Real room-control, event admission and native manual owner, inert wires.
type connectingVolume struct {
	*controlFixture
	live    *glLive
	source  glSource
	binding *aliasBinding
	ready   atomic.Bool
	puts    atomic.Int32
}

func connectingKitchen(t *testing.T) *connectingVolume {
	t.Helper()
	f := newControlFixture(t)
	f.alias, f.bindingRoom = 1, "r0"
	rooms := loadRooms()
	entries, _ := aliasEntriesForRooms(rooms, connectAliasesForRooms(rooms))
	f.registry = aliasRegistryHash(entries)
	old := mgr
	mgr = newRoomManager(store)
	t.Cleanup(func() { mgr = old })
	rt := &roomRuntime{room: primaryRoom()}
	mgr.runtimes["r0"] = rt
	l := &rt.live
	run := l.beginRun(make(chan struct{}))
	source, _ := l.beginPhase(run)
	st := librespotStatus(rt.room.Librespot)
	l.set(st)
	h := &connectingVolume{controlFixture: f, live: l, source: source, binding: st.AliasBinding}
	state := nativeAttentionIdentity{testNativeProcess, "101", "1", "1", "1", "0", "1", "0", 10, 10, false}
	next := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/api/outputs":
			ready := h.ready.Load()
			row := map[string]any{"id": "101", "type": "AirPlay 2", "selected": ready, "volume": 10, "emission": "none"}
			if ready {
				row["emission"] = "open"
				row["attention_identity"] = state
			}
			w := httptest.NewRecorder()
			json.NewEncoder(w).Encode(map[string]any{"outputs": []any{row}})

			return w.Result(), nil
		case r.Method == "PUT" && strings.Contains(r.URL.Path, "attention"):
			var c nativeAttentionCommand
			if json.NewDecoder(r.Body).Decode(&c) != nil || c.Action != "manual" || c.Cap != 39 || c.Expected != state {
				t.Errorf("wrong manual write: %+v", c)
			}
			h.puts.Add(1)
			after := state
			after.BaseRevision, after.Base, after.Effective = "2", 39, 39
			w := httptest.NewRecorder()
			json.NewEncoder(w).Encode(nativeAttentionResult{Identity: after, RequestID: c.RequestID, Operation: "9", Action: "manual", Outcome: "desired_only", Current: true})
			return w.Result(), nil
		case r.URL.Path == "/player/volume":
			resp, err := next.RoundTrip(r)
			m := manualWire(h.binding, "1", 39)
			m["origin"], m["alias_id"] = "api", float64(1)
			l.applySourceEvent(source, "volume_action", m)
			return resp, err
		}
		return next.RoundTrip(r)
	})
	roomVolumeSent = time.Time{}
	return h
}

func (h *connectingVolume) start(t *testing.T, ctx context.Context, level int) <-chan int {
	t.Helper()
	done := make(chan int, 1)
	before := volumeSequence("r0").Load()
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/room-control", strings.NewReader(fmt.Sprintf(`{"room_id":"r0","action":"volume","volume":%d}`, level))).WithContext(ctx)
		w := httptest.NewRecorder()
		roomControlHandler(w, req)
		done <- w.Code
	}()
	deadline := time.Now().Add(time.Second)
	for volumeSequence("r0").Load() == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return done
}

func TestRoomVolumeConnectingDrag(t *testing.T) {
	h := connectingKitchen(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var results []<-chan int
	for _, level := range []int{12, 30, 39} {
		results = append(results, h.start(t, ctx, level))
	}
	time.Sleep(120 * time.Millisecond)
	premature := h.sent()
	h.ready.Store(true)
	for _, done := range results {
		if code := <-done; code != 200 {
			t.Errorf("status %d", code)
		}
	}
	if len(premature) > 0 {
		t.Errorf("sent before the output was selected: %v", premature)
	}
	if sent := h.sent(); len(sent) != 1 || !strings.HasSuffix(sent[0], `/player/volume {"volume":39}`) {
		t.Fatalf("drag sent %v", sent)
	}
	a := &attention{}
	for i := 0; i < 2; i++ {
		if !a.nativeManualReconcile("http://localhost:3689", h.live) {
			t.Error("unsettled manual action")
		}
	}
	if h.puts.Load() != 1 {
		t.Fatalf("manual writes %d, report %+v", h.puts.Load(), a.snapshot(time.Now()).ManualResult)
	}
}

// A pause does not retire a volume: it belongs to the room, not to the music (room_control_volume_song_test.go).
func TestRoomVolumeConnectingRetirement(t *testing.T) {
	for _, reason := range []string{"transfer", "cancel", "newer-spotify", "retire", "deadline"} {
		t.Run(reason, func(t *testing.T) {
			h := connectingKitchen(t)
			ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
			defer cancel()
			done := h.start(t, ctx, 39)
			time.Sleep(40 * time.Millisecond)
			switch reason {
			case "transfer":
				h.mu.Lock()
				h.alias, h.bindingRoom = 2, "r6"
				h.mu.Unlock()
			case "cancel":
				cancel()
			case "newer-spotify":
				m := manualWire(h.binding, "1", 8)
				m["alias_id"] = float64(1)
				h.live.applySourceEvent(h.source, "volume_action", m)
			case "retire":
				h.live.retirePhase(h.source)
			}
			if reason != "deadline" {
				h.ready.Store(true)
			}
			// A newer turn on the phone took its place, like a newer one on the panel does: nothing failed.
			if code := <-done; (code == 200) != (reason == "newer-spotify") {
				t.Errorf("retired volume returned %d", code)
			}
			if strings.Contains(strings.Join(h.sent(), " "), "player/volume") {
				t.Errorf("late write: %v", h.sent())
			}
		})
	}
}

func TestRoomVolumeEngineRefusal(t *testing.T) {
	newControlFixture(t)
	next := http.DefaultTransport
	posts := 0
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/player/volume" {
			posts++
			w := httptest.NewRecorder()
			w.WriteHeader(500)
			return w.Result(), nil
		}
		return next.RoundTrip(r)
	})
	code, reply := roomControl(t, `{"room_id":"r7","action":"volume","volume":39}`)
	if code != 502 || reply.OK || posts != 1 {
		t.Errorf("refusal: %d %+v, posts %d", code, reply, posts)
	}
}

func TestRoomVolumeUnknownOwnerIsNotIdle(t *testing.T) {
	for _, path := range []string{"/status", "/api/outputs"} {
		t.Run(path, func(t *testing.T) {
			f := newControlFixture(t)
			old := roomVolumeWait
			roomVolumeWait = 300 * time.Millisecond
			defer func() { roomVolumeWait = old }()
			next := http.DefaultTransport
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == path {
					w := httptest.NewRecorder()
					if path == "/status" {
						w.WriteHeader(503)
					} else {
						w.Write([]byte("{"))
					}
					return w.Result(), nil
				}
				return next.RoundTrip(r)
			})
			code, _ := roomControl(t, `{"room_id":"r0","action":"volume","volume":39}`)
			if code < 400 || len(f.sent()) > 0 {
				t.Errorf("unknown owner: %d %v", code, f.sent())
			}
		})
	}
}

func TestRoomVolumeSeparateDragAndLateEcho(t *testing.T) {
	for _, reason := range []string{"other-room", "api-echo"} {
		t.Run(reason, func(t *testing.T) {
			h := connectingKitchen(t)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			done := h.start(t, ctx, 39)
			time.Sleep(40 * time.Millisecond)
			switch reason {
			case "other-room":
				code, _ := roomControl(t, `{"room_id":"r6","action":"volume","volume":8}`)
				if code != 200 {
					t.Errorf("quiet %d", code)
				}
			case "api-echo":
				m := manualWire(h.binding, "1", 12)
				m["origin"], m["alias_id"] = "api", float64(1)
				h.live.applySourceEvent(h.source, "volume_action", m)
			}
			h.ready.Store(true)
			code := <-done
			sent := strings.Contains(strings.Join(h.sent(), " "), `/player/volume {"volume":39}`)
			if !sent || code != 200 {
				t.Errorf("%s: %d %v", reason, code, h.sent())
			}
		})
	}
}

func TestRoomVolumeWaitsForStartupGuard(t *testing.T) {
	h := connectingKitchen(t)
	h.ready.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	finish := beginLevelHold()
	done := h.start(t, ctx, 39)
	time.Sleep(120 * time.Millisecond)
	premature := h.sent()
	finish()
	if code := <-done; code != 200 || len(premature) > 0 || len(h.sent()) != 1 {
		t.Fatalf("status %d before=%v final=%v", code, premature, h.sent())
	}
}

func TestRoomVolumeQuietWithExplicitNoSession(t *testing.T) {
	f := newControlFixture(t)
	next := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/status" {
			w := httptest.NewRecorder()
			w.WriteHeader(http.StatusNoContent)
			return w.Result(), nil
		}
		return next.RoundTrip(r)
	})
	code, reply := roomControl(t, `{"room_id":"r0","action":"volume","volume":8}`)
	if code != 200 || reply.Source != "idle" || len(f.sent()) != 1 {
		t.Fatalf("explicit idle: %d %+v %v", code, reply, f.sent())
	}
}
