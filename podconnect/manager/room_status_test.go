package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// After move_existing_session routes the r0 Spotify session to r7's HomePod,
// /api/rooms must name r7 as playing (with r7's own output volume), not r0.
// roomsRead serves /api/rooms against a fake engine status, OwnTone outputs and OwnTone
// player state, and returns the rows by room id.
func roomsRead(t *testing.T, glStatusBody, outputs, playerState string) map[string]roomInfo {
	t.Helper()
	return roomsReadFrom(t, func() string { return glStatusBody }, outputs, playerState)
}

func roomsReadFrom(t *testing.T, status func() string, outputs, playerState string) map[string]roomInfo {
	t.Helper()
	oldDir, oldStore, oldTransport := dataDir, store, http.DefaultTransport
	dataDir = t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() { dataDir, store, http.DefaultTransport = oldDir, oldStore, oldTransport })
	rooms := `{"next_idx":8,"rooms":[` +
		`{"id":"r0","idx":0,"name":"Køkkenalrum","homepod_name":"Køkken HomePod","homepod_id":"101","released":false},` +
		`{"id":"r6","idx":6,"name":"Sofuss","homepod_name":"Sofuss HomePod","homepod_id":"47226606268305","released":false},` +
		`{"id":"r7","idx":7,"name":"Frejas","homepod_name":"Frejas HomePod","homepod_id":"226915153478190","released":false}]}`
	if err := os.WriteFile(filepath.Join(dataDir, "rooms.json"), []byte(rooms), 0o644); err != nil {
		t.Fatal(err)
	}
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{}`
		switch {
		case r.URL.Host == "localhost:3678" && r.URL.Path == "/status":
			body = status()
		case r.URL.Host == "localhost:3689" && r.URL.Path == "/api/outputs":
			body = outputs
		case r.URL.Host == "localhost:3689" && r.URL.Path == "/api/player":
			body = `{"state":"` + playerState + `"}`
		case r.Method != http.MethodGet:
			t.Errorf("rooms read sent %s %s", r.Method, r.URL)
		default:
			return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	rec := httptest.NewRecorder()
	roomsStateHandler(rec, httptest.NewRequest(http.MethodGet, "/api/rooms", nil))
	var got struct {
		Rooms []roomInfo `json:"rooms"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || len(got.Rooms) != 3 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	byID := map[string]roomInfo{}
	for _, r := range got.Rooms {
		byID[r.ID] = r
	}
	return byID
}

const (
	playingEngine = `{"username":"u","volume":40,"volume_steps":100,"paused":false,"stopped":false,` +
		`"selected_alias_id":1,"track":{"uri":"spotify:track:abc","name":"Song","artist_names":["Artist"],` +
		`"album_name":"Album","album_cover_url":"https://i.scdn.co/image/x","position":61000,"duration":200000}}`
	frejaSelected = `{"outputs":[` +
		`{"id":"101","name":"Køkken HomePod","type":"AirPlay 2","selected":false,"volume":30},` +
		`{"id":"47226606268305","name":"Sofuss HomePod","type":"AirPlay 2","selected":false,"volume":12},` +
		`{"id":"226915153478190","name":"Frejas HomePod","type":"AirPlay 2","selected":true,"volume":8}]}`
	noneSelected = `{"outputs":[` +
		`{"id":"101","name":"Køkken HomePod","type":"AirPlay 2","selected":false,"volume":30},` +
		`{"id":"47226606268305","name":"Sofuss HomePod","type":"AirPlay 2","selected":false,"volume":12},` +
		`{"id":"226915153478190","name":"Frejas HomePod","type":"AirPlay 2","selected":false,"volume":8}]}`
)

// After move_existing_session routes the r0 Spotify session to r7's HomePod,
// /api/rooms must name r7 as playing (with r7's own output volume), not r0.
func TestRoomsReportTheRoomThatActuallyOutputsAfterMove(t *testing.T) {
	byID := roomsRead(t, playingEngine, frejaSelected, "play")
	r7 := byID["r7"]
	if !r7.Playing || r7.Volume != 8 || r7.NowPlaying != "Artist — Song" || r7.Source != "spotify" || r7.State != "playing" {
		t.Fatalf("r7 should be the playing room: %+v", r7)
	}
	want := roomTrack{URI: "spotify:track:abc", Title: "Song", Artists: []string{"Artist"}, Album: "Album",
		ArtworkURL: "https://i.scdn.co/image/x", PositionMS: 61000, DurationMS: 200000}
	if r7.Track == nil || r7.Track.URI != want.URI || r7.Track.ArtworkURL != want.ArtworkURL ||
		r7.Track.PositionMS != want.PositionMS || r7.Track.DurationMS != want.DurationMS || r7.Track.Album != want.Album {
		t.Fatalf("r7 track: %+v", r7.Track)
	}
	if byID["r0"].Track != nil || byID["r6"].Track != nil {
		t.Fatal("only the playing room carries the track")
	}
	if byID["r0"].Playing || byID["r0"].NowPlaying != "" || byID["r0"].Volume != 30 || byID["r0"].State != "idle" {
		t.Fatalf("r0 must not report the moved session: %+v", byID["r0"])
	}
	if byID["r6"].Playing || byID["r6"].Volume != 12 {
		t.Fatalf("r6: %+v", byID["r6"])
	}
}

// Green 12 Nov: /api/rooms said r6 played while Sofus's HomePod was silent. The
// engine playing is not enough: OwnTone must play to the room's selected HomePod.
func TestRoomIsNotPlayingWhileItsHomePodIsSilent(t *testing.T) {
	for name, tc := range map[string]struct{ outputs, player string }{
		"owntone stopped":    {frejaSelected, "stop"},
		"owntone paused":     {frejaSelected, "pause"},
		"no output selected": {noneSelected, "play"},
	} {
		t.Run(name, func(t *testing.T) {
			for id, row := range roomsRead(t, playingEngine, tc.outputs, tc.player) {
				if row.Playing {
					t.Fatalf("%s reports playing with a silent HomePod: %+v", id, row)
				}
			}
		})
	}
	byID := roomsRead(t, playingEngine, frejaSelected, "stop")
	if byID["r7"].Source != "spotify" || byID["r7"].State != "connecting" {
		t.Fatalf("Spotify plays but the HomePod is silent: %+v", byID["r7"])
	}
}

func TestPausedSpotifyRoomIsPausedNotPlaying(t *testing.T) {
	paused := strings.Replace(playingEngine, `"paused":false`, `"paused":true`, 1)
	r7 := roomsRead(t, paused, frejaSelected, "pause")["r7"]
	if r7.Playing || r7.Source != "spotify" || r7.State != "paused" || r7.NowPlaying != "Artist — Song" {
		t.Fatalf("paused room: %+v", r7)
	}
}

func TestRadioRoomReportsRadioAsItsSource(t *testing.T) {
	radioOwner.mu.Lock()
	old := radioOwner.state
	radioOwner.state.SourceKind, radioOwner.state.State, radioOwner.state.TargetID = "radio", "playing", "r6"
	radioOwner.mu.Unlock()
	t.Cleanup(func() {
		radioOwner.mu.Lock()
		radioOwner.state = old
		radioOwner.mu.Unlock()
	})
	stopped := `{"username":"u","stopped":true}`
	byID := roomsRead(t, stopped, noneSelected, "stop")
	if r6 := byID["r6"]; !r6.Playing || r6.Source != "radio" || r6.State != "playing" {
		t.Fatalf("r6 plays radio: %+v", r6)
	}
	if r0 := byID["r0"]; r0.Playing || r0.State != "idle" {
		t.Fatalf("r0: %+v", r0)
	}
}

// Green 8 Dec: radio played in Køkkenalrum at the owner's 35 while the room row
// (and so HA's slider) reported Spotify's idle output volume (8) on the primary
// OwnTone. While the radio plays the row reports the radio's level; once it
// stops, the row reports the Spotify output's volume again.
func TestRadioRoomReportsTheRadiosVolume(t *testing.T) {
	setRadio := func(source, state, target string, volume *int) {
		radioOwner.mu.Lock()
		radioOwner.state.SourceKind, radioOwner.state.State, radioOwner.state.TargetID = source, state, target
		radioOwner.state.VolumePercent = volume
		radioOwner.mu.Unlock()
	}
	radioOwner.mu.Lock()
	old := radioOwner.state
	radioOwner.mu.Unlock()
	t.Cleanup(func() {
		radioOwner.mu.Lock()
		radioOwner.state = old
		radioOwner.mu.Unlock()
	})
	stopped := `{"username":"u","stopped":true}`
	for _, level := range []int{35, 12, 60} { // start level, a drag down, a drag up
		v := level
		setRadio("radio", "playing", "r0", &v)
		byID := roomsRead(t, stopped, noneSelected, "stop")
		if r0 := byID["r0"]; r0.Source != "radio" || r0.Volume != level {
			t.Fatalf("radio at %d: row reports %+v", level, r0)
		}
		if r6 := byID["r6"]; r6.Volume != 12 {
			t.Fatalf("another room took the radio's level: %+v", r6)
		}
	}
	// After a move to r7 the radio's level follows the radio to r7.
	v := 40
	setRadio("radio", "playing", "r7", &v)
	byID := roomsRead(t, stopped, noneSelected, "stop")
	if byID["r7"].Volume != 40 || byID["r0"].Volume != 30 {
		t.Fatalf("after move: r0 %+v r7 %+v", byID["r0"], byID["r7"])
	}
	// Radio stopped, Spotify plays in r7 again: Spotify's output volume.
	setRadio("none", "stopped", "", nil)
	byID = roomsRead(t, playingEngine, frejaSelected, "play")
	if r7 := byID["r7"]; r7.Source != "spotify" || r7.Volume != 8 {
		t.Fatalf("Spotify after radio: %+v", r7)
	}
	if byID["r0"].Volume != 30 {
		t.Fatalf("r0 after radio: %+v", byID["r0"])
	}
}

func TestActiveRouteFallsBackToSelectedAlias(t *testing.T) {
	rooms := radioRooms()
	gl := glStatus{Active: true, SelAlias: 3}
	if got := activeRouteRoomID(rooms, nil, gl); got != "r7" {
		t.Fatalf("alias fallback %q", got)
	}
	devs := []device{{ID: "101", Name: "Køkken HomePod", Selected: true}, {ID: "107", Name: "Frejas HomePod", Selected: true}}
	if got := activeRouteRoomID(rooms, devs, gl); got != "r7" {
		t.Fatalf("ambiguous selection must prefer the engine's alias: %q", got)
	}
	devs[1].Selected = false
	if got := activeRouteRoomID(rooms, devs, gl); got != "r0" {
		t.Fatalf("selected output wins over a stale alias: %q", got)
	}
}

// PodView shows "anden konto" only from a real comparison: the Spotify room carries the
// digest of the engine's logged-in username (never the raw name); other rooms carry none.
func TestSpotifyRoomCarriesEngineAccountDigestOnly(t *testing.T) {
	byID := roomsRead(t, playingEngine, frejaSelected, "play")
	if got, want := byID["r7"].AccountSHA256, canonicalUsernameDigest("u"); got == "" || got != want {
		t.Fatalf("r7 account digest = %q, want %q", got, want)
	}
	if byID["r0"].AccountSHA256 != "" || byID["r6"].AccountSHA256 != "" {
		t.Fatal("idle rooms must not claim an account")
	}
	idle := roomsRead(t, `{}`, noneSelected, "stop")
	for id, row := range idle {
		if row.AccountSHA256 != "" {
			t.Fatalf("%s without a session claims an account", id)
		}
	}
}

// A playing OwnTone player and a selected route can still discard every packet.
// Keep the track visible while connecting, but never borrow another output's state.
func TestRoomsPlayingRequiresEmissionOnBoundOutput(t *testing.T) {
	for _, word := range []string{"none", "gated", "starting", "unowned", "failed", "route_lost", "open"} {
		t.Run(word, func(t *testing.T) {
			outputs := strings.Replace(frejaSelected, `"selected":true`, `"selected":true,"emission":"`+word+`"`, 1)
			outputs = strings.Replace(outputs, `"selected":false`, `"selected":false,"emission":"open"`, 1)
			got := roomsRead(t, playingEngine, outputs, "play")["r7"]
			want := "connecting"
			if word == "open" {
				want = "playing"
			}
			if got.Playing != (word == "open") || got.State != want || got.Source != "spotify" || got.Track == nil {
				t.Fatalf("emission %s: playing=%t state=%s source=%s track=%t", word, got.Playing, got.State, got.Source, got.Track != nil)
			}
		})
	}
}

func TestRoomsPlayingRejectsSameNameWithDifferentOutputID(t *testing.T) {
	outputs := strings.Replace(frejaSelected, `"id":"226915153478190"`, `"id":"909","emission":"open"`, 1)
	for id, got := range roomsRead(t, playingEngine, outputs, "play") {
		if got.Playing || got.State == "playing" {
			t.Fatalf("different HomePod with the same name reported playing in %s", id)
		}
	}
}

// A Spotify alias outlives the HomePod's _airplay advertisement. A stale
// same-name output or the same id on _raop cannot replace that HomePod.
func TestRoomAvailabilityFollowsOnlyBoundAirPlayOutput(t *testing.T) {
	for name, outputs := range map[string]string{
		"ambiguous": strings.Replace(noneSelected, `{"outputs":[`, `{"outputs":[{"id":"226915153478190","type":"AirPlay 2"},`, 1),
		"missing":   strings.Replace(noneSelected, `,{"id":"226915153478190","name":"Frejas HomePod","type":"AirPlay 2","selected":false,"volume":8}`, "", 1),
		"same name": strings.Replace(noneSelected, "226915153478190", "909", 1),
		"only RAOP": strings.Replace(noneSelected, `"Frejas HomePod","type":"AirPlay 2"`, `"Frejas HomePod","type":"AirPlay 1"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			rows := roomsRead(t, `{}`, outputs, "stop")
			got := rows["r7"]
			if !got.OwntoneUp || !got.OutputMissing || got.Playing || got.Volume != -1 || got.HomepodID != "226915153478190" ||
				!got.Alias || rows["r0"].OutputMissing || rows["r6"].OutputMissing {
				t.Fatalf("missing HomePod or wrong peers: %+v", rows)
			}
			// A changed display name and unknown volume are no reason to lose the bound output.
			back := strings.Replace(noneSelected, `"Frejas HomePod","type":"AirPlay 2","selected":false,"volume":8`, `"Renamed","type":"AirPlay 2","selected":false`, 1)
			found := roomsRead(t, `{}`, back, "stop")["r7"]
			if !found.OwntoneUp || found.OutputMissing || found.HomepodID != got.HomepodID || found.Volume != -1 || found.Playing ||
				roomsRevision([]roomInfo{got}) == roomsRevision([]roomInfo{found}) {
				t.Fatalf("rediscovery not visible on the same room: %+v", found)
			}
		})
	}
}

// A start can change the engine between two /status replies. A row must not name
// a different account's song or wait on another startup to display the first one.
func TestRoomUsesOneStatusSnapshotAcrossTrackChange(t *testing.T) {
	reads := 0
	status := func() string {
		reads++
		if reads == 1 {
			return playingEngine
		}
		return `{"username":"other","paused":true,"track":{"uri":"spotify:track:new","name":"Other"}}`
	}
	room := roomsReadFrom(t, status, frejaSelected, "play")["r7"]
	if reads != 1 || room.State != "playing" || room.AccountSHA256 != canonicalUsernameDigest("u") ||
		room.NowPlaying != "Artist — Song" || room.Track == nil || room.Track.URI != "spotify:track:abc" {
		t.Fatalf("engine reads=%d, playing=%t, label=%q, track=%+v", reads, room.Playing, room.NowPlaying, room.Track)
	}
}
