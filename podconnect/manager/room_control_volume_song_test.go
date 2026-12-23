package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The volume belongs to the room, not to the song. Owner, 21 Dec: he changed song, turned down at once, and the
// panel said it failed: the old song's end had retired the new volume.

// on replaces one request path of the fixture; handle returns nil to let the fixture answer.
func on(t *testing.T, path string, handle func(*http.Request) (*http.Response, error)) {
	t.Helper()
	next := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == path {
			if resp, err := handle(r); resp != nil || err != nil {
				return resp, err
			}
		}
		return next.RoundTrip(r)
	})
}

func answer(status int) *http.Response {
	w := httptest.NewRecorder()
	w.WriteHeader(status)
	return w.Result()
}

// levels are the volumes sent, to the engine or to the quiet room's HomePod.
func (h *connectingVolume) levels() []string {
	out := []string{}
	for _, sent := range h.sent() {
		if strings.Contains(sent, "/player/volume") {
			out = append(out, sent)
		}
	}
	return out
}

func (h *connectingVolume) wantOnly(t *testing.T, code int, want string) {
	t.Helper()
	if got := h.levels(); code != 200 || len(got) != 1 || !strings.HasSuffix(got[0], want) {
		t.Fatalf("volume answered %d and sent %q, want 200 and only %q", code, got, want)
	}
}

const engine39 = `/player/volume {"volume":39}`

func TestVolumeRightAfterASongChangeLands(t *testing.T) {
	h := connectingKitchen(t)
	h.ready.Store(true)
	loading := make(chan struct{})
	on(t, "/player/next", func(*http.Request) (*http.Response, error) {
		close(loading)
		time.Sleep(150 * time.Millisecond) // the engine loads the next song, then tells about it
		h.live.applySourceEvent(h.source, "not_playing", nil)
		h.live.applySourceEvent(h.source, "playing", nil)
		return nil, nil
	})
	skipped := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		roomControlHandler(w, httptest.NewRequest(http.MethodPost, "/api/room-control", strings.NewReader(`{"room_id":"r0","action":"next"}`)))
		skipped <- w.Code
	}()
	<-loading
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h.wantOnly(t, <-h.start(t, ctx, 39), engine39)
	if code := <-skipped; code != 200 {
		t.Fatalf("the song change answered %d", code)
	}
	if a := (&attention{}); !a.nativeManualReconcile("http://localhost:3689", h.live) || h.puts.Load() != 1 {
		t.Fatalf("the HomePod got %d levels: %+v", h.puts.Load(), a.snapshot(time.Now()).ManualResult)
	}
}

// Whatever happens to the music while the volume waits for the HomePod: it lands once, on this room.
func TestVolumeOutlivesWhatHappensToTheMusic(t *testing.T) {
	for name, prepare := range map[string]func(*testing.T, *connectingVolume) func(){
		"the song changes": func(_ *testing.T, h *connectingVolume) func() {
			return func() {
				h.live.applySourceEvent(h.source, "not_playing", nil)
				h.live.applySourceEvent(h.source, "playing", nil)
			}
		},
		"a pause and play": func(_ *testing.T, h *connectingVolume) func() {
			return func() {
				h.live.applySourceEvent(h.source, "paused", nil)
				h.live.applySourceEvent(h.source, "playing", nil)
			}
		},
		"a pause": func(t *testing.T, _ *connectingVolume) func() {
			return func() { roomControl(t, `{"room_id":"r0","action":"pause"}`) }
		},
		"a newer music command": func(*testing.T, *connectingVolume) func() {
			return func() { roomControlOrder.gen.Add(1) }
		},
		"another profile": func(t *testing.T, _ *connectingVolume) func() {
			var changed atomic.Bool
			next := http.DefaultTransport
			on(t, "/status", func(r *http.Request) (*http.Response, error) {
				resp, err := next.RoundTrip(r)
				if changed.Load() {
					body, _ := io.ReadAll(resp.Body)
					resp.Body = io.NopCloser(strings.NewReader(strings.Replace(string(body), `"username":"u"`, `"username":"v"`, 1)))
				}
				return resp, err
			})
			return func() { changed.Store(true) }
		},
		"the engine is busy with a song": func(t *testing.T, _ *connectingVolume) func() {
			var failed atomic.Bool
			on(t, "/status", func(*http.Request) (*http.Response, error) {
				if failed.CompareAndSwap(false, true) {
					return nil, errors.New("timeout")
				}
				return nil, nil
			})
			return func() {}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := connectingKitchen(t)
			happens := prepare(t, h)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done := h.start(t, ctx, 39)
			time.Sleep(40 * time.Millisecond)
			happens()
			h.ready.Store(true)
			code := <-done
			if got := h.levels(); code != 200 || len(got) != 1 || !strings.HasSuffix(got[0], engine39) {
				t.Fatalf("volume answered %d and sent %q, want 200 and 39 once", code, got)
			}
		})
	}
}

// A resume that finds its sound again can take seconds: the volume of the room that plays does not stand behind it.
func TestVolumeDoesNotStandBehindAResume(t *testing.T) {
	h := connectingKitchen(t)
	h.ready.Store(true)
	roomControlOrder.mu.Lock() // the resume still works
	defer roomControlOrder.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	h.wantOnly(t, <-h.start(t, ctx, 39), engine39)
}

// The engine answers late while it loads a song, and does it all the same: that is no failure.
func TestVolumeWithALateEngineAnswerIsNoFailure(t *testing.T) {
	h := connectingKitchen(t)
	h.ready.Store(true)
	var late atomic.Bool
	next := http.DefaultTransport
	on(t, "/player/volume", func(r *http.Request) (*http.Response, error) {
		if late.CompareAndSwap(false, true) {
			_, _ = next.RoundTrip(r)
			return nil, errors.New("timeout")
		}
		return nil, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	code := <-h.start(t, ctx, 39)
	for _, sent := range h.levels() {
		if !strings.HasSuffix(sent, engine39) {
			t.Fatalf("sent %q", sent)
		}
	}
	if code != 200 {
		t.Fatalf("answered %d although the engine took the volume", code)
	}
}

// Music on its way between two rooms: each volume goes to its own room, never to the other one's music.
func TestVolumeWhileTheMusicMoves(t *testing.T) {
	route := func(h *connectingVolume, alias int, room string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.alias, h.bindingRoom = alias, room
	}
	for _, away := range []bool{false, true} {
		h := connectingKitchen(t)
		h.ready.Store(true) // the kitchen HomePod is still, or already, selected
		route(h, 2, "r6")   // while the engine is bound to the other room
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		done := h.start(t, ctx, 39)
		time.Sleep(150 * time.Millisecond)
		if got := h.levels(); len(got) > 0 {
			t.Errorf("sent during the move: %q", got)
		}
		if away {
			h.ready.Store(false)
			h.wantOnly(t, <-done, "/api/player/volume?output_id=101&volume=39")
		} else {
			route(h, 1, "r0")
			h.wantOnly(t, <-done, engine39)
		}
		cancel()
	}
}

// Paused, with the HomePod let go: nothing plays that could answer, so the level is the room's own.
func TestVolumeWhilePausedWithoutTheHomePod(t *testing.T) {
	h := connectingKitchen(t)
	h.mu.Lock()
	h.enginePaused = true
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	h.wantOnly(t, <-h.start(t, ctx, 39), "/api/player/volume?output_id=101&volume=39")
}

// Turned down now, a new song now: it starts at the level just set, not at the one the keeper saw seconds ago.
func TestVolumeIsTheNextSongsLevelAtOnce(t *testing.T) {
	newControlFixture(t)
	sessionFixture(t)
	markRoomAudible("r7", 50)
	if code, _ := roomControl(t, `{"room_id":"r7","action":"volume","volume":20}`); code != 200 {
		t.Fatalf("answered %d", code)
	}
	if got := startLevelForRoom("r7"); got != 20 {
		t.Fatalf("the next song starts at %d %%, want the 20 %% just set", got)
	}
}

// A volume is no music command: the offer to continue an interrupted song stands.
func TestVolumeKeepsTheOfferToContinue(t *testing.T) {
	newControlFixture(t)
	offer := interruptCommands.wait()
	if code, _ := roomControl(t, `{"room_id":"r0","action":"volume","volume":20}`); code != 200 {
		t.Fatalf("answered %d", code)
	}
	select {
	case <-offer:
		t.Fatal("the volume withdrew the offer")
	default:
	}
}

// A station on its way to the room: the volume waits for it and lands on the radio, not on Spotify's quiet output.
func TestVolumeWhileARadioStationStarts(t *testing.T) {
	f := newControlFixture(t)
	old := radioOwner
	t.Cleanup(func() { radioOwner = old })
	var levels atomic.Int32
	on(t, "/api/outputs/r101", func(*http.Request) (*http.Response, error) {
		levels.Add(1)
		return answer(204), nil
	})
	radioOwner = newRadioPlayer(radioPlayerConfig{Root: t.TempDir(), Enabled: true})
	radioOwner.starting = "r0"
	radioOwner.outputs = map[string]string{"r0": "r101"}
	done := make(chan int, 1)
	go func() {
		code, _ := roomControl(t, `{"room_id":"r0","action":"volume","volume":20}`)
		done <- code
	}()
	time.Sleep(150 * time.Millisecond)
	if got := f.sent(); len(got) > 0 {
		t.Errorf("sent to Spotify while the station starts: %q", got)
	}
	radioOwner.mu.Lock()
	radioOwner.starting = ""
	radioOwner.state.Enabled, radioOwner.state.SourceKind, radioOwner.state.State, radioOwner.state.TargetID = true, "radio", "playing", "r0"
	radioOwner.mu.Unlock()
	if code := <-done; code != 200 || levels.Load() != 1 {
		t.Fatalf("answered %d, radio levels %d", code, levels.Load())
	}
}

// Chad lowers the room for a conversation at the same moment: the HomePod refuses the level, because it was told what
// the HomePod was before. The room keeps the wanted level; and a level someone else set meanwhile is never undone.
func TestVolumeMeetingAConversationIsSentAgain(t *testing.T) {
	for name, revision := range map[string]string{"lowered": "1", "another hand": "2"} {
		t.Run(name, func(t *testing.T) {
			h := connectingKitchen(t)
			h.ready.Store(true)
			var met atomic.Bool
			now := nativeAttentionIdentity{testNativeProcess, "101", "1", "1", revision, "1", "1", "7", 10, 10, false}
			on(t, "/api/outputs", func(*http.Request) (*http.Response, error) {
				if !met.Load() {
					return nil, nil
				}
				w := httptest.NewRecorder()
				json.NewEncoder(w).Encode(map[string]any{"outputs": []any{map[string]any{"id": "101", "type": "AirPlay 2",
					"selected": true, "volume": 10, "emission": "open", "attention_identity": now}}})
				return w.Result(), nil
			})
			var accepted atomic.Int32
			on(t, "/api/outputs/101/attention", func(r *http.Request) (*http.Response, error) {
				var c nativeAttentionCommand
				json.NewDecoder(r.Body).Decode(&c)
				met.Store(true)
				if c.Expected != now {
					return answer(400), nil
				}
				accepted.Add(1)
				after := now
				after.BaseRevision, after.Base = "2", 39
				w := httptest.NewRecorder()
				json.NewEncoder(w).Encode(nativeAttentionResult{Identity: after, RequestID: c.RequestID, Operation: "9", Action: "manual", Outcome: "desired_only", Current: true})
				return w.Result(), nil
			})
			var ordinal atomic.Int32
			on(t, "/player/volume", func(r *http.Request) (*http.Response, error) {
				m := manualWire(h.binding, strconv.Itoa(int(ordinal.Add(1))), 39)
				m["origin"], m["alias_id"] = "api", float64(1)
				h.live.applySourceEvent(h.source, "volume_action", m)
				return answer(200), nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if code := <-h.start(t, ctx, 39); code != 200 {
				t.Fatalf("answered %d", code)
			}
			for i := 0; i < 15; i++ { // the bridge's ticks
				attentionFor("r0").nativeManualReconcile("http://localhost:3689", h.live)
				time.Sleep(60 * time.Millisecond)
			}
			want := int32(1)
			if name == "another hand" {
				want = 0
			}
			if !met.Load() || accepted.Load() != want {
				t.Fatalf("the HomePod took %d levels, want %d", accepted.Load(), want)
			}
		})
	}
}
