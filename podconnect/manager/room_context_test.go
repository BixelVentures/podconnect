package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	listAlbum  = "spotify:album:4aawyAB9vmqN3uQ7FjRGTy"
	listSong   = "spotify:track:0000000000000000000001"
	secondSong = "spotify:track:0000000000000000000002"
	autoRadio  = "spotify:station:playlist:37i9dQZF1DX0Yxoavh5qJV"
)

// contextFixture is a supervised speaker whose engine plays what the test says, with its events.
type contextFixture struct {
	*roomsEventFixture
	rt      *roomRuntime
	source  glSource
	user    string
	process string
	track   string
	stopped bool
}

func newContextFixture(t *testing.T) *contextFixture {
	t.Helper()
	f := &contextFixture{roomsEventFixture: newRoomsEventFixture(t), user: "nora", process: "one"}
	old := mgr
	mgr = newRoomManager(store)
	t.Cleanup(func() { mgr = old })
	f.rt = &roomRuntime{room: primaryRoom(), stop: make(chan struct{})}
	mgr.runtimes["r0"] = f.rt
	f.connect(f.rt.live.beginRun(f.rt.stop))
	return f
}

func (f *contextFixture) connect(run glSource) { f.source, _ = f.rt.live.beginPhase(run) }

func (f *contextFixture) reconnect() {
	f.rt.live.retirePhase(f.source)
	f.connect(glSource{run: f.source.run, stop: f.source.stop})
}

// engine makes the engine answer /status with this song; "" is an engine that holds none.
func (f *contextFixture) engine(track string) {
	f.track = track
	status := map[string]any{"username": f.user, "volume": 40, "volume_steps": 100, "paused": false, "stopped": f.stopped,
		"selected_alias_id": 1, "alias_binding": map[string]any{"incarnation": f.process, "registry": "reg", "room_id": "r0", "ready": true}}
	if track != "" {
		status["track"] = map[string]any{"uri": track, "name": "Song", "artist_names": []string{"Artist"}}
	}
	raw, _ := json.Marshal(status)
	f.set(string(raw), "")
}

func (f *contextFixture) poll() { f.rt.live.refreshStatus(f.source, "http://localhost:3678") }

func (f *contextFixture) event(typ, context, track string) {
	f.rt.live.applySourceEvent(f.source, typ, map[string]any{"context_uri": context, "uri": track, "play_origin": "x"})
}

// start is a song that begins from a list: the engine says it will, loads it and plays it.
func (f *contextFixture) start(context, track string) {
	f.engine("")
	f.event("will_play", context, track)
	f.engine(track)
	f.event("playing", context, track)
	f.poll()
}

func (f *contextFixture) want(t *testing.T, when, context string, autoplay bool) {
	t.Helper()
	rows := roomRows(httptest.NewRequest(http.MethodGet, "/api/rooms", nil), false)
	for _, row := range rows {
		uri, auto := row.ContextURI, row.ContextAutoplay
		if row.ID != "r7" {
			if uri != "" || auto {
				t.Fatalf("%s: %s, which does not play, has a list: %q %t", when, row.ID, uri, auto)
			}
			continue
		}
		if uri != context || auto != autoplay {
			t.Fatalf("%s: context %q autoplay %t, want %q %t", when, uri, auto, context, autoplay)
		}
	}
}

func TestTheRoomSaysWhichListItsMusicComesFrom(t *testing.T) {
	for name, tc := range map[string]struct {
		context, want string
		autoplay      bool
	}{
		"playlist":        {xmasPlaylist, xmasPlaylist, false},
		"album":           {listAlbum, listAlbum, false},
		"spotify's own":   {autoRadio, "", true},
		"songs, no list":  {"spotify:webapi:1214vv6oMGPbkbKdqbEioy", "", false},
		"one song":        {listSong, "", false},
		"artist":          {"spotify:artist:4aawyAB9vmqN3uQ7FjRGTy", "", false},
		"liked songs":     {"spotify:user:nora:collection", "", false},
		"nothing":         {"", "", false},
		"not a list's id": {"spotify:playlist:short", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newContextFixture(t)
			f.start(xmasPlaylist, listSong)
			f.start(tc.context, secondSong)
			f.want(t, name, tc.want, tc.autoplay)
			w := httptest.NewRecorder()
			roomsStateHandler(w, roomsGet(""))
			body := w.Body.String()
			if strings.Contains(body, `"context_uri"`) != (tc.want != "") || strings.Contains(body, `"context_autoplay"`) != tc.autoplay {
				t.Fatalf("a field that says nothing is left out: %s", body)
			}
		})
	}
}

// A song somebody queued plays in the middle of the list, and the list goes on after it. When it ends Spotify goes on.
func TestAQueuedSongKeepsTheListAndAutoplayReplacesIt(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	f.start(xmasPlaylist, lastChristmas) // queued: the engine keeps its context
	f.want(t, "queued song", xmasPlaylist, false)
	f.event("seek", xmasPlaylist, lastChristmas)
	f.rt.live.applySourceEvent(f.source, "shuffle_context", map[string]any{"value": true})
	f.event("paused", xmasPlaylist, lastChristmas)
	f.want(t, "shuffled, sought and paused", xmasPlaylist, false)
	f.event("not_playing", xmasPlaylist, lastChristmas)
	f.start(autoRadio, secondSong)
	f.want(t, "the list ended", "", true)
	f.start(xmasPlaylist, secondSong)
	f.want(t, "the same song from the list again", xmasPlaylist, false)
}

// A song or two is started where a list played: recovery still knows the last list it can load (as before), the wall
// is told of none.
func TestASongWithoutAListLeavesRecoveryItsContext(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	f.start("", secondSong)
	f.want(t, "song without a list", "", false)
	if got := f.rt.live.playbackContext(); got != xmasPlaylist {
		t.Fatalf("recovery's context %q", got)
	}
}

// A start through Speakers has no will_play: the engine answers with the new song before it says where it is from.
func TestANewSongIsNeverShownFromTheOldList(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	f.engine(secondSong)
	f.want(t, "new song, no word of its list", "", false)
	f.poll()
	f.want(t, "still no word", "", false)
	f.event("playing", listAlbum, secondSong)
	f.want(t, "its list", listAlbum, false)
	f.event("will_play", xmasPlaylist, listSong)
	f.want(t, "the next song's list on the old song", "", false)
}

// Spotify plays another edition of a song: /status names that one, the event the song in the list.
func TestAnotherEditionOfTheSongKeepsItsList(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	f.engine("")
	f.event("will_play", xmasPlaylist, lastChristmas)
	f.engine(secondSong)
	f.event("playing", xmasPlaylist, lastChristmas)
	seen := roomsRevision(roomRows(roomsGet(""), false))
	time.AfterFunc(50*time.Millisecond, f.poll)
	w := httptest.NewRecorder()
	if serveRoomsWait(w, roomsGet(""), seen, 2*time.Second); w.Code != 200 {
		t.Fatalf("the list was not told: %d", w.Code)
	}
	f.want(t, "another edition", xmasPlaylist, false)
	f.event("paused", xmasPlaylist, lastChristmas)
	f.want(t, "paused", xmasPlaylist, false)
}

func TestTheListIsForgottenWhenItMayNoLongerBeTrue(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*contextFixture)
		want   string
	}{
		"events lost, same song": {func(f *contextFixture) { f.reconnect(); f.poll() }, xmasPlaylist},
		"events lost, next song": {func(f *contextFixture) { f.reconnect(); f.engine(secondSong); f.poll() }, ""},
		"another account":        {func(f *contextFixture) { f.user = "emil"; f.engine(f.track) }, ""},
		"another account, read": {func(f *contextFixture) {
			f.user = "emil"
			f.engine(f.track)
			f.poll()
			f.user = "nora"
			f.engine(f.track)
		}, ""},
		"a new engine": {func(f *contextFixture) { f.reconnect(); f.process = "two"; f.engine(f.track); f.poll() }, ""},
		"Speakers restarts": {func(f *contextFixture) {
			f.rt.live.retireRun(f.source)
			f.connect(f.rt.live.beginRun(f.rt.stop))
			f.poll()
		}, ""},
		"stopped, then the same song": {func(f *contextFixture) { f.event("stopped", "", ""); f.poll() }, ""},
		"moved to a phone and back":   {func(f *contextFixture) { f.event("inactive", "", ""); f.poll() }, ""},
		"stopped, the event was lost": {func(f *contextFixture) {
			f.stopped = true
			f.engine(f.track)
			f.poll()
			f.stopped = false
			f.engine(f.track)
		}, ""},
		"one unanswered read": {func(f *contextFixture) {
			f.set("not json", "")
			f.poll()
			f.engine(f.track)
			f.poll()
		}, xmasPlaylist},
	} {
		t.Run(name, func(t *testing.T) {
			f := newContextFixture(t)
			f.start(xmasPlaylist, listSong)
			f.want(t, "before", xmasPlaylist, false)
			tc.change(f)
			f.want(t, name, tc.want, false)
		})
	}
}

// Somebody logs in from a phone and starts a list before Speakers has read who it is.
func TestAStartByAnotherAccountShowsItsListAtOnce(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	f.user, f.process = "emil", "two"
	f.start(listAlbum, secondSong)
	f.want(t, "the new account's list", listAlbum, false)
	f.poll()
	f.want(t, "read again", listAlbum, false)
}

// A song starts while the old engine state is still on its way: the late answer says nothing about the new song.
func TestALateAnswerDoesNotTakeTheNewSongsList(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	f.stopped = true
	f.engine(listSong)
	engine := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		http.DefaultTransport = engine
		late, err := engine.RoundTrip(r)
		f.stopped = false
		f.engine(secondSong)
		f.event("playing", listAlbum, secondSong)
		return late, err
	})
	f.poll()
	f.want(t, "a late answer", listAlbum, false)
}

func TestStoppedOrRadioHasNoList(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	f.stopped = true
	f.engine(listSong)
	f.want(t, "stopped", "", false)
	f.stopped = false
	f.engine(listSong)
	old := radioOwner
	t.Cleanup(func() { radioOwner = old })
	radioOwner = newRadioPlayer(radioPlayerConfig{Root: t.TempDir()})
	radioOwner.state = radioState{State: "playing", SourceKind: "radio", StationID: "p3", TargetID: "r7"}
	f.want(t, "radio", "", false)
}

// The same song goes on from another list: nothing but the list changes, and the waiting wall hears it.
func TestAWaitingReadHearsThatOnlyTheListChanged(t *testing.T) {
	f := newContextFixture(t)
	f.start(xmasPlaylist, listSong)
	seen := roomsRevision(roomRows(roomsGet(""), false))
	for _, next := range []struct {
		context, field string
	}{{listAlbum, `"context_uri":"` + listAlbum + `"`}, {autoRadio, `"context_autoplay":true`}} {
		time.AfterFunc(50*time.Millisecond, func() { f.event("playing", next.context, listSong) })
		w := httptest.NewRecorder()
		if serveRoomsWait(w, roomsGet(""), seen, 2*time.Second); w.Code != 200 || !strings.Contains(w.Body.String(), next.field) {
			t.Fatalf("%s: %d %s", next.context, w.Code, w.Body.String())
		}
		seen = w.Header().Get(roomsRevisionHeader)
	}
}

// A song added from a phone changes nothing the room shows, so the room says that its queue is another now.
func TestTheRoomSaysThatItsQueueChanged(t *testing.T) {
	f := newContextFixture(t)
	mark := func() string {
		t.Helper()
		found := ""
		for _, row := range roomRows(httptest.NewRequest(http.MethodGet, "/api/rooms", nil), false) {
			if row.QueueMark != "" && row.ID != "r7" {
				t.Fatal("a room that does not play has a queue", row.ID)
			}
			found += row.QueueMark
		}
		return found
	}
	f.start(xmasPlaylist, listSong)
	if mark() != "" {
		t.Fatal("an engine that never tells of its queue is trusted to")
	}
	seen := map[string]bool{"": true}
	next := func(when string) {
		t.Helper()
		now := mark()
		if seen[now] || now != mark() {
			t.Fatal(when, now)
		}
		seen[now] = true
	}
	rows := roomRows(httptest.NewRequest(http.MethodGet, "/api/rooms", nil), false)
	before, answered := roomsRevision(rows), f.rt.live.answered
	f.event("queue", "", "")
	next("added")
	if roomsRevision(roomRows(httptest.NewRequest(http.MethodGet, "/api/rooms", nil), false)) == before {
		t.Fatal("whoever waits for a change of the rooms is not told")
	}
	if f.rt.live.answered != answered {
		t.Fatal("the song that plays was forgotten")
	}
	f.want(t, "the list stays", xmasPlaylist, false)
	f.event("queue", "", "")
	next("added again")
	f.reconnect() // a change may have been missed meanwhile
	f.poll()
	next("the engine came back")
}
