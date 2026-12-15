package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// roomsEventFixture serves /api/rooms against a fake engine and OwnTone whose
// answers the test changes, and counts how often OwnTone's outputs are read.
type roomsEventFixture struct {
	mu          sync.Mutex
	engine      string
	outputs     string
	outputReads atomic.Int32
}

func newRoomsEventFixture(t *testing.T) *roomsEventFixture {
	t.Helper()
	oldDir, oldStore, oldTransport := dataDir, store, http.DefaultTransport
	dataDir = t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() { dataDir, store, http.DefaultTransport = oldDir, oldStore, oldTransport })
	rooms := `{"next_idx":8,"rooms":[` +
		`{"id":"r0","idx":0,"name":"Køkkenalrum","homepod_name":"Køkken HomePod","homepod_id":"101","released":false},` +
		`{"id":"r7","idx":7,"name":"Fridas","homepod_name":"Fridas HomePod","homepod_id":"226915153478190","released":false}]}`
	if err := os.WriteFile(filepath.Join(dataDir, "rooms.json"), []byte(rooms), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &roomsEventFixture{engine: playingEngine, outputs: fridaSelected}
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		engine, outputs := f.engine, f.outputs
		f.mu.Unlock()
		body := `{}`
		switch {
		case r.Method != http.MethodGet:
			t.Errorf("rooms read sent %s %s", r.Method, r.URL)
		case r.URL.Host == "localhost:3678" && r.URL.Path == "/status":
			body = engine
		case r.URL.Host == "localhost:3689" && r.URL.Path == "/api/outputs":
			f.outputReads.Add(1)
			body = outputs
		case r.URL.Host == "localhost:3689" && r.URL.Path == "/api/player":
			body = `{"state":"play"}`
		default:
			return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return f
}

func (f *roomsEventFixture) set(engine, outputs string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if engine != "" {
		f.engine = engine
	}
	if outputs != "" {
		f.outputs = outputs
	}
}

func roomsGet(header string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/rooms", nil)
	if header != "" {
		r.Header.Set(roomsRevisionHeader, header)
	}
	return r
}

// Control holds the rows it read; its next read waits, without asking the
// engines again, until an event changes a room, and then answers at once.
func TestRoomsWaitAnswersOnTheNextEvent(t *testing.T) {
	f := newRoomsEventFixture(t)
	first := httptest.NewRecorder()
	roomsStateHandler(first, roomsGet(""))
	revision := first.Header().Get(roomsRevisionHeader)
	if first.Code != 200 || revision == "" {
		t.Fatalf("plain read: %d revision=%q", first.Code, revision)
	}
	reads := f.outputReads.Load()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		serveRoomsWait(rec, roomsGet(revision), revision, 3*time.Second)
		done <- rec
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case rec := <-done:
		t.Fatalf("answered without a change: %d", rec.Code)
	default:
	}
	if n := f.outputReads.Load() - reads; n != 1 {
		t.Fatalf("the waiting read asked OwnTone %d times, want once (no polling)", n)
	}
	// The HomePod's volume button: OwnTone's "volume" notification.
	f.set("", strings.Replace(fridaSelected, `"selected":true,"volume":8`, `"selected":true,"volume":14`, 1))
	sent := time.Now()
	roomsChanged.signal()
	rec := <-done
	var got struct {
		Rooms []roomInfo `json:"rooms"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || time.Since(sent) > time.Second {
		t.Fatalf("event not answered at once: %d after %s", rec.Code, time.Since(sent))
	}
	if next := rec.Header().Get(roomsRevisionHeader); next == "" || next == revision {
		t.Fatalf("changed rows kept revision %q", next)
	}
	for _, row := range got.Rooms {
		if row.ID == "r7" && row.Volume != 14 {
			t.Fatalf("Fridas volume %d, want 14", row.Volume)
		}
	}
}

// The playing position moves every second; it is not a change (Control counts it
// forward). Nothing else changed, so the wait ends empty at its bound.
func TestRoomsWaitIgnoresThePlayingPosition(t *testing.T) {
	f := newRoomsEventFixture(t)
	first := httptest.NewRecorder()
	roomsStateHandler(first, roomsGet(""))
	revision := first.Header().Get(roomsRevisionHeader)
	f.set(strings.Replace(playingEngine, `"position":61000`, `"position":64000`, 1), "")
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		serveRoomsWait(rec, roomsGet(revision), revision, 400*time.Millisecond)
		done <- rec.Code
	}()
	time.Sleep(50 * time.Millisecond)
	roomsChanged.signal()
	if code := <-done; code != http.StatusNoContent {
		t.Fatalf("a position-only change answered %d, want 204", code)
	}
}

func TestRoomsWaitRejectsMixedQueries(t *testing.T) {
	newRoomsEventFixture(t)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/rooms?include_release=1", nil)
	r.Header.Set(roomsRevisionHeader, "x")
	roomsStateHandler(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("release projection with a wait: %d", rec.Code)
	}
}

// OwnTone's own websocket notifications are the event: the manager subscribes
// to player, outputs and volume, and each notification wakes the room waiters.
func TestOwnToneNotificationWakesRooms(t *testing.T) {
	subscribed := make(chan string, 1)
	notify := make(chan struct{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		key, protocol := "", ""
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			name, value, _ := strings.Cut(line, ":")
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "sec-websocket-key":
				key = strings.TrimSpace(value)
			case "sec-websocket-protocol":
				protocol = strings.TrimSpace(value)
			}
		}
		if protocol != "notify" {
			return // OwnTone refuses a socket without its protocol.
		}
		sum := sha1.Sum([]byte(key + wsMagicGUID))
		conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
			"Sec-WebSocket-Protocol: notify\r\nSec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"))
		// One masked client frame: the subscription.
		head := make([]byte, 2)
		if _, err := io.ReadFull(br, head); err != nil {
			return
		}
		mask := make([]byte, 4)
		io.ReadFull(br, mask)
		payload := make([]byte, head[1]&0x7f)
		io.ReadFull(br, payload)
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
		subscribed <- string(payload)
		<-notify
		message := []byte(`{"notify":["volume"]}`)
		conn.Write(append([]byte{0x81, byte(len(message))}, message...))
		time.Sleep(time.Second)
	}()
	stop := make(chan struct{})
	defer close(stop)
	go runOwnToneEvents(ln.Addr().(*net.TCPAddr).Port, stop)
	select {
	case got := <-subscribed:
		if got != `{"notify":["player","outputs","volume"]}` {
			t.Fatalf("subscription %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("never subscribed to OwnTone's notifications")
	}
	time.Sleep(50 * time.Millisecond) // past the connect signal
	wake := roomsChanged.wait()
	close(notify)
	select {
	case <-wake:
	case <-time.After(2 * time.Second):
		t.Fatal("an OwnTone notification did not wake the rooms")
	}
}

// Capture the emission-change signal while the previous snapshot still says
// connecting. The first opportunity to confirm sound must not sit in the
// normal burst window, and the new row still needs proof on the bound output.
func TestRoomsWaitConfirmsOpeningOnFirstEvent(t *testing.T) {
	f := newRoomsEventFixture(t)
	outputs := func(state string) string {
		return strings.Replace(fridaSelected, `"selected":true`, `"selected":true,"emission":"`+state+`"`, 1)
	}
	f.set("", outputs("starting"))
	first := httptest.NewRecorder()
	roomsStateHandler(first, roomsGet(""))
	revision := first.Header().Get(roomsRevisionHeader)
	if revision == "" || !strings.Contains(first.Body.String(), `"state":"connecting"`) {
		t.Fatal("expected connecting")
	}

	// The event lands during the last read of the connecting row.
	next := http.DefaultTransport
	var sent time.Time
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := next.RoundTrip(r)
		if r.URL.Path == "/api/outputs" && sent.IsZero() {
			f.set("", outputs("open"))
			sent = time.Now()
			roomsChanged.signal()
		}
		return resp, err
	})
	rec := httptest.NewRecorder()
	serveRoomsWait(rec, roomsGet(revision), revision, time.Second)
	elapsed := time.Since(sent)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"playing"`) || elapsed >= roomsSettle {
		t.Fatalf("opening event returned %d after %s", rec.Code, elapsed)
	}
	t.Logf("opening confirmed after %s", elapsed)
}
