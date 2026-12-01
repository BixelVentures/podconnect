package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type revisionHTTPFixture struct {
	server       *httptest.Server
	scope        roomTransportScope
	live         *glLive
	route        outputTransportIdentity
	reads        atomic.Int32
	writes       atomic.Int32
	waiters      atomic.Int32
	mu           sync.Mutex
	next         uint64
	seekPosition int
	holdRoute    func(context.Context)
	account      string // the engine's logged-in account ("" = the scope's)
	close        chan struct{}
}

func newRevisionHTTPFixture(t *testing.T, wait time.Duration) *revisionHTTPFixture {
	t.Helper()
	released, scope, _, route := releasedRoomRouteFixture(t)
	f := &revisionHTTPFixture{scope: scope, live: &released.rt.live, route: *route, close: make(chan struct{})}
	oldRPC := roomTransportRPC
	t.Cleanup(func() { roomTransportRPC = oldRPC })
	// The revision reads only the engine's own /status (its account). Any other
	// call, an OwnTone route probe included, counts as an unexpected effect.
	roomTransportRPC = func(ctx context.Context, _ string, method, path string, body []byte) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if method != http.MethodGet || path != "/status" {
			f.writes.Add(1)
			return nil, fmt.Errorf("unexpected RPC %s %s", method, path)
		}
		f.reads.Add(1)
		f.mu.Lock()
		hold := f.holdRoute
		account := f.account
		f.mu.Unlock()
		if hold != nil {
			hold(ctx)
		}
		if account == "" {
			account = scope.Account
		}
		return json.Marshal(map[string]any{"username": account, "device_id": scope.Target})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		headers := r.Header.Values(playbackRevisionHeader)
		if len(headers) == 1 && headers[0] != "seed" {
			f.waiters.Add(1)
			defer f.waiters.Add(-1)
		}
		if len(headers) != 0 && wait != playbackRevisionWait {
			servePlaybackRevision(w, r, headers, wait)
		} else if !playbackRevisionRequest(w, r) {
			writeJSON(w, map[string]bool{"legacy": true})
		}
	})
	mux.HandleFunc("/api/start-volume/identity", startIdentityRequest)
	mux.HandleFunc("/fixture/waiters", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]int32{"waiters": f.waiters.Load()})
	})
	mux.HandleFunc("/fixture/track", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.track(false)
		w.WriteHeader(http.StatusNoContent)
	})
	for path, event := range map[string]string{"/fixture/pause": "paused", "/fixture/resume": "playing", "/fixture/seek": "seek"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			f.transportEvent(event)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("/fixture/retire", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.live.retirePhase(f.source())
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/fixture/close", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		select {
		case <-f.close:
		default:
			close(f.close)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	f.track(true) // A seed watcher starts on an existing current item.
	f.server = httptest.NewServer(mux)
	t.Cleanup(func() {
		f.server.Close()
		// The HTTP handler can return before its bounded owner probe unwinds.
		// After closing the only request source, acquire every slot so each
		// probe has finished before the remaining cleanups restore globals.
		for range cap(playbackRevisionSlots) {
			playbackRevisionSlots <- struct{}{}
		}
		for range cap(playbackRevisionSlots) {
			<-playbackRevisionSlots
		}
	})
	return f
}

func (f *revisionHTTPFixture) source() glSource {
	f.live.mu.Lock()
	defer f.live.mu.Unlock()
	return glSource{f.live.runEpoch, f.live.phaseEpoch, f.live.sourceStop}
}

func (f *revisionHTTPFixture) track(repeat bool) {
	f.mu.Lock()
	if !repeat {
		f.next++
		f.route.Route = fmt.Sprint(f.next + 3)
		f.route.Input = fmt.Sprint(f.next + 5)
		f.route.Item = fmt.Sprint(f.next + 6)
	}
	uri := fmt.Sprintf("spotify:track:%022d", f.next)
	f.mu.Unlock()
	f.live.applySourceEvent(f.source(), "metadata", map[string]any{"uri": uri})
}

func (f *revisionHTTPFixture) transportEvent(event string) {
	f.mu.Lock()
	data := map[string]any{"uri": fmt.Sprintf("spotify:track:%022d", f.next)}
	if event == "playing" {
		data["resume"] = true
	}
	if event == "seek" {
		f.seekPosition += 10000
		data["position"], data["duration"] = f.seekPosition, 180000
	}
	f.mu.Unlock()
	f.live.applySourceEvent(f.source(), event, data)
}

func (f *revisionHTTPFixture) request(ctx context.Context, method, cursor string, query url.Values) (int, playbackRevisionReply, error) {
	if query == nil {
		query = url.Values{"target_id": {f.scope.Target}, "account_user_id": {f.scope.Account}}
	}
	r, err := http.NewRequestWithContext(ctx, method, f.server.URL+"/api/state?"+query.Encode(), nil)
	if err != nil {
		return 0, playbackRevisionReply{}, err
	}
	if cursor != "" {
		r.Header.Set(playbackRevisionHeader, cursor)
	}
	response, err := f.server.Client().Do(r)
	if err != nil {
		return 0, playbackRevisionReply{}, err
	}
	defer response.Body.Close()
	var reply playbackRevisionReply
	if response.StatusCode == http.StatusOK && cursor != "" {
		err = json.NewDecoder(response.Body).Decode(&reply)
	} else {
		_, err = io.Copy(io.Discard, response.Body)
	}
	return response.StatusCode, reply, err
}

func revisionEventually(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !ready() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !ready() {
		t.Fatal("revision fixture did not reach expected state")
	}
}

func TestPlaybackRevisionHTTPNativeMetadataAndQuietDuplicate(t *testing.T) {
	f := newRevisionHTTPFixture(t, 150*time.Millisecond)
	ctx := context.Background()
	code, initial, err := f.request(ctx, http.MethodGet, "seed", nil)
	if err != nil || code != 200 || initial.Schema != "podconnect.playback_revision.v1" || initial.Changed || initial.Cursor == "" {
		t.Fatalf("seed: %d %+v %v", code, initial, err)
	}
	before := f.reads.Load()
	done := make(chan playbackRevisionReply, 1)
	go func() {
		code, result, err := f.request(ctx, http.MethodGet, initial.Cursor, nil)
		if err != nil || code != 200 {
			t.Errorf("track wait: %d %v", code, err)
		}
		done <- result
	}()
	revisionEventually(t, func() bool { return f.reads.Load() > before })
	f.track(false)
	updated := <-done
	if !updated.Changed || updated.Cursor == initial.Cursor {
		t.Fatalf("native track did not advance cursor: %+v", updated)
	}
	f.track(true)
	code, _, err = f.request(ctx, http.MethodGet, updated.Cursor, nil)
	if err != nil || code != 204 || f.writes.Load() != 0 {
		t.Fatalf("duplicate woke or wrote: %d %v", code, err)
	}
}

func TestPlaybackRevisionHTTPOldPhaseAndRouteBaseline(t *testing.T) {
	f := newRevisionHTTPFixture(t, 45*time.Millisecond)
	ctx := context.Background()
	_, initial, _ := f.request(ctx, http.MethodGet, "seed", nil)
	old := f.source()
	f.live.retirePhase(old)
	code, _, err := f.request(ctx, http.MethodGet, initial.Cursor, nil)
	// A retired source (the engine's event stream reconnecting) is waited out, not refused.
	if err != nil || code != 204 {
		t.Fatalf("retired phase was answered: %d %v", code, err)
	}
	if _, ok := f.live.beginPhase(glSource{run: old.run, stop: old.stop}); !ok {
		t.Fatal("new phase unavailable")
	}
	code, fresh, err := f.request(ctx, http.MethodGet, initial.Cursor, nil)
	if err != nil || code != 200 || fresh.Changed || fresh.Cursor == initial.Cursor {
		t.Fatalf("new phase did not baseline: %d %+v %v", code, fresh, err)
	}
	f.live.applySourceEvent(old, "metadata", map[string]any{"uri": "spotify:track:retired"})
	code, _, err = f.request(ctx, http.MethodGet, fresh.Cursor, nil)
	if err != nil || code != 204 {
		t.Fatalf("old phase event woke current route: %d %v", code, err)
	}
	// The HomePod's AirPlay session is not part of the scope: a new OwnTone
	// session alone is an ordinary change in the same scope, not a new baseline.
	f.mu.Lock()
	f.route.Session = "3"
	f.mu.Unlock()
	f.track(false)
	code, same, err := f.request(ctx, http.MethodGet, fresh.Cursor, nil)
	if err != nil || code != 200 || !same.Changed || f.writes.Load() != 0 {
		t.Fatalf("an OwnTone session change re-based the cursor: %d %+v %v", code, same, err)
	}
	// A room move (a new alias binding) is a new scope: a fresh baseline.
	status := f.live.Get()
	binding := *status.AliasBinding
	binding.Incarnation += "-moved"
	status.AliasBinding = &binding
	f.live.set(status)
	code, moved, err := f.request(ctx, http.MethodGet, same.Cursor, nil)
	if err != nil || code != 200 || moved.Changed || moved.Cursor == same.Cursor || f.writes.Load() != 0 {
		t.Fatalf("a room move crossed the old cursor: %d %+v %v", code, moved, err)
	}
}

func TestPlaybackRevisionHTTPInputCapacityAndCancellation(t *testing.T) {
	f := newRevisionHTTPFixture(t, playbackRevisionWait)
	ctx := context.Background()
	code, initial, err := f.request(ctx, http.MethodGet, "seed", nil)
	if err != nil || code != 200 {
		t.Fatalf("seed: %d %v", code, err)
	}
	for _, tc := range []struct {
		method, cursor string
		query          url.Values
		want           int
	}{
		{http.MethodGet, "", nil, 200},
		{http.MethodPost, "seed", nil, 400},
		{http.MethodGet, "bad", nil, 400},
		{http.MethodGet, strings.Repeat("b", 32) + ":18446744073709551616", nil, 400},
		{http.MethodGet, "seed", url.Values{"target_id": {f.scope.Target}, "account_user_id": {f.scope.Account, "extra"}}, 400},
	} {
		if code, _, err := f.request(ctx, tc.method, tc.cursor, tc.query); err != nil || code != tc.want {
			t.Fatalf("invalid/read request: got %d want %d %v", code, tc.want, err)
		}
	}
	cancelledCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var requests sync.WaitGroup
	for range playbackRevisionCap {
		requests.Add(1)
		go func() {
			defer requests.Done()
			if _, _, err := f.request(cancelledCtx, http.MethodGet, initial.Cursor, nil); err == nil {
				t.Error("cancelled wait returned a result")
			}
		}()
	}
	revisionEventually(t, func() bool { return len(playbackRevisionSlots) == playbackRevisionCap })
	if code, _, err := f.request(ctx, http.MethodGet, initial.Cursor, nil); err != nil || code != 429 {
		t.Fatalf("capacity not bounded: %d %v", code, err)
	}
	cancel()
	requests.Wait()
	revisionEventually(t, func() bool { return len(playbackRevisionSlots) == 0 })
	if f.writes.Load() != 0 {
		t.Fatal("read-only requests sent native effects")
	}
}

// Optional HA framework bridge. The test binary runs the real manager handler
// over localhost, with the same inert native/OwnTone owner joins as above.
func TestPlaybackRevisionHTTPBridge(t *testing.T) {
	if os.Getenv("PODCONNECT_PLAYBACK_REVISION_FIXTURE") != "1" {
		t.Skip("used by the composed HA framework test")
	}
	f := newRevisionHTTPFixture(t, playbackRevisionWait)
	fmt.Println(f.server.URL)
	select {
	case <-f.close:
	case <-time.After(time.Minute):
		t.Fatal("composed HA fixture did not close")
	}
	if f.writes.Load() != 0 {
		t.Fatal("read-only bridge sent native effects")
	}
}

func TestPlaybackRevisionHTTPSameItemTransportAndSeek(t *testing.T) {
	f := newRevisionHTTPFixture(t, 60*time.Millisecond)
	ctx := context.Background()
	code, initial, err := f.request(ctx, http.MethodGet, "seed", nil)
	if err != nil || code != 200 {
		t.Fatalf("seed: %d %v", code, err)
	}
	cursor := initial.Cursor
	check := func(name string, want int) {
		t.Helper()
		code, reply, err := f.request(ctx, http.MethodGet, cursor, nil)
		if err != nil || code != want {
			t.Fatalf("%s: got %d want %d (%v)", name, code, want, err)
		}
		if want == 200 {
			if !reply.Changed || reply.Cursor == cursor {
				t.Fatalf("%s did not advance current scope: %+v", name, reply)
			}
			cursor = reply.Cursor
		}
	}
	f.live.applySourceEvent(f.source(), "paused", map[string]any{"uri": "spotify:track:1111111111111111111111"})
	check("foreign pause", 204)
	f.transportEvent("paused")
	check("same-item pause", 200)
	f.transportEvent("paused")
	check("repeated pause", 204)
	f.transportEvent("seek")
	check("paused seek", 200)
	currentURI := "spotify:track:0000000000000000000000"
	for _, fields := range []map[string]any{
		{"uri": currentURI, "position": 10000, "duration": 180000}, // duplicate
		{"uri": currentURI, "position_ms": 500, "duration": 180000},
		{"uri": currentURI, "position": 500, "duration": 0},
		{"uri": currentURI, "position": -1, "duration": 180000},
		{"uri": currentURI, "position": 1.5, "duration": 180000},
		{"uri": currentURI, "position": 180001, "duration": 180000},
		{"uri": "spotify:track:1111111111111111111111", "position": 500, "duration": 180000},
	} {
		f.live.applySourceEvent(f.source(), "seek", fields)
	}
	check("unrelated/duplicate/malformed seeks", 204)
	f.live.applySourceEvent(f.source(), "playing", map[string]any{"uri": currentURI, "resume": "true"})
	check("malformed resume", 204)
	f.transportEvent("playing")
	check("same-item resume", 200)
	f.transportEvent("playing")
	check("repeated resume", 204)
	f.transportEvent("seek")
	check("playing seek", 200)
	if f.writes.Load() != 0 {
		t.Fatal("native observations sent effects")
	}
}

func TestPlaybackRevisionReconnectStatusSeedsWithoutPublishingAndRejectsHeldStatus(t *testing.T) {
	f := newRevisionHTTPFixture(t, 55*time.Millisecond)
	old := f.source()
	f.live.retirePhase(old)
	phase, ok := f.live.beginPhase(glSource{run: old.run, stop: old.stop})
	if !ok {
		t.Fatal("new phase unavailable")
	}
	status := f.live.Get()
	status.trackURI = "spotify:track:0000000000000000000000"
	seed, ok := f.live.beginStatus(phase)
	if !ok || !f.live.acceptStatus(seed, status) {
		t.Fatal("status seed unavailable")
	}
	_, first, _ := f.request(context.Background(), http.MethodGet, "seed", nil)
	f.track(true)
	code, _, err := f.request(context.Background(), http.MethodGet, first.Cursor, nil)
	if err != nil || code != 204 {
		t.Fatalf("equal reconnect metadata signaled: %d %v", code, err)
	}
	held, ok := f.live.beginStatus(phase)
	if !ok {
		t.Fatal("no old status request")
	}
	f.track(false)
	// A status sample started before metadata cannot erase the new item anchor.
	status.Active = false
	if !f.live.acceptStatus(held, status) {
		t.Fatal("status admission unexpectedly failed")
	}
	f.live.mu.Lock()
	anchor := f.live.playbackItem.uri
	f.live.mu.Unlock()
	if anchor != "spotify:track:0000000000000000000001" {
		t.Fatalf("held status replaced item anchor %q", anchor)
	}
}

func TestPlaybackRevisionHTTPPauseSupersedesHeldSameOwnerProbe(t *testing.T) {
	f := newRevisionHTTPFixture(t, 500*time.Millisecond)
	ctx := context.Background()
	_, initial, _ := f.request(ctx, http.MethodGet, "seed", nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var hold sync.Once
	f.mu.Lock()
	f.holdRoute = func(ctx context.Context) {
		hold.Do(func() {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
	}
	f.mu.Unlock()
	done := make(chan playbackRevisionReply, 1)
	go func() {
		code, reply, err := f.request(ctx, http.MethodGet, initial.Cursor, nil)
		if err != nil || code != 200 {
			t.Errorf("superseded pause probe: %d %v", code, err)
		}
		done <- reply
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("probe never reached owner")
	}
	f.transportEvent("paused")
	close(release)
	if reply := <-done; !reply.Changed || reply.Cursor == initial.Cursor || f.writes.Load() != 0 {
		t.Fatalf("same-owner pause did not survive held read: %+v", reply)
	}
}

// An event that lands while the engine's account is read is never answered
// from the older snapshot: the read reports waiting on a wake that has already
// fired, so the caller reads again at once.
func TestPlaybackRevisionEventDuringAccountReadReadsAgain(t *testing.T) {
	f := newRevisionHTTPFixture(t, playbackRevisionWait)
	f.mu.Lock()
	f.holdRoute = func(context.Context) {
		f.mu.Lock()
		f.holdRoute = nil
		f.mu.Unlock()
		f.transportEvent("paused")
	}
	f.mu.Unlock()
	_, wake, _, read := currentPlaybackRevision(context.Background(), f.scope.Target, f.scope.Account)
	if read != revisionWaiting || f.reads.Load() != 1 {
		t.Fatalf("an event during the read was answered: read=%d reads=%d", read, f.reads.Load())
	}
	select {
	case <-wake:
	default:
		t.Fatal("the reader would wait for another event although one already came")
	}
	if _, _, _, read := currentPlaybackRevision(context.Background(), f.scope.Target, f.scope.Account); read != revisionReady || f.writes.Load() != 0 {
		t.Fatalf("the next read was not ready: %d", read)
	}
}

// Green 30 Nov: while the room was paused (no HomePod session) or moving (no
// bound alias), every wait was answered 409 at once and Control asked again
// every 2 s. Now the wait holds until the next engine event, and it never
// asks OwnTone for the route.
func TestPlaybackRevisionUnboundEngineWaitsForTheNextEvent(t *testing.T) {
	f := newRevisionHTTPFixture(t, 2*time.Second)
	ctx := context.Background()
	_, initial, _ := f.request(ctx, http.MethodGet, "seed", nil)
	status := f.live.Get()
	bound := *status.AliasBinding
	unbound := bound
	unbound.Ready = false
	status.AliasBinding = &unbound
	f.live.set(status)
	done := make(chan int, 1)
	started := time.Now()
	go func() {
		code, _, err := f.request(ctx, http.MethodGet, initial.Cursor, nil)
		if err != nil {
			t.Error(err)
		}
		done <- code
	}()
	select {
	case code := <-done:
		t.Fatalf("an unbound engine answered at once (%d) instead of waiting", code)
	case <-time.After(150 * time.Millisecond):
	}
	// The move completes: the engine's alias event binds the room again.
	f.live.mu.Lock()
	f.live.st.AliasBinding = &bound
	f.live.aliasRevision++
	f.live.signalPlaybackRevisionLocked()
	f.live.mu.Unlock()
	if code := <-done; code != 200 || time.Since(started) > time.Second || f.writes.Load() != 0 {
		t.Fatalf("the bound engine was not answered on its event: %d after %s", code, time.Since(started))
	}
}

// Another Spotify login on the speaker never wakes this account; it waits, it
// is not refused (no 409 for the caller to repeat).
func TestPlaybackRevisionOtherAccountWaits(t *testing.T) {
	f := newRevisionHTTPFixture(t, 80*time.Millisecond)
	f.mu.Lock()
	f.account = "someone-else"
	f.mu.Unlock()
	if code, _, err := f.request(context.Background(), http.MethodGet, "seed", nil); err != nil || code != 204 {
		t.Fatalf("another account was answered: %d %v", code, err)
	}
}

// Green 0.26.95: pausing from the Spotify app after a room move left HA and
// /api/rooms on "playing" for >5 s. The move's alias event cleared the item
// identity, so Native's "paused" event was dropped and Control only learned it
// from the next Spotify poll. An external pause/resume must always wake Control.
func TestExternalPauseAfterAliasResetStillWakesControl(t *testing.T) {
	l := &glLive{}
	l.st = glStatus{Active: true}
	uri := "spotify:track:0000000000000000000000"
	l.applyEvent("metadata", map[string]any{"uri": uri})
	l.applyEvent("playing", map[string]any{"uri": uri, "resume": true})
	l.applyEvent("selected_alias", map[string]any{"id": 2.0}) // a move resets the item
	before := l.playbackRevision
	l.applyEvent("paused", map[string]any{"uri": uri})
	if l.playbackRevision == before {
		t.Fatal("external pause after a move produced no push to Control")
	}
	if st := l.Get(); !st.Paused {
		t.Fatal("live state still playing after Native paused")
	}
	before = l.playbackRevision
	l.applyEvent("paused", map[string]any{"uri": uri})
	if l.playbackRevision != before {
		t.Fatal("repeated pause woke Control twice")
	}
	l.applyEvent("playing", map[string]any{"uri": uri, "resume": true})
	if l.playbackRevision == before {
		t.Fatal("external resume produced no push to Control")
	}
}
