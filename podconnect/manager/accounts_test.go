package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// accountsEngine is the engine's two account endpoints and its status.
type accountsEngine struct {
	user, next string
	status     int
	down       bool
	calls      []string
}

func (e *accountsEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/status" {
		_ = json.NewEncoder(w).Encode(map[string]any{"username": e.user})
		return
	}
	body, _ := io.ReadAll(r.Body)
	e.calls = append(e.calls, r.Method+" "+r.URL.Path+" "+string(body))
	if e.status != 0 {
		w.WriteHeader(e.status)
		_, _ = w.Write([]byte(`{"error":"login_rejected"}`))
		return
	}
	if r.URL.Path == "/accounts/login" {
		e.user = e.next
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"account_sha256": canonicalUsernameDigest(e.user), "saved": []string{}, "persisted": true, "ready": true})
}

func accountsFixture(t *testing.T) (*accountsEngine, *desiredStore) {
	t.Helper()
	_, _, desired := healFixture(t)
	engine := &accountsEngine{user: "nora", next: "emil"}
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "localhost:3678" {
			t.Errorf("changing account touched %s %s", r.Method, r.URL)
		}
		if engine.down && r.Method == http.MethodPost {
			return nil, io.ErrUnexpectedEOF
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w.Result(), nil
	})
	return engine, desired
}

func postAccounts(path, kind, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", kind)
	w := httptest.NewRecorder()
	accountsHandler(w, r)
	return w
}

const loginEmil = `{"account_sha256":"emil"}`

// The change is the family's own choice: neither a heal in flight nor the reconciler starts the last account's music on
// the new one, and the radio in another room is left alone.
func TestChangingAccountEndsTheLastAccountsMusicEverywhere(t *testing.T) {
	engine, desired := accountsFixture(t)
	desired.command("r6", sourceRadio, true, "family")
	gen := userCommandGen("r0")
	reply := postAccounts("/api/accounts/login", "application/json", loginEmil)
	if reply.Code != 200 || !strings.Contains(reply.Body.String(), canonicalUsernameDigest("emil")) {
		t.Fatalf("%d %s", reply.Code, reply.Body)
	}
	if len(engine.calls) != 1 || engine.calls[0] != "POST /accounts/login "+loginEmil {
		t.Fatalf("engine got %v", engine.calls)
	}
	if ok, why := healStillWanted(healSnap(), gen, nil); ok || why != "user_command" {
		t.Fatalf("a heal may still start the last account's song: %s", why)
	}
	if d := desired.get("r0"); d.Playing {
		t.Fatalf("still wanted: %s", d)
	}
	if d := desired.get("r6"); !d.Playing || d.Source != sourceRadio {
		t.Fatalf("the radio was touched: %s", d)
	}
}

// A refused login, an unanswered one and the account already in use leave the music and the wish as they are.
func TestAFailedChangeLeavesTheMusic(t *testing.T) {
	for name, set := range map[string]func(*accountsEngine){
		"refused": func(e *accountsEngine) { e.status = http.StatusConflict },
		"silent":  func(e *accountsEngine) { e.down = true },
		"current": func(e *accountsEngine) { e.next = "nora" },
	} {
		t.Run(name, func(t *testing.T) {
			engine, desired := accountsFixture(t)
			set(engine)
			gen := userCommandGen("r0")
			reply := postAccounts("/api/accounts/login", "application/json", loginEmil)
			want := map[string]int{"refused": 409, "silent": 502, "current": 200}[name]
			if reply.Code != want || name == "refused" && !strings.Contains(reply.Body.String(), "login_rejected") {
				t.Fatalf("%d %s", reply.Code, reply.Body)
			}
			if ok, why := healStillWanted(healSnap(), gen, nil); !ok || !desired.get("r0").Playing {
				t.Fatalf("the music is no longer wanted: %s", why)
			}
		})
	}
}

func TestAccountsTakesOnlyJSONPosts(t *testing.T) {
	engine, _ := accountsFixture(t)
	if reply := postAccounts("/api/accounts", "text/plain", `{"accounts":["a"]}`); reply.Code != 415 {
		t.Fatal(reply.Code)
	}
	w := httptest.NewRecorder()
	if accountsHandler(w, httptest.NewRequest(http.MethodGet, "/api/accounts", nil)); w.Code != 405 || len(engine.calls) != 0 {
		t.Fatal(w.Code, engine.calls)
	}
	if reply := postAccounts("/api/accounts", "application/json; charset=utf-8", `{"accounts":["a","b"]}`); reply.Code != 200 ||
		len(engine.calls) != 1 || engine.calls[0] != `POST /accounts {"accounts":["a","b"]}` {
		t.Fatal(reply.Code, engine.calls)
	}
}

func TestATalkIsFinishedBeforeTheAccountChanges(t *testing.T) {
	engine, _ := accountsFixture(t)
	oldMgr, oldWait, oldPoll := mgr, accountsTalkWait, accountsTalkPoll
	t.Cleanup(func() { mgr, accountsTalkWait, accountsTalkPoll = oldMgr, oldWait, oldPoll })
	runtime := &roomRuntime{room: &Room{ID: "r0"}}
	mgr = &roomManager{runtimes: map[string]*roomRuntime{"r0": runtime}}
	accountsTalkWait, accountsTalkPoll = 60*time.Millisecond, 5*time.Millisecond
	runtime.att.engage(5, 30, "voice", time.Minute, time.Now())
	if reply := postAccounts("/api/accounts/login", "application/json", loginEmil); reply.Code != 409 || len(engine.calls) != 0 {
		t.Fatal(reply.Code, engine.calls)
	}
	accountsTalkWait = 2 * time.Second
	time.AfterFunc(30*time.Millisecond, func() { runtime.att.release() })
	if reply := postAccounts("/api/accounts/login", "application/json", loginEmil); reply.Code != 200 {
		t.Fatal(reply.Code, reply.Body)
	}
}

// The engine restarted while a login was changing (a crash, a power cut): the song of one account never continues on
// another's.
func TestAHealNeverPlaysOneAccountsSongOnAnother(t *testing.T) {
	_, primary, _ := healFixture(t) // The fresh engine is logged in as "family".
	snap := healSnap()
	snap.Account = canonicalUsernameDigest("nora")
	if outcome, why := healStep(primary, snap, userCommandGen("r0")); outcome != recoveryStopped || why != "account_changed" {
		t.Fatalf("%s %s", outcome, why)
	}
	snap.Account = canonicalUsernameDigest("family")
	if outcome, why := healStep(primary, snap, userCommandGen("r0")); outcome != recoveryResumed {
		t.Fatalf("%s %s", outcome, why)
	}
}

// Control follows who the engine is logged in as, also when nothing plays.
func TestRoomsSayWhoTheEngineIsLoggedInAs(t *testing.T) {
	idle := `{"username":"nora","volume":40,"volume_steps":100,"paused":false,"stopped":true}`
	rooms := roomsRead(t, idle, noneSelected, "stop")
	if rooms["r0"].EngineAccountSHA256 != canonicalUsernameDigest("nora") || rooms["r7"].EngineAccountSHA256 != "" {
		t.Fatalf("%+v", rooms)
	}
}

// An engine that is busy for three seconds, or gone, leaves rooms that look idle. That is not »nothing plays«.
func TestRoomsSayWhenTheEngineDidNotAnswer(t *testing.T) {
	answer := func(status int, body string, err error) *roomInfo {
		roomsRead(t, `{}`, noneSelected, "stop") // The home; then only the engine's own answer is another.
		rest := http.DefaultTransport
		http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/status" {
				return rest.RoundTrip(r)
			}
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		rows := roomRows(httptest.NewRequest(http.MethodGet, "/api/rooms", nil), false)
		if rows[1].EngineAnswered != nil {
			t.Fatal("a room without an engine speaks for one")
		}
		return &rows[0]
	}
	for name, tc := range map[string]struct {
		status   int
		body     string
		err      error
		answered bool
	}{
		"somebody is logged in": {200, `{"username":"nora","volume":4,"volume_steps":100,"stopped":true}`, nil, true},
		"nobody is logged in":   {204, "", nil, true},
		"busy or gone":          {0, "", errors.New("no answer in time"), false},
		"out of order":          {500, "", nil, false},
	} {
		if row := answer(tc.status, tc.body, tc.err); row.State != "idle" || row.EngineAnswered == nil || *row.EngineAnswered != tc.answered {
			t.Fatalf("%s: %+v", name, row)
		}
	}
}

// A guest's phone plays and the engine dies. It comes back as the family's own account: the guest's song is not theirs.
func TestAGuestsSongIsNotStartedForTheFamilyAfterACrash(t *testing.T) {
	engine := &fakeFreshEngine{bindingRoom: "r0", playingURI: lastChristmas, positionMS: 31_000, user: "guest"}
	rt, die := crashingEngine(t, engine)
	rt.live.applyEvent("playing", map[string]any{"context_uri": xmasPlaylist, "uri": lastChristmas})
	die(2, func(*roomRuntime) { engine.mu.Lock(); engine.user = "family"; engine.mu.Unlock() })
	if got := recoveryWithin(5 * time.Second); got == nil {
		t.Fatal("the crash was not seen")
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if len(engine.plays) != 0 {
		t.Fatalf("the guest's song was started on the family's account: %v", engine.plays)
	}
}

// Nothing plays, and a phone logs somebody else in: the wall's waiting read hears it at once.
func TestAnotherAccountOnAQuietSpeakerIsToldAtOnce(t *testing.T) {
	var user atomic.Value
	user.Store("nora")
	status := func() string {
		return `{"username":"` + user.Load().(string) + `","volume":40,"volume_steps":100,"paused":false,"stopped":true}`
	}
	roomsReadFrom(t, status, noneSelected, "stop")
	seen := roomsRevision(roomRows(httptest.NewRequest(http.MethodGet, "/api/rooms", nil), false))
	live := &glLive{}
	source, _ := live.beginPhase(live.beginRun(make(chan struct{})))
	live.refreshStatus(source, "http://localhost:3678")
	time.AfterFunc(50*time.Millisecond, func() { user.Store("emil"); live.refreshStatus(source, "http://localhost:3678") })
	w := httptest.NewRecorder()
	if serveRoomsWait(w, httptest.NewRequest(http.MethodGet, "/api/rooms", nil), seen, 2*time.Second); w.Code != 200 {
		t.Fatalf("still waiting: %d", w.Code)
	}
}

// Play is pressed on Nora's paused song and no sound comes. Before Speakers loads it again, Emil is on the speaker: with
// the change answered, and while the engine still waits to answer it.
func TestAnotherPersonsSongIsNotLoadedAfterAChange(t *testing.T) {
	for name, answered := range map[string]bool{"answered": true, "on its way": false} {
		t.Run(name, func(t *testing.T) {
			f := newSoundFixture(t)
			f.pausedSince(10 * time.Second)
			f.staleStream = true
			var mu sync.Mutex
			user, asEmil := "nora", []string{}
			change := func() { mu.Lock(); user = "emil"; mu.Unlock() }
			speaker := http.DefaultTransport
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				if r.URL.Path == "/accounts/login" {
					user = "emil"
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(
						`{"account_sha256":"` + canonicalUsernameDigest("emil") + `","saved":[],"persisted":true,"ready":true}`))}, nil
				}
				if user == "emil" && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/player/") {
					asEmil = append(asEmil, r.URL.Path)
				}
				reply, err := speaker.RoundTrip(r)
				if err == nil && r.URL.Path == "/status" {
					raw, _ := io.ReadAll(reply.Body)
					reply.Body = io.NopCloser(strings.NewReader(strings.Replace(string(raw), `"username":"u"`, `"username":"`+user+`"`, 1)))
				}
				return reply, err
			})
			done := make(chan struct{})
			go func() {
				defer close(done)
				roomControl(t, `{"room_id":"r7","action":"resume"}`)
			}()
			time.Sleep(60 * time.Millisecond)
			if answered {
				postAccounts("/api/accounts/login", "application/json", loginEmil)
			} else {
				change()
			}
			<-done
			mu.Lock()
			defer mu.Unlock()
			if len(asEmil) != 0 {
				t.Fatalf("Emil's engine got %v", asEmil)
			}
		})
	}
}
