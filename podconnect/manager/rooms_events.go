package main

// Rooms on events. Control reads /api/rooms with the revision it holds; the
// read waits until a room changes and then answers at once, instead of Control
// asking every 2 s. A change is an event the engines already send: a
// go-librespot event (play, pause, track, room), an OwnTone notification
// (player, outputs, volume) from Spotify's or the radio's OwnTone, or an edit
// of rooms.json. The answer is always the full rows, read fresh.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"
)

const (
	roomsRevisionHeader = "X-Podconnect-Rooms-Revision"
	// roomsWaitTimeout bounds one wait; Control asks again with the same revision.
	roomsWaitTimeout = 20 * time.Second
	// roomsSettle lets one burst of events (a start sends several) become one read.
	roomsSettle = 150 * time.Millisecond
)

// changeSignal wakes every waiter once per signal.
type changeSignal struct {
	mu sync.Mutex
	ch chan struct{}
}

func (s *changeSignal) wait() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch == nil {
		s.ch = make(chan struct{})
	}
	return s.ch
}

func (s *changeSignal) signal() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch != nil {
		close(s.ch)
		s.ch = nil
		return true
	}
	return false
}

var roomsChanged changeSignal

var roomsWaitSlots = make(chan struct{}, 4)

// roomsRevision names the rows without the playing position, which moves every
// second and is counted forward by Control itself.
func roomsRevision(rows []roomInfo) string {
	stable := make([]roomInfo, len(rows))
	for i, row := range rows {
		stable[i] = row
		if row.Track != nil {
			track := *row.Track
			track.PositionMS = 0
			stable[i].Track = &track
		}
	}
	raw, _ := json.Marshal(stable)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func serveRoomsWait(w http.ResponseWriter, r *http.Request, since string, timeout time.Duration) {
	w.Header().Set("Cache-Control", "no-store")
	select {
	case roomsWaitSlots <- struct{}{}:
		defer func() { <-roomsWaitSlots }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for first := true; ; first = false {
		// Taken before the read: an event during the read wakes the next wait.
		wake := roomsChanged.wait()
		rows := roomRows(r, false)
		if revision := roomsRevision(rows); revision != since {
			w.Header().Set(roomsRevisionHeader, revision)
			writeJSON(w, map[string]any{"rooms": rows})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-wake:
		}
		// When the decoder is ready but the output isn't, the next event can
		// confirm emission. Read it now. If it was unrelated, coalesce the
		// rest of the burst as usual. This adds at most one read per wait.
		if first && slices.ContainsFunc(rows, func(row roomInfo) bool { return row.State == "connecting" }) {
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(roomsSettle):
		}
	}
}

// runOwnToneEvents turns one OwnTone's websocket notifications into room
// changes until stop closes. OwnTone sends one {"notify":[...]} per change; it
// is never polled. A lost connection is dialled again (OwnTone restarting).
func runOwnToneEvents(wsPort int, stop <-chan struct{}) {
	url := fmt.Sprintf("ws://127.0.0.1:%d/", wsPort)
	backoff := time.Second
	for {
		select {
		case <-stop:
			return
		default:
		}
		conn, err := dialWebsocketProtocol(url, "notify")
		if err == nil {
			err = conn.WriteText([]byte(`{"notify":["player","outputs","volume"]}`))
		}
		if err != nil {
			if conn != nil {
				conn.Close()
			}
			select {
			case <-stop:
				return
			case <-time.After(backoff):
			}
			backoff = min(2*backoff, 30*time.Second)
			continue
		}
		backoff = time.Second
		// Whatever changed while it was not connected is read now.
		owntoneNotified(wsPort, nil)
		roomsChanged.signal()
		closed := make(chan struct{})
		go func() {
			select {
			case <-stop:
				conn.Close()
			case <-closed:
			}
		}()
		for {
			msg, err := conn.ReadMessage()
			if err != nil {
				break
			}
			owntoneNotified(wsPort, msg)
			roomsChanged.signal()
		}
		close(closed)
		conn.Close()
	}
}
