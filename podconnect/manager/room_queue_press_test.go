package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// jumpEngine stands in for the engine and OwnTone behind the room queue: rows, a revision every jump moves, only its
// latest preparation, a load that takes time, and a refusal of every selection made before the engine moved.
type jumpEngine struct {
	*roomQueueFixture
	rows     []string // the last digit of each row's id
	playing  string
	revision uint64
	offer    string // the one preparation the engine holds: "<n>:<row>"
	prepared int
	load     time.Duration
	commits  int
}

func rowID(row string) string { return strings.Repeat(row, 24) }

func newJumpEngine(t *testing.T) *jumpEngine {
	e := &jumpEngine{roomQueueFixture: newRoomQueueFixture(t), rows: strings.Split("23456789", ""), playing: "1", revision: 7}
	rpc := roomQueueRPC
	roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch {
		case strings.HasPrefix(path, "/player/room_transport/bound-queue?"):
			state := nativeRoomQueueState{Schema: "podconnect.native_room_queue_state.v1", Ready: true, Purpose: roomQueuePurpose, Owner: e.Owner,
				Observation: fmt.Sprintf("%032x", e.revision), Revision: e.revision, Expires: 10000, Items: []queueNativeItem{}, Writer: e.Writer}
			for i, row := range e.rows {
				state.Items = append(state.Items, queueNativeItem{rowID(row), i, "spotify:track:AAAAAAAAAAAAAAAAAAAAA" + row, false})
			}
			return json.Marshal(state)
		case path == "/player/room_transport/bound-prepare":
			var request struct {
				Queue queueSelection `json:"queue"`
			}
			_ = json.Unmarshal(body, &request)
			if request.Queue.Revision != e.revision {
				return nil, fmt.Errorf("the engine moved")
			}
			e.prepared++
			e.offer = fmt.Sprintf("%032x", e.prepared) + ":" + request.Queue.Occurrence[:1]
			e.LastSelection = request.Queue
			return json.Marshal(nativeRoomQueuePrepare{"podconnect.native_room_queue_prepare.v1", roomQueuePurpose, e.offer[:32], e.Owner, fmt.Sprint(e.prepared), "queue", 0, strings.Repeat("c", 64), 5000, request.Queue, e.Writer})
		case path == "/api/outputs/42/transport/bound-prepare":
			return json.Marshal(outputRoomQueuePrepare{"podconnect.output_queue_prepare.v1", true, roomQueuePurpose, strings.Repeat("d", 32), e.Route, e.Owner, fmt.Sprint(e.prepared), e.offer[:32], strings.Repeat("c", 64), e.LastSelection, e.Writer, 10000})
		case path == "/player/room_transport/bound-commit":
			var request struct {
				PrepareID string `json:"prepare_id"`
			}
			_ = json.Unmarshal(body, &request)
			e.commits++
			time.Sleep(e.load)
			if !strings.HasPrefix(e.offer, request.PrepareID+":") || e.LastSelection.Revision != e.revision {
				return nil, fmt.Errorf("the engine answered 409")
			}
			row := e.offer[33:]
			e.offer = ""
			for i, candidate := range e.rows {
				if candidate == row {
					e.playing, e.rows = row, e.rows[i+1:]
					break
				}
			}
			e.revision++
			return json.Marshal(map[string]any{"schema": "podconnect.native_room_queue_commit.v1", "accepted_native": true, "purpose": roomQueuePurpose, "prepare_id": request.PrepareID, "observation_id": e.LastSelection.Observation, "occurrence_id": e.LastSelection.Occurrence, "queue_revision": e.LastSelection.Revision, "native_owner": e.Owner, "native_revision": fmt.Sprint(e.prepared), "args_digest": strings.Repeat("c", 64), "physical_result_verified": false})
		}
		return rpc(ctx, base, method, path, body, autoplay)
	}
	return e
}

func (e *jumpEngine) choose(t *testing.T, row string) *httptest.ResponseRecorder {
	t.Helper()
	return e.prepareSelection(t, queueSelection{fmt.Sprintf("%032x", e.revision), "session", e.revision, rowID(row)})
}

func preparedID(t *testing.T, out *httptest.ResponseRecorder) string {
	t.Helper()
	var reply struct {
		PrepareID string `json:"prepare_id"`
	}
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &reply) != nil {
		t.Fatalf("preparation refused: %d %s", out.Code, out.Body.String())
	}
	return reply.PrepareID
}

func commitID(id string) *httptest.ResponseRecorder {
	out := httptest.NewRecorder()
	roomQueueCommitHandler(out, httptest.NewRequest(http.MethodPost, "/api/room-queue/commit", strings.NewReader(`{"prepare_id":"`+id+`"}`)))
	return out
}

func accepted(out *httptest.ResponseRecorder) bool {
	return out.Code == 200 && strings.Contains(out.Body.String(), `"outcome":"accepted"`)
}

func whileReading(t *testing.T, f *roomQueueFixture, hold time.Duration, during func()) {
	t.Helper()
	inside, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	rpc, first := roomQueueRPC, true
	roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
		if first && strings.HasPrefix(path, "/player/room_transport/bound-queue?") {
			first = false
			close(inside)
			<-release
		}
		return rpc(ctx, base, method, path, body, autoplay)
	}
	go func() { defer close(done); f.read(t) }()
	<-inside
	time.AfterFunc(hold, func() { close(release) })
	during()
	<-done
}

// The owner's story: row 8, at once the new number 2 in the queue, and once more. Each press plays its own row.
func TestQueuePressesInARowEachPlayTheirRow(t *testing.T) {
	e := newJumpEngine(t)
	for _, want := range []string{"4", "6", "8"} {
		if e.read(t).Code != 200 {
			t.Fatal("read")
		}
		if out := commitID(preparedID(t, e.choose(t, want))); !accepted(out) || e.playing != want {
			t.Fatalf("press on row %s: %d %s, playing %s", want, out.Code, out.Body.String(), e.playing)
		}
	}
	if fmt.Sprint(e.rows) != "[9]" || e.commits != 3 {
		t.Fatal("the queue after the presses is wrong", e.rows, e.commits)
	}
}

// A commit that meets another screen's read waits for it: the press is neither lost nor left blocking the next one.
func TestQueueCommitWaitsForAConcurrentRead(t *testing.T) {
	e := newJumpEngine(t)
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	id := preparedID(t, e.choose(t, "4"))
	whileReading(t, e.roomQueueFixture, 200*time.Millisecond, func() {
		if out := commitID(id); !accepted(out) || e.playing != "4" {
			t.Errorf("press lost to a read: %d %s", out.Code, out.Body.String())
		}
	})
}

// The newest press wins: a new preparation replaces an unused one, which can then not be sent.
func TestQueueNewerPreparationReplacesAnUnusedOne(t *testing.T) {
	e := newJumpEngine(t)
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	older := preparedID(t, e.choose(t, "8"))
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	newer := preparedID(t, e.choose(t, "2"))
	if out := commitID(older); out.Code != 409 || e.commits != 0 {
		t.Fatalf("the older press was still sent: %d %s", out.Code, out.Body.String())
	}
	if out := commitID(newer); !accepted(out) || e.playing != "2" {
		t.Fatalf("the newest press lost: %d %s", out.Code, out.Body.String())
	}
}

// Two screens read the same queue: the first one's press still counts.
func TestQueueChoiceSurvivesAnotherScreensRead(t *testing.T) {
	f := newRoomQueueFixture(t)
	reads := 0
	rpc := roomQueueRPC
	roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
		raw, err := rpc(ctx, base, method, path, body, autoplay)
		if strings.HasPrefix(path, "/player/room_transport/bound-queue?") {
			reads++
			raw = bytes.Replace(raw, []byte(strings.Repeat("a", 32)), []byte(fmt.Sprintf("%032x", reads)), 1)
		}
		return raw, err
	}
	for i := 0; i < 3; i++ {
		if f.read(t).Code != 200 {
			t.Fatal("read")
		}
	}
	mine := queueSelection{fmt.Sprintf("%032x", 1), "session", 7, rowID("2")}
	if out := f.prepareSelection(t, mine); out.Code != 200 {
		t.Fatalf("another screen's read made the press invalid: %d %s", out.Code, out.Body.String())
	}
	if out := f.prepareSelection(t, mine); out.Code != 409 {
		t.Fatal("one read was used for two choices", out.Code)
	}
}

// A press takes its place among the room's other commands when it is sent: a resume still healing stops for it, and a
// command that came after the choice wins over it. Nothing is then sent to the engine.
func TestQueuePressHasAPlaceAmongTheRoomsCommands(t *testing.T) {
	e := newJumpEngine(t)
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	heal := currentHeal()
	if !accepted(commitID(preparedID(t, e.choose(t, "4")))) || !heal.superseded() {
		t.Fatal("a resume lives on after a newer queue press")
	}
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	id := preparedID(t, e.choose(t, "6"))
	roomControlOrder.gen.Add(1) // next, previous, pause or a start pressed after the row
	if out := commitID(id); out.Code != 409 || !strings.Contains(out.Body.String(), "superseded") || e.commits != 1 {
		t.Fatalf("an older press was sent over a newer command: %d %s", out.Code, out.Body.String())
	}
}

// The press waits for a next or previous still being sent. That one moved the engine after the choice, so the choice
// is refused before the engine is asked: the caller knows nothing was sent, and may choose again.
func TestQueuePressAfterARunningSkipIsNotSentOnAnOldQueue(t *testing.T) {
	e := newJumpEngine(t)
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	roomControlOrder.gen.Add(1) // a skip pressed before the row ...
	roomControlOrder.mu.Lock()  // ... and still being sent
	id := preparedID(t, e.choose(t, "4"))
	time.AfterFunc(100*time.Millisecond, func() {
		e.revision++
		roomControlOrder.sent.Add(1)
		roomControlOrder.mu.Unlock()
	})
	if out := commitID(id); out.Code != 409 || strings.Contains(out.Body.String(), "superseded") || e.commits != 0 {
		t.Fatalf("a press on the old queue was sent: %d %s", out.Code, out.Body.String())
	}
	if e.read(t).Code != 200 || !accepted(commitID(preparedID(t, e.choose(t, "4")))) || e.playing != "4" {
		t.Fatal("the press could not be made again on the new queue")
	}
}

// Every refusal of a commit comes before the engine is asked; every answer after it is accepted or unknown.
func TestQueueCommitRefusalMeansNothingWasSent(t *testing.T) {
	e := newJumpEngine(t)
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	id := preparedID(t, e.choose(t, "4"))
	roomQueueStore.Lock()
	roomQueueStore.Prepared.Expires = time.Now().Add(80 * time.Millisecond)
	roomQueueStore.Unlock()
	if !acquireRoomQueue() {
		t.Fatal("admission")
	}
	out := commitID(id)
	releaseRoomQueue()
	if out.Code != 409 || e.commits != 0 {
		t.Fatal("an expired press was sent", out.Code, e.commits)
	}
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	id = preparedID(t, e.choose(t, "4"))
	e.revision++ // the engine itself refuses: it was asked, so the outcome is unknown
	if out := commitID(id); out.Code != 200 || !strings.Contains(out.Body.String(), `"outcome":"unknown"`) {
		t.Fatalf("%d %s", out.Code, out.Body.String())
	}
}

// Adding to the queue reads and prepares; a screen's own read in between does not refuse it.
func TestQueueAppendSurvivesAnotherScreensRead(t *testing.T) {
	f := newRoomQueueFixture(t)
	f.AppendURI = "spotify:track:BBBBBBBBBBBBBBBBBBBBBB"
	f.PrepareOccurrence = queueAppendID(rowID("a")+"aaaaaaaa", f.AppendURI)
	edit := httptest.NewRequest(http.MethodGet, "/api/room-queue/state?account_user_id="+f.Scope.Account+"&target_id="+f.Scope.Target+"&room_id=r0&homepod_id=42", nil)
	edit.Header.Set("X-PodConnect-Queue-Edit", "1")
	out := httptest.NewRecorder()
	roomQueueStateHandler(out, edit)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "enqueue_track") {
		t.Fatal(out.Code, out.Body.String())
	}
	rpc := roomQueueRPC
	roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
		raw, err := rpc(ctx, base, method, path, body, autoplay)
		if strings.HasPrefix(path, "/player/room_transport/bound-queue?") {
			raw = bytes.Replace(raw, []byte(strings.Repeat("a", 32)), []byte(strings.Repeat("e", 32)), 1)
		}
		return raw, err
	}
	if f.read(t, "1").Code != 200 { // the wall's own read
		t.Fatal("read")
	}
	body, _ := json.Marshal(map[string]any{"scope": f.Scope, "native": f.Owner, "route": f.Route,
		"queue": map[string]any{"observation_id": strings.Repeat("a", 32), "session_id": "session", "queue_revision": 7, "track_uri": f.AppendURI}})
	out = httptest.NewRecorder()
	roomQueuePrepareHandler(out, httptest.NewRequest(http.MethodPost, "/api/room-queue/prepare", bytes.NewReader(body)))
	if out.Code != 200 {
		t.Fatalf("adding to the queue was refused: %d %s", out.Code, out.Body.String())
	}
	heal := currentHeal()
	if !accepted(roomQueueCommit(t)) || heal.superseded() {
		t.Fatal("adding to the queue stopped what plays, or was lost")
	}
}

// A press that is never sent leaves the radio playing; one that is sent takes the speaker from it.
func TestQueuePressStopsTheRadioOnlyWhenSent(t *testing.T) {
	p, _, spotify := newTestRadio(t)
	spotify.route = "r0"
	if err := radioStart(t, p, "press-1", "p1", "r0", nil); err != nil {
		t.Fatal(err)
	}
	e := newJumpEngine(t)
	if out := e.choose(t, "4"); out.Code != 409 || !p.playingOn("r0") {
		t.Fatal("a refused choice stopped the radio", out.Code)
	}
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	older := preparedID(t, e.choose(t, "4"))
	heal := currentHeal()
	if err := radioStart(t, p, "press-2", "p1", "r0", nil); err != nil {
		t.Fatal(err)
	}
	if !heal.superseded() {
		t.Fatal("a resume lives on after the radio took the speaker")
	}
	if out := commitID(older); out.Code != 409 || e.commits != 0 || !p.playingOn("r0") {
		t.Fatal("an older press took the speaker from a newer radio start", out.Code)
	}
	if e.read(t).Code != 200 || !accepted(commitID(preparedID(t, e.choose(t, "4")))) || p.playingOn("r0") {
		t.Fatal("the newest press did not take the speaker")
	}
}

// Adding a song and pressing a row use the same single preparation: whichever is pushed out was not sent, and is not
// told that a newer wish won.
func TestQueueAppendAndPressPushEachOtherOutHonestly(t *testing.T) {
	for _, append := range []bool{false, true} {
		e := newJumpEngine(t)
		if e.read(t).Code != 200 {
			t.Fatal("read")
		}
		id := preparedID(t, e.choose(t, "4"))
		roomQueueStore.Lock()
		roomQueueStore.Prepared.Append = append
		putAsideRoomQueuePrepared("newer_choice", !append)
		roomQueueStore.Unlock()
		if out := commitID(id); out.Code != 409 || strings.Contains(out.Body.String(), "superseded") || e.commits != 0 {
			t.Fatalf("%d %s", out.Code, out.Body.String())
		}
	}
}

// »Add to queue« while a next is on its way to the engine: the engine would refuse the queue it was chosen from, and the
// caller could not know that nothing was added. It is refused before the engine is asked, and may be made again.
func TestQueueAppendWaitsForARunningSkip(t *testing.T) {
	e := newJumpEngine(t)
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	id := preparedID(t, e.choose(t, "4"))
	roomQueueStore.Lock()
	roomQueueStore.Prepared.Append = true
	roomQueueStore.Unlock()
	roomControlOrder.gen.Add(1)
	roomControlOrder.mu.Lock()
	roomControlMoves()
	time.AfterFunc(100*time.Millisecond, func() {
		e.revision++
		roomControlOrder.mu.Unlock()
	})
	if out := commitID(id); out.Code != 409 || !strings.Contains(out.Body.String(), "engine moved") || e.commits != 0 {
		t.Fatalf("%d %s, sent %d", out.Code, out.Body.String(), e.commits)
	}
}

// Six quick presses on next or previous reach the engine as six, one at a time, however slowly it loads each song.
func TestSixQuickSkipsAreSentOnceEachInTurn(t *testing.T) {
	for _, action := range []string{"next", "previous"} {
		t.Run(action, func(t *testing.T) {
			f := newControlFixture(t)
			f.bindingRoom = "r7"
			engine := http.DefaultTransport
			var running, most, sent atomic.Int32
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/player/next" || r.URL.Path == "/player/prev" {
					most.Store(max(most.Load(), running.Add(1)))
					time.Sleep(30 * time.Millisecond)
					running.Add(-1)
					sent.Add(1)
				}
				return engine.RoundTrip(r)
			})
			var presses sync.WaitGroup
			for i := 0; i < 6; i++ {
				presses.Add(1)
				go func() {
					defer presses.Done()
					if code, reply := roomControl(t, `{"room_id":"r7","action":"`+action+`"}`); code != 200 || !reply.OK {
						t.Errorf("press lost: %d %+v", code, reply)
					}
				}()
			}
			presses.Wait()
			if sent.Load() != 6 || most.Load() != 1 {
				t.Fatalf("sent %d, at once %d", sent.Load(), most.Load())
			}
		})
	}
}

// A row the last jump went past is still on a screen: it can be chosen, on the engine's own observation, also while the
// rows to come are Spotify's own suggestions. An older Control, which does not ask, sees no new field.
func TestQueuePassedRowCanBeChosen(t *testing.T) {
	for _, preview := range []bool{false, true} {
		f := newRoomQueueFixture(t)
		f.PrepareOccurrence = rowID("9")
		rpc := roomQueueRPC
		roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
			raw, err := rpc(ctx, base, method, path, body, autoplay)
			var n nativeRoomQueueState
			if err != nil || !strings.HasPrefix(path, "/player/room_transport/bound-queue?") || json.Unmarshal(raw, &n) != nil {
				if strings.HasSuffix(path, "/bound-prepare") && autoplay {
					t.Error("a passed row was asked for as a suggestion")
				}
				return raw, err
			}
			n.Playing, n.Passed = rowID("7"), []string{rowID("8"), rowID("9")}
			if preview {
				side, _ := json.Marshal(nativeQueueAutoplayPreview{Kind: "preview", Observation: strings.Repeat("e", 32), Revision: n.Revision, Expires: 9000,
					Items:      []queueNativeItem{{rowID("5"), 0, "spotify:track:AAAAAAAAAAAAAAAAAAAAAA", false}},
					DisplayIDs: map[string]string{rowID("5"): "display-" + rowID("6")}})
				n.Items, n.Metadata, n.Autoplay = []queueNativeItem{}, nil, (*json.RawMessage)(&side)
			}
			return json.Marshal(n)
		}
		header := []string{}
		if preview {
			header = append(header, "1")
		}
		if out := f.read(t, header...); out.Code != 200 || strings.Contains(out.Body.String(), "passed") || strings.Contains(out.Body.String(), "playing") {
			t.Fatal(preview, out.Code, out.Body.String())
		}
		q := url.Values{"account_user_id": {f.Scope.Account}, "target_id": {f.Scope.Target}, "room_id": {f.Scope.Room}, "homepod_id": {f.Scope.Homepod}}
		request, out := httptest.NewRequest(http.MethodGet, "/api/room-queue/state?"+q.Encode(), nil), httptest.NewRecorder()
		request.Header.Set(roomQueuePassedHeader, "1")
		if preview {
			request.Header.Set(roomQueueAutoplayHeader, "1")
		}
		roomQueueStateHandler(out, request)
		var reply struct {
			Queue struct {
				Observation string   `json:"observation_id"`
				Playing     string   `json:"playing"`
				Passed      []string `json:"passed"`
			} `json:"queue"`
		}
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &reply) != nil || reply.Queue.Playing != rowID("7") || len(reply.Queue.Passed) != 2 {
			t.Fatal(preview, out.Code, out.Body.String())
		}
		if gone := f.prepareSelection(t, queueSelection{reply.Queue.Observation, "session", 7, rowID("7")}); gone.Code != 409 {
			t.Fatal("the playing row was taken as a choice")
		}
		if out := f.prepareSelection(t, queueSelection{reply.Queue.Observation, "session", 7, rowID("9")}); out.Code != 200 {
			t.Fatal(preview, out.Code, out.Body.String())
		}
		if f.LastSelection.Observation != strings.Repeat("a", 32) || f.LastSelection.Occurrence != rowID("9") {
			t.Fatal("not chosen on the engine's own observation", f.LastSelection)
		}
	}
}

// Control selects the room before it starts a chosen song there. From then on an older queue press or resume is not
// sent; a plain move of the music changes nothing for them.
func TestAStartOnItsWayIsNewerThanQueueAndResume(t *testing.T) {
	for _, start := range []bool{false, true} {
		e := newJumpEngine(t)
		if e.read(t).Code != 200 {
			t.Fatal("read")
		}
		id, healing := preparedID(t, e.choose(t, "4")), currentHeal()
		request := httptest.NewRequest(http.MethodPost, "/api/room-switch", strings.NewReader(`{}`))
		if start {
			request.Header.Set("X-Podconnect-Start", "1")
		}
		roomSwitchHandler(httptest.NewRecorder(), request)
		if healing.superseded() != start {
			t.Fatal("resume", start)
		}
		if out := commitID(id); start != (out.Code == 409 && strings.Contains(out.Body.String(), "superseded")) || start != (e.commits == 0) {
			t.Fatal("queue press", start, out.Code, out.Body.String())
		}
	}
}

// Play pressed just after a row chooses no other song. The row is not sent on a queue the resume may have changed, but
// it is not called overtaken either: it may be made again. Anything else that came after it still wins.
func TestQueuePressIsNotOvertakenByAResume(t *testing.T) {
	for _, test := range []struct {
		name       string
		others     uint64
		superseded bool
	}{{"resume", 0, false}, {"resume and next", 1, true}} {
		e := newJumpEngine(t)
		if e.read(t).Code != 200 {
			t.Fatal("read")
		}
		id := preparedID(t, e.choose(t, "4"))
		resumePlace()
		roomControlOrder.gen.Add(test.others)
		if out := commitID(id); out.Code != 409 || strings.Contains(out.Body.String(), "superseded") != test.superseded || e.commits != 0 {
			t.Fatal(test.name, out.Code, out.Body.String())
		}
	}
}

// The heard songs are told to a Control that asks for them, also when there are none, and are chosen like any row.
func TestQueuePlayedRowCanBeChosen(t *testing.T) {
	song := "spotify:track:AAAAAAAAAAAAAAAAAAAAAA"
	for _, heard := range [][]queuePlayedItem{{}, {{rowID("8"), song, false}, {rowID("9"), song, true}}} {
		f := newRoomQueueFixture(t)
		f.PrepareOccurrence = rowID("9")
		rpc := roomQueueRPC
		wrong := false
		roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
			raw, err := rpc(ctx, base, method, path, body, autoplay)
			var n nativeRoomQueueState
			if err != nil || !strings.HasPrefix(path, "/player/room_transport/bound-queue?") || json.Unmarshal(raw, &n) != nil {
				return raw, err
			}
			rows := heard
			if wrong {
				rows = []queuePlayedItem{{n.Items[0].ID, song, false}}
			}
			fields := map[string]any{}
			if err = json.Unmarshal(raw, &fields); err != nil {
				return nil, err
			}
			fields["played"] = rows // The engine always says it, also when it is none.
			return json.Marshal(fields)
		}
		q := url.Values{"account_user_id": {f.Scope.Account}, "target_id": {f.Scope.Target}, "room_id": {f.Scope.Room}, "homepod_id": {f.Scope.Homepod}}
		read := func(ask bool) *httptest.ResponseRecorder {
			request, out := httptest.NewRequest(http.MethodGet, "/api/room-queue/state?"+q.Encode(), nil), httptest.NewRecorder()
			if ask {
				request.Header.Set(roomQueuePlayedHeader, "1")
			}
			roomQueueStateHandler(out, request)
			return out
		}
		if out := read(false); out.Code != 200 || strings.Contains(out.Body.String(), "played") {
			t.Fatal("an older Control was told", out.Code, out.Body.String())
		}
		var reply struct {
			Queue struct {
				Observation string             `json:"observation_id"`
				Played      *[]queuePlayedItem `json:"played"`
			} `json:"queue"`
		}
		if out := read(true); json.Unmarshal(out.Body.Bytes(), &reply) != nil || reply.Queue.Played == nil || !slices.Equal(*reply.Queue.Played, heard) {
			t.Fatal(out.Code, out.Body.String())
		}
		out := f.prepareSelection(t, queueSelection{reply.Queue.Observation, "session", 7, rowID("9")})
		if (out.Code == 200) != (len(heard) > 0) {
			t.Fatal(len(heard), out.Code, out.Body.String())
		}
		if wrong = true; read(true).Code != 409 {
			t.Fatal("a heard row with the id of one to come was believed")
		}
	}
}

// Twenty rows to come and twenty heard, each with a long name, are still one queue.
func TestQueueWithAllItsNamesIsNotTooLong(t *testing.T) {
	newRoomQueueFixture(t)
	song, row := func(n int) string { return fmt.Sprintf("spotify:track:%022d", n) }, func(n int) string { return fmt.Sprintf("%024x", n) }
	reply := nativeRoomQueueState{}
	raw, err := roomQueueRPC(context.Background(), "", http.MethodGet, "/player/room_transport/bound-queue?", nil, false)
	if err != nil || json.Unmarshal(raw, &reply) != nil {
		t.Fatal(err)
	}
	reply.Items, reply.Metadata = nil, map[string]queueDisplayMetadata{}
	for i := range 20 {
		reply.Items = append(reply.Items, queueNativeItem{row(i + 1), i, song(i), false})
		reply.Played = append(reply.Played, queuePlayedItem{row(i + 101), song(i + 20), false})
		reply.Passed = append(reply.Passed, row(i+201))
	}
	for i := range 40 {
		reply.Metadata[song(i)] = queueDisplayMetadata{Name: strings.Repeat("n", 235), Artist: "a"} // the 12 KB of names the engine allows
	}
	if raw, err = json.Marshal(reply); err != nil {
		t.Fatal(err)
	}
	if err = queueClosedJSON(raw, &nativeRoomQueueState{}); err != nil {
		t.Fatal(len(raw), "bytes:", err)
	}
}

// One song plays and Spotify's suggestions come after it: the songs already heard keep their names.
func TestQueueHeardSongsKeepTheirNamesBeforeSuggestions(t *testing.T) {
	heard, next, row := "spotify:track:"+strings.Repeat("A", 22), "spotify:track:"+strings.Repeat("B", 22), strings.Repeat("2", 24)
	side, _ := json.Marshal(nativeQueueAutoplayPreview{Kind: "preview", Observation: strings.Repeat("e", 32), Revision: 7, Expires: 9000,
		Items: []queueNativeItem{{row, 0, next, false}}, DisplayIDs: map[string]string{row: "display-" + strings.Repeat("c", 24)},
		Metadata: map[string]queueDisplayMetadata{next: {Name: "Next", Artist: "B"}}})
	raw := json.RawMessage(side)
	n := nativeRoomQueueState{Observation: strings.Repeat("a", 32), Revision: 7, Expires: 9000, Items: []queueNativeItem{}, Autoplay: &raw,
		Played: []queuePlayedItem{{strings.Repeat("8", 24), heard, false}}, Metadata: map[string]queueDisplayMetadata{heard: {Name: "Heard", Artist: "A"}}}
	if _, ok := projectQueueAutoplay(&n, true); !ok || n.Metadata[next].Name != "Next" || n.Metadata[heard].Name != "Heard" {
		t.Fatal(ok, n.Metadata)
	}
}
