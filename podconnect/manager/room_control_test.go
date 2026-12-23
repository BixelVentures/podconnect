package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type controlFixture struct {
	mu     sync.Mutex
	writes []string // "METHOD host/path body"
	// The engine's and OwnTone's player state, as their real APIs report it.
	enginePaused bool
	engineRefuse map[string]bool // engine actions answered with HTTP 500, state unchanged
	ownTone      string          // OwnTone /api/player state: play, pause or stop
	// Green 13 Nov 11:41: OwnTone refuses the pause with 500 and keeps reporting
	// "play", and the engine reports its pause only after a few status reads.
	ownTonePauseRefused bool
	enginePauseLag      int // /status reads that still report playing after a pause
	// A bound Native route: the engine's own pause also pauses OwnTone's output (C custody), after
	// which OwnTone refuses a plain pause as busy.
	enginePausesHomePod bool
	// A Native START or custody owns OwnTone's output transport: OwnTone keeps
	// reporting "play" after the engine's pause and answers a plain pause with
	// ownedPauseStatus (500 + »Error pausing playback« before
	// plain-pause-idempotent-owntone.patch, then 409, now 204: the room is
	// already paused by its owner).
	transportOwned   bool
	ownedPauseStatus int
	engineStopped    bool
	// The engine's current track and position (for a reload at the position).
	track      string
	positionMS int64
	// Seeks the engine answers 200 but does not take right after a load (Green 30 Nov 08:41: the reloaded track
	// played from 0 s).
	seeksIgnoredAfterLoad, seeksIgnored int
	// PCM the engine has written into OwnTone's FIFO, and whether its current
	// stream is stale (Green 29 Nov 18:27: a resume after a long pause wrote
	// nothing). A reload (/player/play) opens a fresh stream.
	pcmBytes           uint64
	staleStream        bool
	ownToneStopRefused bool
	// OwnTone's LOG-level web lines: jsonapi_request logs »JSON api request
	// failed with error code N« for every JSON API reply >= 400.
	ownToneLog []string
	// Each HomePod output's own volume, as OwnTone reports it: the room's start level source.
	volumes       map[string]int
	volumeRefused bool
	// Green check 29 Nov: the HomePod comes back at its own earlier level when OwnTone selects it again.
	selectRaises map[string]int
	// Spotify's OwnTone output selection (exactly what /api/outputs/set was last given), and a
	// selection OwnTone refuses with 500 (Green 30 Nov 15:08:16).
	selected      map[string]bool
	selectRefused bool
	alias         int    // the engine's selected alias id (1 r0, 2 r6, 3 r7)
	bindingRoom   string // non-empty: the engine reports an alias binding for this room
	aliasRefused  bool
	registry      string // the alias registry the engine reports
	// The engine's idle proof (GET /player/aliases?idle_only=1): no session, no
	// START/MOVE custody, no writer. False answers 409 like the engine's
	// ErrAliasConflict.
	engineIdle bool
	// The OwnTone outputs selected when the engine was told to play (/player/play,
	// /player/resume): where its first PCM sounds.
	selectedAtPlay []map[string]bool
}

// newControlFixture: Spotify plays on Freja's HomePod (r7) through the one engine.
func newControlFixture(t *testing.T) *controlFixture {
	t.Helper()
	oldDir, oldStore, oldTransport := dataDir, store, http.DefaultTransport
	dataDir = t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() {
		for _, id := range []string{"r0", "r6", "r7"} {
			volumeSequence(id).Add(1) // no volume of this test is followed any longer
		}
		volumeFollowers.Wait()
		dataDir, store, http.DefaultTransport = oldDir, oldStore, oldTransport
	})
	rooms := `{"next_idx":8,"rooms":[` +
		`{"id":"r0","idx":0,"name":"Køkkenalrum","homepod_name":"Køkken HomePod","homepod_id":"101"},` +
		`{"id":"r6","idx":6,"name":"Sofuss","homepod_name":"Sofuss HomePod","homepod_id":"106"},` +
		`{"id":"r7","idx":7,"name":"Frejas","homepod_name":"Frejas HomePod","homepod_id":"107"}]}`
	if err := os.WriteFile(filepath.Join(dataDir, "rooms.json"), []byte(rooms), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &controlFixture{ownTone: "play", engineRefuse: map[string]bool{}, volumes: map[string]int{"101": 50, "106": 50, "107": 40},
		selected: map[string]bool{"107": true}, alias: 3, registry: "reg"}
	roomSessions.Lock() // no level left by another test
	roomSessions.rooms = map[string]roomSession{}
	roomSessions.Unlock()
	oldHold := roomSelectHold
	roomSelectHold = func(string, string, int) {}
	t.Cleanup(func() { roomSelectHold = oldHold })
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, status := `{}`, 200
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/status":
			reported := f.enginePaused
			if reported && f.enginePauseLag > 0 {
				f.enginePauseLag--
				reported = false
			}
			track := ""
			if f.track != "" {
				track = fmt.Sprintf(`"track":{"uri":%q,"position":%d},`, f.track, f.positionMS)
			}
			binding := ""
			if f.bindingRoom != "" {
				binding = fmt.Sprintf(`"alias_binding":{"incarnation":"inc","registry":%q,"room_id":%q,"ready":true},`, f.registry, f.bindingRoom)
			}
			body = fmt.Sprintf(`{"username":"u","volume":40,"volume_steps":100,"paused":%t,"stopped":%t,`+
				`%s%s"selected_alias_id":%d}`, reported, f.engineStopped, track, binding, f.alias)
		case r.Method == http.MethodGet && r.URL.Path == "/player/aliases" && r.URL.Query().Get("idle_only") == "1":
			if !f.engineIdle || f.bindingRoom == "" {
				status = 409
			} else {
				body = fmt.Sprintf(`{"binding":{"incarnation":"inc","registry":%q,"room_id":%q,"ready":true},"aliases":[],"idle_only":true}`,
					f.registry, f.bindingRoom)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/player":
			body = `{"state":"` + f.ownTone + `"}`
		case r.Method == http.MethodGet && r.URL.Path == "/api/outputs":
			body = fmt.Sprintf(`{"outputs":[{"id":"101","name":"Køkken HomePod","type":"AirPlay 2","selected":%t,"volume":%d},`+
				`{"id":"106","name":"Sofuss HomePod","type":"AirPlay 2","selected":%t,"volume":%d},`+
				`{"id":"107","name":"Frejas HomePod","type":"AirPlay 2","selected":%t,"volume":%d}]}`,
				f.selected["101"], f.volumes["101"], f.selected["106"], f.volumes["106"], f.selected["107"], f.volumes["107"])
		case r.Method != http.MethodGet:
			sent := ""
			if r.Body != nil {
				b, _ := io.ReadAll(r.Body)
				sent = string(b)
			}
			target := r.URL.Host + r.URL.Path
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			f.writes = append(f.writes, strings.TrimSpace(r.Method+" "+target+" "+sent))
			if r.Method == http.MethodPost && (r.URL.Path == "/player/play" || r.URL.Path == "/player/resume") {
				at := map[string]bool{}
				for id, on := range f.selected {
					if on {
						at[id] = true
					}
				}
				f.selectedAtPlay = append(f.selectedAtPlay, at)
			}
			status = f.apply(r.Method, r.URL.Path)
			if r.Method == http.MethodPost && r.URL.Path == "/player/play" {
				var play struct {
					URI    string `json:"uri"`
					Paused bool   `json:"paused"`
				}
				_ = json.Unmarshal([]byte(sent), &play)
				f.enginePaused, f.staleStream, f.positionMS = play.Paused, false, 0
				f.seeksIgnored = f.seeksIgnoredAfterLoad
				if !play.Paused {
					f.pcmBytes += 64 * 1024
				}
			}
			if r.Method == http.MethodPost && r.URL.Path == "/player/seek" {
				var seek struct {
					Position int64 `json:"position"`
				}
				_ = json.Unmarshal([]byte(sent), &seek)
				if f.seeksIgnored > 0 {
					f.seeksIgnored--
				} else {
					f.positionMS = seek.Position
				}
			}
			defer func() {
				if strings.HasPrefix(r.URL.Path, "/api/") && status >= 400 {
					f.ownToneLog = append(f.ownToneLog, fmt.Sprintf(
						"web: JSON api request failed with error code %d (%s)", status, r.URL.Path))
				}
			}()
			if r.Method == http.MethodPut && r.URL.Path == "/api/outputs/set" {
				var set struct {
					Outputs []string `json:"outputs"`
				}
				if f.selectRefused || json.Unmarshal([]byte(sent), &set) != nil {
					status = 500
				} else {
					f.selected = map[string]bool{}
					for _, id := range set.Outputs {
						f.selected[id] = true
					}
					for id, level := range f.selectRaises {
						f.volumes[id] = level
					}
				}
			}
			if r.Method == http.MethodPost && r.URL.Path == "/player/aliases" {
				var pick aliasSelectionRequest
				_ = json.Unmarshal([]byte(sent), &pick)
				ids := map[string]int{"r0": 1, "r6": 2, "r7": 3}
				if f.aliasRefused || f.bindingRoom == "" || ids[pick.RoomID] == 0 {
					status = 409
				} else {
					f.alias, f.bindingRoom = ids[pick.RoomID], pick.RoomID
					body = fmt.Sprintf(`{"accepted_local":true,"binding":{"incarnation":"inc","registry":%q,"room_id":%q,"ready":true},"id":%d}`,
						f.registry, pick.RoomID, f.alias)
				}
			}
			if r.Method == http.MethodPut && r.URL.Path == "/api/player/volume" {
				status = 204
				if f.volumeRefused {
					status = 500
				} else if v, err := strconv.Atoi(r.URL.Query().Get("volume")); err == nil {
					f.volumes[r.URL.Query().Get("output_id")] = v
				}
			}
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return f
}

// apply mirrors the real players: the engine pauses/resumes unless told to refuse,
// and OwnTone answers 500 to a pause while stopped (player.c playback_pause).
func (f *controlFixture) apply(method, path string) int {
	switch {
	case method == http.MethodPost && (path == "/player/pause" || path == "/player/resume"):
		action := strings.TrimPrefix(path, "/player/")
		if f.engineRefuse[action] {
			return 500
		}
		f.enginePaused = action == "pause"
		if action == "resume" && !f.staleStream {
			f.pcmBytes += 64 * 1024 // a live stream fills the FIFO at once
		}
		if f.enginePausesHomePod && action == "pause" {
			f.ownTone, f.ownTonePauseRefused = "pause", true
		}
	case method == http.MethodPut && path == "/api/player/pause":
		if f.transportOwned {
			return f.ownedPauseStatus
		}
		if f.ownTone == "stop" || f.ownTonePauseRefused {
			return 500
		}
		f.ownTone = "pause"
	case method == http.MethodPut && path == "/api/player/play":
		f.ownTone = "play"
	case method == http.MethodPut && path == "/api/player/stop":
		// Under a Native owner the plain stop is a silent no-op (204,
		// plain-stop-idempotent-owntone.patch); a real failure stays 500.
		if f.ownToneStopRefused {
			return 500
		}
		if f.transportOwned {
			return http.StatusNoContent
		}
		f.ownTone = "stop"
	}
	return 200
}

func (f *controlFixture) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.writes...)
}

func roomControl(t *testing.T, body string) (int, roomControlReply) {
	t.Helper()
	rec := httptest.NewRecorder()
	roomControlHandler(rec, httptest.NewRequest(http.MethodPost, "/api/room-control", strings.NewReader(body)))
	var reply roomControlReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("reply %d %q", rec.Code, rec.Body.String())
	}
	return rec.Code, reply
}

// Every Spotify control is one direct engine call: no prepare, lease or token.
func TestRoomControlSendsOneDirectCommandToTheEngine(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"room_id":"r7","action":"resume"}`, "POST localhost:3678/player/resume"},
		{`{"room_id":"r7","action":"next"}`, "POST localhost:3678/player/next"},
		{`{"room_id":"r7","action":"previous"}`, "POST localhost:3678/player/prev"},
		{`{"room_id":"r7","action":"seek","position_ms":2500}`, `POST localhost:3678/player/seek {"position":2500}`},
		{`{"room_id":"r7","action":"volume","volume":20}`, `POST localhost:3678/player/volume {"volume":20}`},
	} {
		f := newControlFixture(t)
		code, reply := roomControl(t, tc.body)
		if code != 200 || !reply.OK || reply.Source != "spotify" {
			t.Fatalf("%s: %d %+v", tc.body, code, reply)
		}
		if got := f.sent(); len(got) != 1 || got[0] != tc.want {
			t.Fatalf("%s sent %q, want %q", tc.body, got, tc.want)
		}
	}
}

// A pause also silences the HomePod, even if the engine is slow to follow.
// Since 0.26.111 (R2) OwnTone is then stopped, never left suspended on the
// pipe: a stopped OwnTone starts cleanly again on resume.
func TestRoomControlPauseAlsoPausesTheHomePod(t *testing.T) {
	f := newControlFixture(t)
	if code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	want := []string{"POST localhost:3678/player/pause", "PUT localhost:3689/api/player/pause", "PUT localhost:3689/api/player/stop"}
	if got := f.sent(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("sent %q", got)
	}
}

// Testnoter 13. nov., fejl 2: the engine paused, but OwnTone had already stopped
// and answered 500, so the whole pause was reported as failed. The room is quiet:
// that is the confirmed outcome.
func TestRoomControlPauseIsConfirmedWhenTheHomePodAlreadyStopped(t *testing.T) {
	f := newControlFixture(t)
	f.ownTone = "stop"
	if code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`); code != 200 || !reply.OK {
		t.Fatalf("quiet room reported as failed pause: %d %+v", code, reply)
	}
	if !f.enginePaused {
		t.Fatal("engine not paused")
	}
}

// Green check 29 Nov (Speakers 0.26.105): OwnTone logged »web: Error pausing
// playback« (/api/player/pause 500) on an ordinary pause. The HomePod was
// already quiet: a bound Native route's engine pause pauses the output itself,
// or OwnTone had stopped. A HomePod that does not play is never sent a pause.
func TestRoomControlPauseNeverSendsAQuietHomePodAPause(t *testing.T) {
	for _, quiet := range []string{"native", "stop", "pause"} {
		f := newControlFixture(t)
		if quiet == "native" {
			f.enginePausesHomePod = true
		} else {
			f.ownTone = quiet
		}
		if code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`); code != 200 || !reply.OK {
			t.Fatalf("%s: %d %+v", quiet, code, reply)
		}
		// R2 (0.26.111): a HomePod suspended on the pipe ("pause") is stopped,
		// so it can start cleanly again; a stopped one gets nothing.
		want := "POST localhost:3678/player/pause|PUT localhost:3689/api/player/stop"
		if quiet == "stop" {
			want = "POST localhost:3678/player/pause"
		}
		if got := f.sent(); strings.Join(got, "|") != want {
			t.Fatalf("%s: sent %q, want %q", quiet, got, want)
		}
	}
}

// Green check 29 Nov (Speakers 0.26.106): every pause from PodView still logged
// »rooms[r0/owntone] web: Error pausing playback«. The room plays through a
// Native START, which owns OwnTone's output transport: after the engine's own
// pause OwnTone still reports "play", so the plain pause is sent. 0.26.107
// answered 409, which OwnTone's web layer still logged at LOG level as »JSON
// api request failed with error code 409«. The room is already paused by its
// owner, so the plain pause is a successful no-op: 204, nothing logged by
// OwnTone or Speakers, on room-control and on /api/stop.
func TestPauseOnANativeOwnedTransportLogsNothing(t *testing.T) {
	f := newControlFixture(t)
	f.transportOwned, f.ownedPauseStatus = true, http.StatusNoContent
	var out strings.Builder
	previous := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(previous) })
	if code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	want := "POST localhost:3678/player/pause|PUT localhost:3689/api/player/pause"
	if got := strings.Join(f.sent(), "|"); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	f.enginePaused = false
	rec := httptest.NewRecorder()
	transportRooms(rec, []*Room{primaryRoom()}, "pause")
	if rec.Code != 200 || !f.enginePaused {
		t.Fatalf("/api/stop on an owned transport: %d %q", rec.Code, rec.Body.String())
	}
	if out.Len() != 0 || len(f.ownToneLog) != 0 {
		t.Fatalf("an owned-transport pause logged %q, OwnTone %q", out.String(), f.ownToneLog)
	}
	// A real OwnTone failure is still logged and still fails /api/stop.
	f.ownedPauseStatus = http.StatusInternalServerError
	rec = httptest.NewRecorder()
	transportRooms(rec, []*Room{primaryRoom()}, "pause")
	if rec.Code != http.StatusBadGateway || !strings.Contains(out.String(), "AirPlay pause failed") {
		t.Fatalf("a failed AirPlay pause was hidden: %d %q", rec.Code, out.String())
	}
}

// Green 13 Nov 11:41 (Speakers 0.26.99): the music stopped, but PodView showed a
// failure toast because OwnTone answered 500, still reported "play", and the engine
// confirmed its pause a moment later. The engine stops the sound: its pause decides.
func TestRoomControlPauseIsConfirmedWhenTheEnginePausesAfterOwnToneRefused(t *testing.T) {
	f := newControlFixture(t)
	f.ownTonePauseRefused, f.enginePauseLag = true, 2
	if code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`); code != 200 || !reply.OK {
		t.Fatalf("stopped music reported as failed pause: %d %+v", code, reply)
	}
}

// A pause is only confirmed when the engine really paused; otherwise the honest answer is failure.
func TestRoomControlPauseFailsWhenTheEngineKeepsPlaying(t *testing.T) {
	f := newControlFixture(t)
	f.engineRefuse["pause"] = true
	code, reply := roomControl(t, `{"room_id":"r7","action":"pause"}`)
	if code != http.StatusBadGateway || reply.OK || reply.Error != "speaker_unavailable" {
		t.Fatalf("unpaused engine reported as paused: %d %+v", code, reply)
	}
}

// Afspil after pause: the engine resumes and the paused HomePod plays again
// (OwnTone does not restart a paused pipe on its own).
func TestRoomControlResumeAlsoResumesAPausedHomePod(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.ownTone = true, "pause"
	if code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	want := []string{"POST localhost:3678/player/resume", "PUT localhost:3689/api/player/play"}
	if got := f.sent(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("sent %q, want %q", got, want)
	}
	if f.enginePaused || f.ownTone != "play" {
		t.Fatalf("room not playing after resume: engine paused=%t owntone=%s", f.enginePaused, f.ownTone)
	}
}

// A resume the engine did not carry out is reported, not claimed.
func TestRoomControlResumeFailsWhenTheEngineStaysPaused(t *testing.T) {
	f := newControlFixture(t)
	f.enginePaused, f.engineRefuse["resume"] = true, true
	code, reply := roomControl(t, `{"room_id":"r7","action":"resume"}`)
	if code != http.StatusBadGateway || reply.OK {
		t.Fatalf("paused engine reported as resumed: %d %+v", code, reply)
	}
}

func TestRoomControlRejectsARoomThatIsNotPlaying(t *testing.T) {
	f := newControlFixture(t)
	code, reply := roomControl(t, `{"room_id":"r6","action":"pause"}`)
	if code != http.StatusConflict || reply.Error != "room_not_playing" || len(f.sent()) != 0 {
		t.Fatalf("%d %+v %q", code, reply, f.sent())
	}
	code, reply = roomControl(t, `{"room_id":"nope","action":"pause"}`)
	if code != http.StatusNotFound || reply.Error != "unknown_room" {
		t.Fatalf("%d %+v", code, reply)
	}
}

func TestRoomControlRejectsInvalidArguments(t *testing.T) {
	f := newControlFixture(t)
	for body, reason := range map[string]string{
		`{"room_id":"r7","action":"volume","volume":101}`: "invalid_arguments",
		`{"room_id":"r7","action":"seek"}`:                "invalid_arguments",
		`{"room_id":"r7","action":"pause","volume":3}`:    "invalid_arguments",
		`{"room_id":"r7","action":"shuffle"}`:             "unsupported_action",
		`not json`:                                        "invalid_request",
	} {
		if code, reply := roomControl(t, body); code != http.StatusBadRequest || reply.Error != reason {
			t.Fatalf("%s: %d %+v", body, code, reply)
		}
	}
	if len(f.sent()) != 0 {
		t.Fatalf("invalid requests sent %q", f.sent())
	}
}

// On a radio room the same call controls the radio; tracks do not exist there.
func TestRoomControlOnARadioRoomControlsTheRadio(t *testing.T) {
	f := newControlFixture(t)
	radioOwner.mu.Lock()
	old := radioOwner.state
	radioOwner.state.SourceKind, radioOwner.state.State, radioOwner.state.TargetID = "radio", "playing", "r6"
	radioOwner.mu.Unlock()
	t.Cleanup(func() {
		radioOwner.mu.Lock()
		radioOwner.state = old
		radioOwner.mu.Unlock()
	})
	if code, reply := roomControl(t, `{"room_id":"r6","action":"next"}`); code != http.StatusConflict ||
		reply.Error != "unsupported_for_radio" || reply.Source != "radio" {
		t.Fatalf("%d %+v", code, reply)
	}
	if code, reply := roomControl(t, `{"room_id":"r6","action":"resume"}`); code != 200 || reply.Source != "radio" {
		t.Fatalf("%d %+v", code, reply)
	}
	if len(f.sent()) != 0 {
		t.Fatalf("radio room sent Spotify commands %q", f.sent())
	}
}

// Green check 13 Nov 12:38: volume_set on a quiet Køkkenalrum failed with
// "r0: volume failed" (room_not_playing), so a sound test could not set 10 %
// before play. A quiet room always accepts its volume: it goes on its HomePod
// output, and that output volume is the room's start level.
func TestRoomControlVolumeOnAQuietRoomIsAcceptedAndSetOnItsHomePod(t *testing.T) {
	f := newControlFixture(t) // Spotify plays in Frejas (r7); Køkkenalrum (r0) is quiet
	code, reply := roomControl(t, `{"room_id":"r0","action":"volume","volume":8}`)
	if code != 200 || !reply.OK || reply.Source != "idle" {
		t.Fatalf("quiet room refused its volume: %d %+v", code, reply)
	}
	want := []string{"PUT localhost:3689/api/player/volume?output_id=101&volume=8"}
	if got := f.sent(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("sent %q, want %q (the playing engine must not be touched)", got, want)
	}
	if got := startLevelForRoom("r0"); got != 8 {
		t.Fatalf("Køkkenalrum start level %d, want 8", got)
	}
	if got := startLevelForRoom("r7"); got != 35 {
		t.Fatalf("Frejas (output 40 %%) start level %d, want the 35 %% ceiling", got)
	}
}

// Nothing plays anywhere: the volume is still accepted and seated.
func TestRoomControlVolumeIsAcceptedWhenNothingPlays(t *testing.T) {
	f := newControlFixture(t)
	f.engineStopped = true
	if code, reply := roomControl(t, `{"room_id":"r7","action":"volume","volume":5}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	if got := f.sent(); len(got) != 1 || got[0] != "PUT localhost:3689/api/player/volume?output_id=107&volume=5" {
		t.Fatalf("sent %q", got)
	}
}

// A quiet volume OwnTone did not take is reported, not claimed.
func TestRoomControlQuietVolumeOwnToneRefusedIsAFailure(t *testing.T) {
	f := newControlFixture(t)
	f.volumeRefused = true
	code, reply := roomControl(t, `{"room_id":"r0","action":"volume","volume":8}`)
	if code != http.StatusBadGateway || reply.OK || reply.Error != "speaker_unavailable" {
		t.Fatalf("refused volume claimed: %d %+v", code, reply)
	}
}

// The start prime (bridge start, release reclaim, connect-recovery) seats the
// room's own level, never above 35 %: one source, the HomePod output volume.
func TestRoomStartLevelIsTheOutputVolumeButNeverAbove35(t *testing.T) {
	f := newControlFixture(t)
	roomControl(t, `{"room_id":"r0","action":"volume","volume":10}`)
	primeConfiguredStartVolume("http://localhost:3689", "101", false)
	if got := f.sent(); len(got) != 2 || got[1] != "PUT localhost:3689/api/player/volume?output_id=101&volume=10" {
		t.Fatalf("start prime sent %q, want the room's 10 %%", got)
	}
	primeConfiguredStartVolume("http://localhost:3689", "101", false, true)
	if got := f.sent(); len(got) != 3 || got[2] != "PUT localhost:3689/api/player/volume?output_id=101&recovery=connect&volume=10" {
		t.Fatalf("connect-recovery prime sent %q, want the room's 10 %%", got)
	}
	roomControl(t, `{"room_id":"r0","action":"volume","volume":80}`)
	if got := startLevelForRoom("r0"); got != 35 {
		t.Fatalf("start level %d after 80 %%, want the 35 %% ceiling", got)
	}
	if got := startLevelForOutput("unknown"); got != 35 {
		t.Fatalf("unreadable output start level %d, want the ceiling", got)
	}
}

// The other transport actions on a quiet room are still refused honestly.
func TestRoomControlQuietRoomStillRefusesTransport(t *testing.T) {
	f := newControlFixture(t)
	code, reply := roomControl(t, `{"room_id":"r0","action":"resume"}`)
	if code != http.StatusConflict || reply.Error != "room_not_playing" || len(f.sent()) != 0 {
		t.Fatalf("%d %+v %q", code, reply, f.sent())
	}
}

// Green check 29 Nov 11:17: Køkkenalrum was set to 8 % while quiet and started
// at 8 %; the watchdog then selected its HomePod again and 1.3 s later the room
// played at 19 %, the family's earlier level, with no volume command from
// anyone. A re-selection never leaves the room louder than its start level.
func TestWatchdogReselectNeverLeavesTheRoomLouderThanItsLevel(t *testing.T) {
	f := newControlFixture(t)
	sessionFixture(t)
	previousSettle := reselectSettle
	reselectSettle = 300 * time.Millisecond
	t.Cleanup(func() { reselectSettle = previousSettle })
	f.volumes["101"] = 8
	f.selectRaises = map[string]int{"101": 19}
	if !watchdogReselect("http://localhost:3689", "101") {
		t.Fatal("re-selection failed")
	}
	f.mu.Lock()
	got := f.volumes["101"]
	f.mu.Unlock()
	if got != 8 {
		t.Fatalf("HomePod at %d %% after the re-selection, want the room's 8 %% (sent %q)", got, f.sent())
	}
	// A HomePod that comes back at or under the level is left as it is.
	f.selectRaises = map[string]int{"101": 6}
	watchdogReselect("http://localhost:3689", "101")
	f.mu.Lock()
	got = f.volumes["101"]
	f.mu.Unlock()
	if got != 6 {
		t.Fatalf("a quieter HomePod was raised to %d %%", got)
	}
}

// The latest explicit wish wins (AGENTS.md): a volume set on a quiet room within
// a listening session is that room's level for the next start, still never
// above the 35 % start ceiling.
func TestQuietVolumeWithinASessionIsTheNextStartLevel(t *testing.T) {
	newControlFixture(t)
	sessionFixture(t)
	markRoomAudible("r0", 19) // the family listened at 19 % a few minutes ago
	if code, reply := roomControl(t, `{"room_id":"r0","action":"volume","volume":8}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	if got := startLevelForRoom("r0"); got != 8 {
		t.Fatalf("next start at %d %%, want the 8 %% just set", got)
	}
	if code, reply := roomControl(t, `{"room_id":"r0","action":"volume","volume":60}`); code != 200 || !reply.OK {
		t.Fatalf("%d %+v", code, reply)
	}
	if got := startLevelForRoom("r0"); got != 35 {
		t.Fatalf("next start at %d %% after 60 %% while quiet, want the 35 %% ceiling", got)
	}
}

// Owner 2 Dec: dragging the volume lagged, because every step queued behind the
// one in flight and played late, and each step told Spotify (429). The newest
// level wins: steps a newer one replaced are never sent.
func TestRoomControlVolumeDragSendsOnlyTheNewestLevel(t *testing.T) {
	f := newControlFixture(t)
	roomVolumeSent = time.Time{}
	roomVolumeMu.Lock() // a level in flight (a music command no longer holds a level back)
	var wg sync.WaitGroup
	for _, level := range []int{20, 30, 40, 50} {
		wg.Add(1)
		go func(level int) {
			defer wg.Done()
			if code, reply := roomControl(t, fmt.Sprintf(`{"room_id":"r7","action":"volume","volume":%d}`, level)); code != 200 || !reply.OK {
				t.Errorf("volume %d: %d %+v", level, code, reply)
			}
		}(level)
		time.Sleep(20 * time.Millisecond) // the drag's order
	}
	roomVolumeMu.Unlock()
	wg.Wait()
	if got := f.sent(); len(got) != 1 || got[0] != `POST localhost:3678/player/volume {"volume":50}` {
		t.Fatalf("sent %q, want only the newest level", got)
	}
}
