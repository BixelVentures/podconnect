package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// spotifyOwnToneModel is Spotify's OwnTone player as the patched 29.2 source
// behaves (player.c, inputs/pipe.c, outputs.c):
//
//   - another AirPlay sender taking the HomePod closes OwnTone's RTSP session;
//     with no session left a playing player suspends (pb_suspend: "pause",
//     the pipe stays the current item);
//   - pipe autostart only starts a stopped player: a paused player reports the
//     pipe as its current item and the next session's audio is ignored;
//   - selecting an output on a player that is not playing only probes it
//     (PLAYER_ONLY_PROBE): no output session;
//   - PUT /api/player/play resumes a paused pipe and opens the session;
//   - bound-state answers 409 without an output session (transport_identity_get);
//   - PUT /api/player/stop stops the player and ends the session; OwnTone
//     answers it with a silent 204 no-op while a Native owner still holds the
//     transport (refuseStop; plain-stop-idempotent-owntone.patch);
//   - a fresh process starts stopped; the output selection is persisted.
type spotifyOwnToneModel struct {
	mu                  sync.Mutex
	state               string // "stop" | "play" | "pause"
	refuseStop          bool
	stopAttempts        int
	selected, session   bool
	progress            int64
	volume              int
	pairRestarts        int
	nativeOnlyRestarts  int
	boundStateConflicts int
}

func (m *spotifyOwnToneModel) otherSenderTookHomePod() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.session {
		m.session = false
		if m.state == "play" {
			m.state = "pause"
		}
	}
}

// engineAudio is a Spotify session's PCM arriving in the room's pipe.
func (m *spotifyOwnToneModel) engineAudio() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "stop" {
		m.state = "play"
		m.session = m.selected
	}
}

func (m *spotifyOwnToneModel) tick() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "play" && m.session {
		m.progress += watchdogTick.Milliseconds()
	}
}

func (m *spotifyOwnToneModel) streaming() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state == "play" && m.session && m.selected
}

func (m *spotifyOwnToneModel) replace(pair bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !pair {
		m.nativeOnlyRestarts++ // Native only: this OwnTone keeps its state
		return true
	}
	m.pairRestarts++
	m.state, m.session, m.progress = "stop", false, 0
	return true
}

func (m *spotifyOwnToneModel) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/player":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": m.state, "item_progress_ms": m.progress})
		case r.Method == http.MethodGet && r.URL.Path == "/api/outputs":
			_ = json.NewEncoder(w).Encode(map[string]any{"outputs": []map[string]any{{"id": "101", "name": "Køkken HomePod", "type": "AirPlay 2", "selected": m.selected, "volume": m.volume}}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/player/volume":
			fmt.Sscan(r.URL.Query().Get("volume"), &m.volume)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/api/outputs/set":
			var body struct {
				Outputs []string `json:"outputs"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.selected = len(body.Outputs) == 1 && body.Outputs[0] == "101"
			m.session = m.selected && m.state == "play"
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/api/player/stop":
			m.stopAttempts++
			if m.refuseStop {
				// A Native owner holds the transport: a silent no-op
				// (plain-stop-idempotent-owntone.patch), the player keeps its state.
				w.WriteHeader(http.StatusNoContent)
				return
			}
			m.state, m.session = "stop", false
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/api/player/play":
			if m.state != "play" {
				m.state = "play"
				m.session = m.selected
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/api/outputs/101/transport/bound-state":
			if !m.selected || !m.session {
				m.boundStateConflicts++
				w.WriteHeader(http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"schema": "podconnect.output_transport_state.v2", "ok": true, "busy": false})
		default:
			t.Errorf("unexpected Spotify OwnTone request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func boundStateStatus(t *testing.T, base string) int {
	t.Helper()
	resp, err := http.Post(base+"/api/outputs/101/transport/bound-state", "application/json", strings.NewReader(`{"native_owner":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// managerEndingSpotify is the radio's view of Spotify with the production
// session end and after-radio handling (managerSpotify on the primary room).
type managerEndingSpotify struct{ *fakeSpotify }

func (s managerEndingSpotify) endSession() { s.fakeSpotify.endSession(); managerSpotify{}.endSession() }
func (s managerEndingSpotify) afterRadio(takeover bool) {
	s.fakeSpotify.afterRadio(takeover)
	managerSpotify{}.afterRadio(takeover)
}

// radioOnSpotifyRoom plays Spotify in r0 on the modelled Spotify OwnTone,
// then starts the radio there through the production hand-over. The radio
// must start and play without Spotify's OwnTone being restarted (Green 29 Nov
// 17:14, Speakers 0.26.109: the OwnTone restart stalled the radio's start).
func radioOnSpotifyRoom(t *testing.T, refuseStop bool) (*radioPlayer, *fakeRadioPlayer, *spotifyOwnToneModel, string) {
	t.Helper()
	oldDir, oldStore, oldMgr, oldHook, oldBase := dataDir, store, mgr, replaceEnginesHook, spotifyOwnToneBase
	t.Cleanup(func() {
		dataDir, store, mgr, replaceEnginesHook, spotifyOwnToneBase = oldDir, oldStore, oldMgr, oldHook, oldBase
	})
	setupAttentionRoom(t)
	model := &spotifyOwnToneModel{state: "play", selected: true, session: true, volume: 30, refuseStop: refuseStop}
	server := httptest.NewServer(model.handler(t))
	t.Cleanup(server.Close)
	spotifyOwnToneBase = func(*Room) string { return server.URL }
	replaced := make(chan bool, 4)
	replaceEnginesHook = func(_ *roomRuntime, pair bool) bool {
		ok := model.replace(pair)
		replaced <- pair
		return ok
	}
	p, radio, spotify := newTestRadio(t)
	spotify.route, spotify.playing, spotify.session = "r0", true, true
	p.spotify = managerEndingSpotify{spotify}
	if err := radioStart(t, p, "a1", "p3", "r0", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case pair := <-replaced:
		if pair {
			t.Fatal("radio start restarted Spotify's OwnTone")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("radio start did not give Spotify a fresh engine")
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		model.mu.Lock()
		attempted := model.stopAttempts > 0
		model.mu.Unlock()
		if attempted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("radio hand-over did not stop Spotify's OwnTone player")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if s := p.snapshot(); s.State != "playing" || s.SourceKind != "radio" || s.TargetID != "r0" {
		t.Fatalf("radio did not play on Spotify's speaker: %+v", s)
	}
	radio.mu.Lock()
	queued := len(radio.queue) == 1 && radio.queue[0] == radioStreamURLs["p3"] && radio.state == "play"
	radio.mu.Unlock()
	if !queued {
		t.Fatal("radio stream not playing on the radio player")
	}
	// The radio's AirPlay session takes the HomePod from Spotify's OwnTone
	// ("Device 'Køkkenalrum HomePod' closed RTSP connection").
	model.otherSenderTookHomePod()
	return p, radio, model, server.URL
}

// Green 29 Nov 17:14 (Speakers 0.26.109): a radio start on Spotify's speaker
// restarted Spotify's OwnTone, the radio's start timed out and nothing
// played. Spotify → radio must play with no OwnTone restart; only Native is
// fresh, and Spotify's OwnTone player is cleanly stopped.
func TestRadioStartOnSpotifySpeakerPlaysWithoutOwnToneRestart(t *testing.T) {
	_, _, model, _ := radioOnSpotifyRoom(t, false)
	model.mu.Lock()
	defer model.mu.Unlock()
	if model.pairRestarts != 0 || model.nativeOnlyRestarts != 1 {
		t.Fatalf("restarts: OwnTone pair=%d native-only=%d", model.pairRestarts, model.nativeOnlyRestarts)
	}
	if model.state != "stop" {
		t.Fatalf("Spotify's OwnTone left %q after the radio took the speaker", model.state)
	}
}

// Green 29 Nov 16:00–16:09: radio played in Køkkenalrum and was stopped; then
// Spotify started "Last Christmas" there and the family heard nothing: OwnTone
// answered bound-state 409 every 2 s until the watchdog reset the engines.
// Spotify's OwnTone had suspended when the radio took the HomePod and never
// started the new session. After radio play → stop, a Spotify start must
// stream at once (no watchdog, no reset).
func TestRadioStopThenSpotifyStartStreams(t *testing.T) {
	p, radio, model, base := radioOnSpotifyRoom(t, false)
	if _, err := p.execute(context.Background(), radioCommand{ActionID: "a2", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	radio.mu.Lock()
	held := len(radio.selected) != 0 || radio.state != "stop"
	radio.mu.Unlock()
	if held {
		t.Fatal("radio stop kept the speaker")
	}
	model.engineAudio() // Spotify start: the new session's audio reaches the pipe
	if !model.streaming() {
		model.mu.Lock()
		defer model.mu.Unlock()
		t.Fatalf("Spotify start after radio stop does not stream: state=%s session=%t (pair restarts=%d, native-only=%d)", model.state, model.session, model.pairRestarts, model.nativeOnlyRestarts)
	}
	if code := boundStateStatus(t, base); code != http.StatusOK {
		t.Fatalf("bound-state answered %d after the Spotify start", code)
	}
}

// Radio plays in Køkkenalrum and Spotify takes the speaker directly: the
// radio yields and Spotify streams at once.
func TestSpotifyTakeoverFromRadioStreams(t *testing.T) {
	p, _, model, base := radioOnSpotifyRoom(t, false)
	spotifyTakesOver(func(http.ResponseWriter, *http.Request) { model.engineAudio() })(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/api/play?room=r0", strings.NewReader(`{"room_id":"r0"}`)))
	if p.playingOn("r0") {
		t.Fatal("radio kept playing under Spotify")
	}
	if !model.streaming() {
		t.Fatal("Spotify takeover from the radio does not stream")
	}
	if code := boundStateStatus(t, base); code != http.StatusOK {
		t.Fatalf("bound-state answered %d after the takeover", code)
	}
}

// OwnTone may refuse the hand-over's stop (a Native owner still holds the
// transport) and then suspends when the radio takes the HomePod. Radio stop
// then Spotify start must still stream: the Spotify start resumes the
// suspended player at once instead of waiting for the watchdog.
func TestRadioStopThenSpotifyStartResumesSuspendedOwnTone(t *testing.T) {
	p, _, model, base := radioOnSpotifyRoom(t, true)
	if _, err := p.execute(context.Background(), radioCommand{ActionID: "a2", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	model.engineAudio() // ignored: the player is suspended on the pipe
	if model.streaming() {
		t.Fatal("model does not reproduce the suspended player")
	}
	if !resumeSuspendedSpotifyOwnTone(base, func() bool { return true }) {
		t.Fatal("Spotify start did not resume the suspended OwnTone")
	}
	if !model.streaming() {
		t.Fatal("Spotify start after radio stop does not stream")
	}
	if code := boundStateStatus(t, base); code != http.StatusOK {
		t.Fatalf("bound-state answered %d after the Spotify start", code)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if model.pairRestarts != 0 {
		t.Fatal("Spotify's OwnTone was restarted")
	}
}

// Same refused stop, Spotify takes over from the playing radio: the yield
// resumes Spotify's suspended OwnTone, so Spotify streams with no restart.
func TestSpotifyTakeoverFromRadioResumesSuspendedOwnTone(t *testing.T) {
	p, _, model, base := radioOnSpotifyRoom(t, true)
	spotifyTakesOver(func(http.ResponseWriter, *http.Request) { model.engineAudio() })(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/api/play?room=r0", strings.NewReader(`{"room_id":"r0"}`)))
	if p.playingOn("r0") {
		t.Fatal("radio kept playing under Spotify")
	}
	if !model.streaming() {
		t.Fatal("Spotify takeover from the radio does not stream")
	}
	if code := boundStateStatus(t, base); code != http.StatusOK {
		t.Fatalf("bound-state answered %d after the takeover", code)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if model.pairRestarts != 0 {
		t.Fatal("Spotify's OwnTone was restarted")
	}
}

// A playing or stopped OwnTone is never touched by the Spotify-start resume,
// and a session that stopped playing meanwhile is not resumed.
func TestSpotifyStartResumeOnlyTouchesSuspendedPlayer(t *testing.T) {
	for _, tc := range []struct {
		state   string
		playing bool
	}{{"play", true}, {"stop", true}, {"pause", false}} {
		model := &spotifyOwnToneModel{state: tc.state, selected: true}
		server := httptest.NewServer(model.handler(t))
		if resumeSuspendedSpotifyOwnTone(server.URL, func() bool { return tc.playing }) {
			t.Errorf("state %s playing=%t: resumed", tc.state, tc.playing)
		}
		model.mu.Lock()
		if model.state != tc.state {
			t.Errorf("state %s changed to %s", tc.state, model.state)
		}
		model.mu.Unlock()
		server.Close()
	}
}

// The stuck owner itself, as it was left on Green: the HomePod's RTSP session
// closed and OwnTone's reconnection never came back, the player is suspended
// on the pipe and the output deselected, while the engine plays. Re-selecting
// alone only probes (the 16:09:14 re-bind did nothing). The watchdog's re-bind
// must restart the suspended player, so the room heals at ~12 s without an
// engine reset.
func TestWatchdogRebindHealsSuspendedOwnerAfterRTSPReconnect(t *testing.T) {
	oldSettle, oldDir, oldStore := reselectSettle, dataDir, store
	reselectSettle, dataDir = 0, t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() { reselectSettle, dataDir, store = oldSettle, oldDir, oldStore })
	model := &spotifyOwnToneModel{state: "play", selected: true, session: true, volume: 30}
	server := httptest.NewServer(model.handler(t))
	t.Cleanup(server.Close)
	model.otherSenderTookHomePod() // closed RTSP connection; reconnection failed
	model.mu.Lock()
	model.selected = false // the watchdog saw "output is not selected" at 16:09:06
	model.mu.Unlock()
	model.engineAudio() // "Last Christmas": ignored by the suspended player
	if model.streaming() || boundStateStatus(t, server.URL) != http.StatusConflict {
		t.Fatal("model does not reproduce the stuck owner")
	}

	now := time.Unix(1_800_000_000, 0)
	var lines []string
	resets := 0
	w := newRoomWatchdog("r0", watchdogActions{
		observe: func() watchdogObservation {
			obs := watchdogObservation{Active: true, Playing: true, OutputID: "101"}
			devs, ok := fetchOutputsFrom(server.URL)
			obs.Known = ok && len(devs) == 1
			obs.Selected = obs.Known && devs[0].Selected
			obs.State, obs.ProgressMS = owntonePlayerProgress(server.URL)
			return obs
		},
		reselect: func(obs watchdogObservation) bool { return watchdogReselect(server.URL, obs.OutputID) },
		rebind:   func(watchdogObservation) bool { return true },
		resume:   func(obs watchdogObservation) bool { return watchdogResumeOwnTone(server.URL, obs.State) },
		reset:    func() { resets++ },
		now:      func() time.Time { return now },
		logf:     func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
	})
	healedAt := time.Duration(-1)
	for elapsed := time.Duration(0); elapsed <= 40*time.Second; elapsed += watchdogTick {
		w.tick()
		model.tick()
		if healedAt < 0 && model.streaming() {
			healedAt = elapsed
		}
		now = now.Add(watchdogTick)
	}
	if healedAt < 0 || healedAt > 12*time.Second {
		t.Fatalf("stuck owner not healed by 12 s (healed at %v): %v", healedAt, lines)
	}
	if resets != 0 {
		t.Fatalf("healing needed an engine reset: %v", lines)
	}
	if code := boundStateStatus(t, server.URL); code != http.StatusOK {
		t.Fatalf("bound-state still %d after the heal", code)
	}
	if model.volume > startVolumePercent {
		t.Fatalf("healed loud: %d%%", model.volume)
	}
}

// fakeFreshEngine is go-librespot's local API right after an engine reset.
type fakeFreshEngine struct {
	mu          sync.Mutex
	loginAfter  int // /status reads before the stored login completes
	reads       int
	failPlay    map[string]bool
	plays       []map[string]any
	seeks       []int64
	aliases     []string
	stops       int
	playingURI  string
	positionMS  int64
	bindingRoom string
	user        string // who the engine is logged in as
}

func (f *fakeFreshEngine) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/status":
			f.reads++
			if f.reads <= f.loginAfter {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			user := f.user
			if user == "" {
				user = "family"
			}
			st := map[string]any{"username": user, "paused": false, "stopped": f.playingURI == "",
				"alias_binding": map[string]any{"incarnation": "inc", "registry": "reg", "room_id": f.bindingRoom, "ready": true}}
			if f.playingURI != "" {
				st["track"] = map[string]any{"uri": f.playingURI, "position": f.positionMS}
			}
			_ = json.NewEncoder(w).Encode(st)
		case r.Method == http.MethodGet && r.URL.Path == "/player/aliases" && r.URL.RawQuery == "idle_only=1":
			// The engine's idle proof: a fresh engine without a session.
			if f.playingURI != "" || f.bindingRoom == "" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"idle_only": true, "aliases": []any{},
				"binding": map[string]any{"incarnation": "inc", "registry": "reg", "room_id": f.bindingRoom, "ready": true}})
		case r.Method == http.MethodPost && r.URL.Path == "/player/aliases":
			var body aliasSelectionRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.aliases = append(f.aliases, body.RoomID)
			f.bindingRoom = body.RoomID
			_ = json.NewEncoder(w).Encode(map[string]any{"accepted_local": true, "binding": map[string]any{"incarnation": "inc", "registry": "reg", "room_id": body.RoomID, "ready": true}})
		case r.Method == http.MethodPost && r.URL.Path == "/player/play":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.plays = append(f.plays, body)
			uri, _ := body["uri"].(string)
			if f.failPlay[uri] {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if skip, _ := body["skip_to_uri"].(string); skip != "" {
				f.playingURI = skip
			} else {
				f.playingURI = uri
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/seek":
			var body struct {
				Position int64 `json:"position"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.seeks = append(f.seeks, body.Position)
			f.positionMS = body.Position
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/stop":
			f.stops++
			f.playingURI = ""
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected engine request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func fastResume(t *testing.T) {
	t.Helper()
	oldReady, oldPlaying, oldPoll := resumeEngineReadyWait, resumePlayingWait, resumePoll
	resumeEngineReadyWait, resumePlayingWait, resumePoll = 2*time.Second, time.Second, 5*time.Millisecond
	t.Cleanup(func() { resumeEngineReadyWait, resumePlayingWait, resumePoll = oldReady, oldPlaying, oldPoll })
}

const (
	lastChristmas = "spotify:track:2FRnf9qhLbvw8fu4IBXx78"
	xmasPlaylist  = "spotify:playlist:37i9dQZF1DX0Yxoavh5qJV"
)

// Green 29 Nov 16:09:32: the watchdog reset the engines and the room ended
// idle; the family's music was gone. After a reset the fresh engine must play
// the same track, in the same context, from the same position, in the same
// room.
func TestEngineResetResumesTheSamePlayback(t *testing.T) {
	fastResume(t)
	engine := &fakeFreshEngine{loginAfter: 3, bindingRoom: "r6"}
	server := httptest.NewServer(engine.handler(t))
	t.Cleanup(server.Close)
	primary, outputs := resetRooms(t, server.URL)
	snap := playbackSnapshot{RoomID: "r0", ContextURI: xmasPlaylist, TrackURI: lastChristmas, PositionMS: 31_000}
	if outcome, _ := resumePlaybackAfterReset(primary, snap, alwaysWanted); outcome != recoveryResumed {
		t.Fatalf("outcome %q", outcome)
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if len(engine.aliases) != 1 || engine.aliases[0] != "r0" {
		t.Fatalf("room not re-selected before playing: %v", engine.aliases)
	}
	// The fresh engine proves it is idle (no session, no custody): nothing a
	// start could move. It plays only on the room's HomePod: Sofus's (selected
	// before the reset) is deselected before any audio, the kitchen seated at
	// its level first (Green 3 Dec 13:06: a stale selection sounded in Freja's
	// room).
	outputs.mu.Lock()
	if !outputs.selected["101"] || outputs.selected["106"] || strings.Join(outputs.effects, "|") != "level 101|select 101" {
		t.Errorf("outputs %v effects %v, want the kitchen's HomePod alone at its level", outputs.selected, outputs.effects)
	}
	outputs.mu.Unlock()
	if len(engine.plays) != 1 || engine.plays[0]["uri"] != xmasPlaylist || engine.plays[0]["skip_to_uri"] != lastChristmas || engine.plays[0]["paused"] != false {
		t.Fatalf("not the same context and track: %v", engine.plays)
	}
	if len(engine.seeks) != 1 || engine.seeks[0] != 31_000 {
		t.Fatalf("position not restored: %v", engine.seeks)
	}
	if engine.stops != 0 {
		t.Fatal("a resumed room was stopped")
	}
}

// An unresolvable context still resumes the same track; if even that cannot
// play, the engine is stopped and the outcome is an honest "stopped".
func TestEngineResetFallsBackToTheTrackThenStopsHonestly(t *testing.T) {
	fastResume(t)
	engine := &fakeFreshEngine{bindingRoom: "r0", failPlay: map[string]bool{xmasPlaylist: true}}
	server := httptest.NewServer(engine.handler(t))
	t.Cleanup(server.Close)
	primary, _ := resetRooms(t, server.URL)
	snap := playbackSnapshot{RoomID: "r0", ContextURI: xmasPlaylist, TrackURI: lastChristmas, PositionMS: 500}
	if outcome, _ := resumePlaybackAfterReset(primary, snap, alwaysWanted); outcome != recoveryResumed {
		t.Fatalf("track fallback outcome %q", outcome)
	}
	engine.mu.Lock()
	if len(engine.plays) != 2 || engine.plays[1]["uri"] != lastChristmas || len(engine.seeks) != 0 || len(engine.aliases) != 0 {
		engine.mu.Unlock()
		t.Fatalf("fallback plays=%v seeks=%v aliases=%v", engine.plays, engine.seeks, engine.aliases)
	}
	engine.mu.Unlock()

	dead := &fakeFreshEngine{bindingRoom: "r0", failPlay: map[string]bool{xmasPlaylist: true, lastChristmas: true}}
	deadServer := httptest.NewServer(dead.handler(t))
	t.Cleanup(deadServer.Close)
	deadPrimary := *primary
	deadPrimary.Librespot = deadServer.URL
	if outcome, _ := resumePlaybackAfterReset(&deadPrimary, snap, alwaysWanted); outcome != recoveryStopped {
		t.Fatalf("impossible resume outcome %q", outcome)
	}
	dead.mu.Lock()
	defer dead.mu.Unlock()
	if dead.stops != 1 {
		t.Fatalf("impossible resume left the engine unstopped: stops=%d", dead.stops)
	}
	recordRoomRecovery("r0", recoveryStopped, "resume_failed")
	if got := lastRoomRecovery("r0"); got == nil || got.State != recoveryStopped || got.Reason != "resume_failed" {
		t.Fatalf("panel state %+v", got)
	}
}

// The snapshot reads the playing track and position from the engine and the
// context from the engine's own playback events; a Web API context that the
// engine cannot resolve is not replayed.
func TestPlaybackSnapshotUsesEngineStateAndEventContext(t *testing.T) {
	engine := &fakeFreshEngine{bindingRoom: "r0", playingURI: lastChristmas, positionMS: 42_000}
	server := httptest.NewServer(engine.handler(t))
	t.Cleanup(server.Close)
	var live glLive
	live.applyEvent("playing", map[string]any{"context_uri": xmasPlaylist, "uri": lastChristmas})
	snap, ok := capturePlaybackSnapshot(server.URL, &live, "r0")
	if !ok || snap != (playbackSnapshot{RoomID: "r0", ContextURI: xmasPlaylist, TrackURI: lastChristmas, PositionMS: 42_000,
		Account: canonicalUsernameDigest("family")}) {
		t.Fatalf("snapshot %+v ok=%t", snap, ok)
	}
	live.applyEvent("playing", map[string]any{"context_uri": "spotify:webapi:1214vv6oMGPbkbKdqbEioy"})
	if snap, _ := capturePlaybackSnapshot(server.URL, &live, "r0"); snap.ContextURI != "" {
		t.Fatalf("unresolvable context replayed: %q", snap.ContextURI)
	}
}

// The production watchdog reset (productionWatchdogActions) snapshots the
// playing track, replaces the engine pair and continues that playback; the
// outcome reaches /api/state as recovery "resumed".
func TestWatchdogResetWiringResumesMusic(t *testing.T) {
	fastResume(t)
	oldHook := replaceEnginesHook
	t.Cleanup(func() { replaceEnginesHook = oldHook })
	engine := &fakeFreshEngine{bindingRoom: "r0", playingURI: lastChristmas, positionMS: 31_000}
	server := httptest.NewServer(engine.handler(t))
	t.Cleanup(server.Close)
	primary, _ := resetRooms(t, server.URL)
	replaced := make(chan bool, 1)
	replaceEnginesHook = func(_ *roomRuntime, pair bool) bool {
		engine.mu.Lock()
		engine.playingURI, engine.positionMS, engine.reads, engine.loginAfter = "", 0, 0, 2 // fresh, idle, logging in
		engine.mu.Unlock()
		replaced <- pair
		return true
	}
	roomRecoveries.Lock()
	roomRecoveries.byRoom = nil
	roomRecoveries.Unlock()
	rt := &roomRuntime{room: primary}
	rt.live.set(glStatus{Active: true, SelAlias: 1, AliasBinding: &aliasBinding{Incarnation: "inc", Registry: "reg", RoomID: "r0", Ready: true}})
	rt.live.applyEvent("playing", map[string]any{"context_uri": xmasPlaylist, "uri": lastChristmas})
	productionWatchdogActions(rt).reset()
	if pair := <-replaced; !pair {
		t.Fatal("reset replaced only Native")
	}
	for deadline := time.Now().Add(3 * time.Second); lastRoomRecovery("r0") == nil && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if got := lastRoomRecovery("r0"); got == nil || got.State != recoveryResumed {
		t.Fatalf("recovery %+v", got)
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.playingURI != lastChristmas || engine.positionMS != 31_000 {
		t.Fatalf("music not resumed: %q at %d ms", engine.playingURI, engine.positionMS)
	}
}

// OwnTone answers a plain stop under a Native owner with 204 without stopping
// (plain-stop-idempotent-owntone.patch): the hand-over only says the player
// stopped when its state says so.
func TestOwnToneStopReportsTheStateNotTheAnswer(t *testing.T) {
	for _, held := range []bool{false, true} {
		model := &spotifyOwnToneModel{state: "pause", refuseStop: held}
		server := httptest.NewServer(model.handler(t))
		stopped := owntoneStop(server.URL)
		server.Close()
		if stopped == held {
			t.Fatalf("held=%v: owntoneStop=%v", held, stopped)
		}
		if model.stopAttempts != 1 {
			t.Fatalf("held=%v: %d stop requests, want 1", held, model.stopAttempts)
		}
	}
}
