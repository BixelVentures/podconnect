package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
