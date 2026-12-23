package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type roomQueueFixture struct {
	AppendURI          string
	AppendFault        string
	Autoplay           json.RawMessage
	EmptyOrdinary      bool
	PrepareOccurrence  string
	DenyAutoplay       bool
	AutoplayReads      []bool
	AutoplayPrepares   []bool
	LastSelection      queueSelection
	Metadata           map[string]queueDisplayMetadata
	Scope              roomTransportScope
	Owner              roomTransportIdentity
	Route              outputTransportIdentity
	Writer             queueWriterProof
	Claim              startClaim
	Writes             []string
	OldC               bool
	ForeignC           bool
	BadCommit          bool
	RetireStage        bool
	BusyReadAfterStage bool
	CExpires           int
	CDelay             time.Duration
}

func newRoomQueueFixture(t *testing.T) *roomQueueFixture {
	t.Helper()
	claim, target, _ := queueFixture(t)
	claim.Proof.HomepodID = "42"
	claim.Proof.OutputVolume = 27
	claim.Proof.AliasBinding.Incarnation = strings.Repeat("e", 32)
	f := &roomQueueFixture{
		Scope:    roomTransportScope{target, "r0", "42", "native-user"},
		Owner:    roomTransportIdentity{"native-user", target, "r0", "42", "connection", "session", claim.Proof.AliasBinding.Incarnation, claim.Proof.AliasBinding.Registry, 1},
		Route:    outputTransportIdentity{"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "42", "1", "2", "3", "4", "5", "6", configuredTransportInput(claim)},
		Writer:   queueWriterProof{queueProcessProof{"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "123", "456"}, "0", queuePipeProof{"7", "8", "fifo"}, "0", "1", configuredTransportInput(claim)},
		Claim:    claim,
		CExpires: 10000,
	}
	oldClaim, oldRPC := roomQueueClaim, roomQueueRPC
	roomTransportStore.Lock()
	oldTransportBusy := roomTransportStore.Busy
	roomTransportStore.Busy = false
	roomTransportStore.Unlock()
	roomQueueStore.Lock()
	roomQueueStore.Read, roomQueueStore.Earlier = nil, nil
	roomQueueStore.Prepared = nil
	roomQueueStore.Unlock()
	t.Cleanup(func() {
		roomQueueClaim, roomQueueRPC = oldClaim, oldRPC
		roomTransportStore.Lock()
		roomTransportStore.Busy = oldTransportBusy
		roomTransportStore.Unlock()
		roomQueueStore.Lock()
		roomQueueStore.Read, roomQueueStore.Earlier = nil, nil
		roomQueueStore.Prepared, roomQueueStore.Replaced = nil, ""
		roomQueueStore.Unlock()
	})
	roomQueueClaim = func(room, target string) (startClaim, bool) {
		return f.Claim, room == f.Scope.Room && target == f.Scope.Target
	}
	roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if method == http.MethodPost && !strings.HasSuffix(path, "/bound-state") {
			f.Writes = append(f.Writes, path)
		}
		switch {
		case strings.HasPrefix(path, "/player/room_transport/bound-queue?"):
			f.AutoplayReads = append(f.AutoplayReads, autoplay)
			state := nativeRoomQueueState{"podconnect.native_room_queue_state.v1", true, roomQueuePurpose, f.Owner, strings.Repeat("a", 32), 7, 10000, []queueNativeItem{{strings.Repeat("1", 24), 0, "spotify:track:AAAAAAAAAAAAAAAAAAAAAA", true}, {strings.Repeat("2", 24), 1, "spotify:track:AAAAAAAAAAAAAAAAAAAAAA", false}}, f.Metadata, false, f.Writer, false, nil, "", nil, nil}
			if f.AppendFault == "empty" {
				state.Items = []queueNativeItem{}
			}
			if autoplay {
				if f.Autoplay != nil {
					state.Autoplay = &f.Autoplay
				}
				if f.EmptyOrdinary {
					state.Items = []queueNativeItem{}
				}
			}
			return json.Marshal(state)
		case path == "/api/outputs/42/transport/bound-state":
			var request struct {
				Owner  roomTransportIdentity `json:"native_owner"`
				Writer queueWriterProof      `json:"writer_proof"`
			}
			if queueClosedJSON(body, &request) != nil || request.Owner != f.Owner || request.Writer != f.Writer {
				t.Fatalf("C queue state omitted exact owner/writer: %s", body)
			}
			if f.OldC {
				return json.Marshal(outputTransportState{"podconnect.output_transport_state.v2", true, f.Route, false, []string{"next"}, false, false, true})
			}
			if f.BusyReadAfterStage && len(f.Writes) > 1 {
				return json.Marshal(outputRoomQueueState{"podconnect.output_queue_state.v1", true, roomQueuePurpose, f.Route, true, []string{}, f.Owner, f.Writer, false})
			}
			return json.Marshal(outputRoomQueueState{"podconnect.output_queue_state.v1", true, roomQueuePurpose, f.Route, false, []string{"queue"}, f.Owner, f.Writer, false})
		case path == "/player/room_transport/bound-prepare":
			var request struct {
				Account  string         `json:"account_user_id"`
				Target   string         `json:"target_id"`
				Room     string         `json:"room_id"`
				Homepod  string         `json:"homepod_id"`
				Action   string         `json:"action"`
				Percent  int            `json:"volume_percent"`
				Queue    queueSelection `json:"queue"`
				TrackURI string         `json:"track_uri,omitempty"`
			}
			if queueClosedJSON(body, &request) != nil || request.Action != "queue" || request.Percent != 0 || request.TrackURI != f.AppendURI || request.Queue.Occurrence != f.prepareOccurrence() || request.Room != "r0" || request.Homepod != "42" {
				t.Fatalf("native selected exact occurrence incorrectly: %s", body)
			}
			f.AutoplayPrepares = append(f.AutoplayPrepares, autoplay)
			f.LastSelection = request.Queue
			if autoplay && f.DenyAutoplay {
				return nil, fmt.Errorf("native prospective selection denied")
			}
			if f.RetireStage {
				f.Claim.RT.live.beginRun(nil)
			}
			return json.Marshal(nativeRoomQueuePrepare{"podconnect.native_room_queue_prepare.v1", roomQueuePurpose, strings.Repeat("b", 32), f.Owner, "1", "queue", 0, strings.Repeat("c", 64), 5000, request.Queue, f.Writer})
		case path == "/api/outputs/42/transport/bound-prepare":
			var request struct {
				PrepareID string                `json:"native_prepare_id"`
				Digest    string                `json:"args_digest"`
				Action    string                `json:"action"`
				Owner     roomTransportIdentity `json:"native_owner"`
				Revision  string                `json:"native_revision"`
				Queue     queueSelection        `json:"queue"`
				Writer    queueWriterProof      `json:"writer_proof"`
			}
			if queueClosedJSON(body, &request) != nil || request.Action != "queue" || request.Writer != f.Writer || request.Queue.Occurrence != f.prepareOccurrence() || request.Digest != strings.Repeat("c", 64) {
				t.Fatalf("C pin omitted exact queue/writer/digest: %s", body)
			}
			route := f.Route
			if f.ForeignC {
				route.Input = "99"
			}
			if f.CDelay > 0 {
				time.Sleep(f.CDelay)
			}
			return json.Marshal(outputRoomQueuePrepare{"podconnect.output_queue_prepare.v1", true, roomQueuePurpose, strings.Repeat("d", 32), route, f.Owner, "1", strings.Repeat("b", 32), strings.Repeat("c", 64), request.Queue, f.Writer, f.CExpires})
		case path == "/player/room_transport/bound-commit":
			var request struct {
				PrepareID string `json:"prepare_id"`
				Token     string `json:"own_tone_token"`
			}
			if queueClosedJSON(body, &request) != nil || request.PrepareID != strings.Repeat("b", 32) || request.Token != strings.Repeat("d", 32) {
				t.Fatalf("manager commit lacked private C token: %s", body)
			}
			if f.BadCommit {
				return []byte(`{"schema":"wrong"}`), nil
			}
			schema, revision := "podconnect.native_room_queue_commit.v1", f.LastSelection.Revision
			if f.AppendURI != "" && f.AppendFault != "missing_proof" {
				schema = "podconnect.native_room_queue_append.v1"
				if f.AppendFault != "old_revision" {
					revision++
				}
			}
			return json.Marshal(map[string]any{"schema": schema, "accepted_native": true, "purpose": roomQueuePurpose, "prepare_id": request.PrepareID, "observation_id": f.LastSelection.Observation, "occurrence_id": f.LastSelection.Occurrence, "queue_revision": revision, "native_owner": f.Owner, "native_revision": "1", "args_digest": strings.Repeat("c", 64), "physical_result_verified": false})
		default:
			t.Fatalf("unexpected queue RPC %s %s", method, path)
			return nil, fmt.Errorf("unexpected queue RPC")
		}
	}
	return f
}
func (f *roomQueueFixture) prepareOccurrence() string {
	if f.PrepareOccurrence != "" {
		return f.PrepareOccurrence
	}
	return strings.Repeat("2", 24)
}
func (f *roomQueueFixture) read(t *testing.T, autoplay ...string) *httptest.ResponseRecorder {
	t.Helper()
	q := url.Values{"account_user_id": {f.Scope.Account}, "target_id": {f.Scope.Target}, "room_id": {f.Scope.Room}, "homepod_id": {f.Scope.Homepod}}
	out := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/room-queue/state?"+q.Encode(), nil)
	for _, value := range autoplay {
		request.Header.Add(roomQueueAutoplayHeader, value)
	}
	roomQueueStateHandler(out, request)
	return out
}
func (f *roomQueueFixture) prepare(t *testing.T, occurrence string) *httptest.ResponseRecorder {
	t.Helper()
	return f.prepareSelection(t, queueSelection{strings.Repeat("a", 32), "session", 7, occurrence})
}
func (f *roomQueueFixture) prepareSelection(t *testing.T, selection queueSelection) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(roomQueuePrepareRequest{f.Scope, f.Owner, f.Route, selection})
	out := httptest.NewRecorder()
	roomQueuePrepareHandler(out, httptest.NewRequest(http.MethodPost, "/api/room-queue/prepare", bytes.NewReader(body)))
	return out
}
func roomQueueCommit(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	out := httptest.NewRecorder()
	roomQueueCommitHandler(out, httptest.NewRequest(http.MethodPost, "/api/room-queue/commit", strings.NewReader(`{"prepare_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`)))
	return out
}
func TestRoomQueueMetadataNegotiationPreservesOldAndNewClients(t *testing.T) {
	for _, test := range []struct {
		name     string
		headers  []string
		metadata bool
		expect   bool
	}{
		{"old client old-shaped native", nil, false, false},
		{"old client new manager", nil, true, false},
		{"new client new manager", []string{"1"}, true, true},
		{"new client old-shaped native", []string{"1"}, false, false},
		{"unsupported header", []string{"2"}, true, false},
		{"duplicate headers", []string{"1", "1"}, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRoomQueueFixture(t)
			if test.metadata {
				f.Metadata = map[string]queueDisplayMetadata{"spotify:track:AAAAAAAAAAAAAAAAAAAAAA": {Name: "Song", Artist: "Artist", Artwork: "https://i.scdn.co/image/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}
			}
			q := url.Values{"account_user_id": {f.Scope.Account}, "target_id": {f.Scope.Target}, "room_id": {f.Scope.Room}, "homepod_id": {f.Scope.Homepod}}
			request := httptest.NewRequest(http.MethodGet, "/api/room-queue/state?"+q.Encode(), nil)
			for _, value := range test.headers {
				request.Header.Add("X-Podconnect-Queue-Metadata", value)
			}
			result := httptest.NewRecorder()
			roomQueueStateHandler(result, request)
			if result.Code != 200 || strings.Contains(result.Body.String(), `"metadata"`) != test.expect || !strings.Contains(result.Body.String(), `"id":"111111111111111111111111"`) || !strings.Contains(result.Body.String(), `"id":"222222222222222222222222"`) {
				t.Fatal(result.Code, result.Body.String())
			}
			if len(f.Writes) != 0 {
				t.Fatal("read dispatched command", f.Writes)
			}
		})
	}
}

func TestRoomQueueExactDuplicateOccurrenceStagesThenCommitsOnce(t *testing.T) {
	f := newRoomQueueFixture(t)
	if read := f.read(t); read.Code != 200 || !strings.Contains(read.Body.String(), `"play_queue_occurrence"`) {
		t.Fatal(read.Code, read.Body.String())
	}
	if len(f.Writes) != 0 {
		t.Fatal("read caused write", f.Writes)
	}
	stage := f.prepare(t, strings.Repeat("2", 24))
	if stage.Code != 200 || !strings.Contains(stage.Body.String(), `"writer_proof"`) {
		t.Fatal(stage.Code, stage.Body.String())
	}
	if strings.Contains(fmt.Sprint(f.Writes), "bound-commit") {
		t.Fatal("stage caused effect", f.Writes)
	}
	if f.prepare(t, strings.Repeat("2", 24)).Code != 409 {
		t.Fatal("same observation staged twice")
	}
	commit := roomQueueCommit(t)
	if commit.Code != 200 || !strings.Contains(commit.Body.String(), `"outcome":"accepted"`) {
		t.Fatal(commit.Code, commit.Body.String())
	}
	if roomQueueCommit(t).Code != 409 {
		t.Fatal("commit replay admitted")
	}
	want := []string{"/player/room_transport/bound-prepare", "/api/outputs/42/transport/bound-prepare", "/player/room_transport/bound-commit"}
	if fmt.Sprint(f.Writes) != fmt.Sprint(want) || f.Claim.Proof.OutputVolume != 27 {
		t.Fatal("effect path or retained manual volume changed", f.Writes, f.Claim.Proof.OutputVolume)
	}
}
func TestRoomQueueOldCAndForeignOccurrenceNeverStage(t *testing.T) {
	f := newRoomQueueFixture(t)
	f.OldC = true
	// An output without the queue purpose shows the engine's queue read-only: no route, no jump, no custody.
	if read := f.read(t); read.Code != 200 || !readOnlyQueue(read) || roomQueueStore.Read != nil || len(f.Writes) != 0 {
		t.Fatal("old C advertised queue", read.Code, read.Body.String(), f.Writes)
	}
	f.OldC = false
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("3", 24)).Code != 409 || len(f.Writes) != 0 {
		t.Fatal("foreign occurrence reached Native", f.Writes)
	}
}
func TestRoomQueueChangedRouteOrRetiredClaimCannotCommit(t *testing.T) {
	for _, change := range []string{"route", "claim"} {
		t.Run(change, func(t *testing.T) {
			f := newRoomQueueFixture(t)
			if f.read(t).Code != 200 {
				t.Fatal("read")
			}
			if change == "route" {
				f.ForeignC = true
			} else {
				f.RetireStage = true
			}
			if stage := f.prepare(t, strings.Repeat("2", 24)); stage.Code != 409 {
				t.Fatal("stale stage admitted", stage.Code)
			}
			if roomQueueCommit(t).Code != 409 {
				t.Fatal("stale stage committed")
			}
			for _, path := range f.Writes {
				if strings.HasSuffix(path, "/bound-commit") {
					t.Fatal("effect sent", f.Writes)
				}
			}
		})
	}
}
func TestRoomQueueUnknownCommitConsumed(t *testing.T) {
	f := newRoomQueueFixture(t)
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("2", 24)).Code != 200 {
		t.Fatal("prepare")
	}
	f.BadCommit = true
	if commit := roomQueueCommit(t); commit.Code != 200 || !strings.Contains(commit.Body.String(), `"outcome":"unknown"`) || !strings.Contains(commit.Body.String(), `"retry_allowed":false`) {
		t.Fatal(commit.Code, commit.Body.String())
	}
	if roomQueueCommit(t).Code != 409 {
		t.Fatal("unknown replay")
	}
}
func TestRoomQueueRefreshCannotErasePreparedCommit(t *testing.T) {
	f := newRoomQueueFixture(t)
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("2", 24)).Code != 200 {
		t.Fatal("prepare")
	}
	f.BusyReadAfterStage = true
	if refreshed := f.read(t); refreshed.Code != 200 || !readOnlyQueue(refreshed) {
		t.Fatal("busy C unexpectedly admitted a jump", refreshed.Code, refreshed.Body.String())
	}
	if committed := roomQueueCommit(t); committed.Code != 200 || !strings.Contains(committed.Body.String(), `"outcome":"accepted"`) {
		t.Fatal("refresh erased prepared selection", committed.Code, committed.Body.String())
	}
}

// A read alone leaves an unused preparation in place; the newest press replaces it (it used to block every press
// until it expired, which lost the second of two quick presses).
func TestRoomQueueOnlyANewChoiceReplacesAnUnusedPreparation(t *testing.T) {
	f := newRoomQueueFixture(t)
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("2", 24)).Code != 200 {
		t.Fatal("prepare")
	}
	if refreshed := f.read(t); refreshed.Code != 200 {
		t.Fatal("observational refresh", refreshed.Code)
	}
	roomQueueStore.Lock()
	kept := roomQueueStore.Prepared
	roomQueueStore.Unlock()
	if kept == nil {
		t.Fatal("a read put the preparation aside")
	}
	if next := f.prepare(t, strings.Repeat("2", 24)); next.Code != 200 {
		t.Fatal("the newest press was refused", next.Code)
	}
	if committed := roomQueueCommit(t); committed.Code != 200 || !strings.Contains(committed.Body.String(), `"outcome":"accepted"`) {
		t.Fatal("the newest press was lost", committed.Code, committed.Body.String())
	}
}
func TestRoomQueuePrepareBoundsReportedLifetimeByCLease(t *testing.T) {
	f := newRoomQueueFixture(t)
	f.CExpires = 100
	f.CDelay = 30 * time.Millisecond
	if f.read(t).Code != 200 {
		t.Fatal("read")
	}
	stage := f.prepare(t, strings.Repeat("2", 24))
	if stage.Code != 200 {
		t.Fatal(stage.Code, stage.Body.String())
	}
	var response struct {
		Expires int `json:"expires_after_ms"`
	}
	if json.Unmarshal(stage.Body.Bytes(), &response) != nil || response.Expires <= 0 || response.Expires >= f.CExpires {
		t.Fatal("C await failed to age advertised lease", response.Expires)
	}
	roomQueueStore.Lock()
	remaining := time.Until(roomQueueStore.Prepared.Expires)
	roomQueueStore.Unlock()
	if remaining > time.Duration(f.CExpires)*time.Millisecond {
		t.Fatal("stored deadline exceeds C lease", remaining)
	}
}
func TestRoomQueueExpiredCLeaseCannotMintPreparedCommit(t *testing.T) {
	f := newRoomQueueFixture(t)
	f.CExpires = 1
	f.CDelay = 10 * time.Millisecond
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("2", 24)).Code != 409 || roomQueueCommit(t).Code != 409 {
		t.Fatal("expired C lease reached commit")
	}
}
func TestRoomQueueUsesExistingTransportAdmission(t *testing.T) {
	_ = newRoomQueueFixture(t)
	if !acquireRoomQueue() {
		t.Fatal("queue failed shared admission")
	}
	if acquireRoomTransport() {
		releaseRoomTransport()
		t.Fatal("ordinary transport admitted during queue operation")
	}
	releaseRoomQueue()
	if !acquireRoomTransport() {
		t.Fatal("shared admission not released")
	}
	if acquireRoomQueue() {
		releaseRoomQueue()
		t.Fatal("queue admitted during ordinary transport")
	}
	releaseRoomTransport()
}
func TestRoomQueueRejectsUnsafeAccountBeforeCProbe(t *testing.T) {
	for _, test := range []struct {
		account string
		status  int
	}{{"native\nuser", 409}, {"native\"user", 409}, {"native\\user", 409}, {"nativé-user", 409}, {strings.Repeat("a", 161), 400}} {
		t.Run(fmt.Sprintf("%q", test.account), func(t *testing.T) {
			f := newRoomQueueFixture(t)
			f.Scope.Account = test.account
			f.Owner.Account = test.account
			if read := f.read(t); read.Code != test.status || len(f.Writes) != 0 {
				t.Fatal("unsafe account reached C queue capability", read.Code, f.Writes)
			}
		})
	}
}
func TestRoomQueueAcceptsZeroRouteAndSelectionRevision(t *testing.T) {
	f := newRoomQueueFixture(t)
	f.Route.Route = "0"
	f.Route.Selection = "0"
	if read := f.read(t); read.Code != 200 {
		t.Fatal("valid initial route revision rejected", read.Code, read.Body.String())
	}
	if stage := f.prepare(t, strings.Repeat("2", 24)); stage.Code != 200 {
		t.Fatal("valid initial selection revision rejected", stage.Code, stage.Body.String())
	}
	if commit := roomQueueCommit(t); commit.Code != 200 {
		t.Fatal("valid initial route denied at commit", commit.Code, commit.Body.String())
	}
	f.Route.Input = "0"
	if queueRouteValid(f.Route, f.Scope.Homepod) {
		t.Fatal("missing live input generation admitted")
	}
}
func TestRoomQueueRejectsNestedDuplicateAndMissingProof(t *testing.T) {
	for _, raw := range []string{`{"scope":{"room_id":"r0","room_id":"r1"}}`, `{"writer_proof":{"native_process":{"pid":"1","pid":"2"}}}`, `null`} {
		var value map[string]any
		if queueClosedJSON([]byte(raw), &value) == nil {
			t.Fatal("accepted malformed queue JSON", raw)
		}
	}
}

func TestRoomQueueAutoplaySelectsOnlyExactOptedOccurrence(t *testing.T) {
	const uri = "spotify:track:AAAAAAAAAAAAAAAAAAAAAA"
	second := strings.Repeat("2", 24)
	for _, kind := range []string{"preview", "promotion", "old-native", "default", "duplicate-header", "wrong-display-key", "ordinary-priority", "native-denied"} {
		t.Run(kind, func(t *testing.T) {
			f := newRoomQueueFixture(t)
			preview := nativeQueueAutoplayPreview{
				Kind: "preview", DisplayIDs: map[string]string{second: "display-" + strings.Repeat("c", 24)},
				Observation: strings.Repeat("d", 32), Revision: 7, Expires: 4000,
				Items: []queueNativeItem{{second, 0, uri, false}},
			}
			selection := queueSelection{strings.Repeat("a", 32), f.Owner.Session, 7, second}
			var sidecar any = preview
			switch kind {
			case "preview", "native-denied":
				f.EmptyOrdinary = true
				selection.Observation = preview.Observation
				f.DenyAutoplay = kind == "native-denied"
			case "wrong-display-key":
				f.EmptyOrdinary = true
				preview.DisplayIDs = map[string]string{strings.Repeat("9", 24): "display-" + strings.Repeat("c", 24)}
				sidecar = preview
			case "promotion":
				sidecar = nativeQueueAutoplayPromotion{Kind: kind, DisplayIDs: preview.DisplayIDs}
			case "old-native":
				sidecar = nil
			}
			if sidecar != nil {
				f.Autoplay, _ = json.Marshal(sidecar)
			}
			headers := []string{"1"}
			if kind == "default" {
				headers = nil
			}
			if kind == "duplicate-header" {
				headers = []string{"1", "1"}
			}
			out := f.read(t, headers...)
			opted := len(headers) == 1
			if len(f.AutoplayReads) != 1 || f.AutoplayReads[0] != opted || len(f.Writes) != 0 {
				t.Fatalf("queue read negotiated wrongly or dispatched an effect: %v %v", f.AutoplayReads, f.Writes)
			}
			if kind == "wrong-display-key" || kind == "ordinary-priority" {
				if out.Code != http.StatusConflict || roomQueueStore.Read != nil {
					t.Fatal("invalid preview minted action custody", out.Code)
				}
				return
			}
			wantSidecar := kind == "preview" || kind == "promotion" || kind == "native-denied"
			if out.Code != http.StatusOK || strings.Contains(out.Body.String(), `"autoplay"`) != wantSidecar ||
				!strings.Contains(out.Body.String(), selection.Observation) {
				t.Fatal(out.Code, out.Body.String())
			}
			if kind == "preview" {
				oldSelection := selection
				preview.Observation = strings.Repeat("e", 32)
				f.Autoplay, _ = json.Marshal(preview)
				selection.Observation = preview.Observation
				fresh := f.read(t, "1")
				if fresh.Code != http.StatusOK || !strings.Contains(fresh.Body.String(), selection.Observation) ||
					!strings.Contains(fresh.Body.String(), preview.DisplayIDs[second]) ||
					f.prepareSelection(t, oldSelection).Code != http.StatusConflict || len(f.Writes) != 0 {
					t.Fatal("fresh read failed to preserve the display ID and replace old selection authority")
				}
			}
			forged := selection
			forged.Occurrence = "display-" + strings.Repeat("c", 24)
			if attempt := f.prepareSelection(t, forged); attempt.Code != http.StatusConflict || len(f.Writes) != 0 {
				t.Fatal("display identity acquired action authority")
			}
			result := f.prepareSelection(t, selection)
			previewPrepare := kind == "preview" || kind == "native-denied"
			if len(f.AutoplayPrepares) != 1 || f.AutoplayPrepares[0] != previewPrepare || f.LastSelection != selection {
				t.Fatalf("prepare did not dispatch exact selected kind: %v", f.AutoplayPrepares)
			}
			if kind == "native-denied" {
				if result.Code != http.StatusConflict || len(f.Writes) != 1 || f.prepareSelection(t, selection).Code != http.StatusConflict {
					t.Fatal("denied preview retried, fell back, or reached output prepare")
				}
				return
			}
			if result.Code != http.StatusOK || roomQueueCommit(t).Code != http.StatusOK || roomQueueCommit(t).Code != http.StatusConflict {
				t.Fatal("exact action did not commit once")
			}
		})
	}
}

func TestRoomQueueAutoplayPendingCannotStage(t *testing.T) {
	for _, name := range []string{"exact", "foreign-route", "ordinary-rows", "extra-field"} {
		t.Run(name, func(t *testing.T) {
			f := newRoomQueueFixture(t)
			second := strings.Repeat("2", 24)
			if read := f.read(t); read.Code != http.StatusOK || roomQueueStore.Read == nil {
				t.Fatal("initial ordinary read did not establish custody", read.Code)
			}
			f.Autoplay = json.RawMessage(`{"kind":"pending"}`)
			f.EmptyOrdinary = name != "ordinary-rows"
			f.OldC = name == "foreign-route"
			if name == "extra-field" {
				f.Autoplay = json.RawMessage(`{"kind":"pending","display_ids":{}}`)
			}
			out := f.read(t, "1")
			if name == "exact" {
				var response struct {
					Actions  []string        `json:"actions"`
					Autoplay json.RawMessage `json:"autoplay"`
				}
				if err := json.Unmarshal(out.Body.Bytes(), &response); out.Code != http.StatusOK || err != nil ||
					response.Actions == nil || len(response.Actions) != 0 || string(response.Autoplay) != `{"kind":"pending"}` {
					t.Fatal("pending read lacked exact projection or offered actions", out.Code, out.Body.String())
				}
			} else if name == "foreign-route" {
				if out.Code != http.StatusOK || !readOnlyQueue(out) {
					t.Fatal("foreign route offered a jump", out.Code, out.Body.String())
				}
			} else if out.Code != http.StatusConflict {
				t.Fatal("invalid pending read was accepted", out.Code)
			}
			if roomQueueStore.Read != nil || f.prepare(t, second).Code != http.StatusConflict || len(f.Writes) != 0 {
				t.Fatal("pending admitted old or new selection authority")
			}
			if len(f.AutoplayReads) != 2 || !f.AutoplayReads[1] {
				t.Fatal("pending caused another read or fallback", f.AutoplayReads)
			}
		})
	}
}

// Issue #140: every refused queue choice names its first failed check, so a
// Green failure is read from the log instead of guessed.
func TestRoomQueuePrepareRejectionNamesFirstFailedCheck(t *testing.T) {
	f := newRoomQueueFixture(t)
	var out bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(previous) })
	if got := f.prepare(t, strings.Repeat("2", 24)); got.Code != 409 {
		t.Fatal("prepare without a read", got.Code)
	}
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("9", 24)).Code != 409 {
		t.Fatal("foreign occurrence admitted")
	}
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("2", 24)).Code != 200 {
		t.Fatal("prepare")
	}
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("2", 24)).Code != 200 {
		t.Fatal("second preparation refused")
	}
	logged := out.String()
	for _, want := range []string{
		"room_queue_prepare event=rejected stage=no_current_read status=409",
		"room_queue_prepare event=rejected stage=selection_not_in_read status=409",
		"room_queue_prepare event=superseded reason=newer_choice",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("missing %q in %q", want, logged)
		}
	}
	if strings.Contains(logged, f.Scope.Account) || strings.Contains(logged, "session") {
		t.Fatal("identifier leaked into diagnostics", logged)
	}
}

// Two screens (iPad and Mac) read the same room's queue at once. The second read
// waits for the first instead of failing as busy, so neither screen shows an
// empty queue during normal playback (testnoter 13. nov., fejl 4).
func TestRoomQueueConcurrentReadWaitsInsteadOfBusy(t *testing.T) {
	f := newRoomQueueFixture(t)
	if !acquireRoomQueue() {
		t.Fatal("fixture admission unavailable")
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		releaseRoomQueue()
	}()
	if out := f.read(t); out.Code != http.StatusOK {
		t.Fatalf("concurrent queue read failed instead of waiting: %d %s", out.Code, out.Body.String())
	}
}

// A read never waits without bound: a stuck command still yields an honest busy.
func TestRoomQueueReadStillBusyWhenAdmissionStaysHeld(t *testing.T) {
	f := newRoomQueueFixture(t)
	if !acquireRoomQueue() {
		t.Fatal("fixture admission unavailable")
	}
	defer releaseRoomQueue()
	started := time.Now()
	if out := f.read(t); out.Code != http.StatusConflict || !strings.Contains(out.Body.String(), "busy") {
		t.Fatalf("held admission did not reject as busy: %d %s", out.Code, out.Body.String())
	}
	if waited := time.Since(started); waited > roomQueueReadWait+time.Second {
		t.Fatalf("read waited %s, beyond its bound", waited)
	}
}

// Green 2026-11-27 14:42: a tap on a queue row hit an immediate busy 409
// while a queue read held the admission, and the tap fell back to a Web API
// start whose "spotify:webapi:" context later stopped playback. A tap now
// waits briefly for the concurrent read instead of failing as busy.
func TestRoomQueuePrepareWaitsForConcurrentReadInsteadOfBusy(t *testing.T) {
	f := newRoomQueueFixture(t)
	if f.read(t).Code != 200 {
		t.Fatal("read failed")
	}
	if !acquireRoomQueue() {
		t.Fatal("fixture admission unavailable")
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		releaseRoomQueue()
	}()
	if stage := f.prepare(t, strings.Repeat("2", 24)); stage.Code != 200 {
		t.Fatalf("queue tap failed as busy instead of waiting: %d %s", stage.Code, stage.Body.String())
	}
}

// The user's latest start wins: an unconsumed queue preparation can never
// block or later replay over a newer start.
func TestNewStartSupersedesUnconsumedQueuePreparation(t *testing.T) {
	f := newRoomQueueFixture(t)
	if f.read(t).Code != 200 || f.prepare(t, strings.Repeat("2", 24)).Code != 200 {
		t.Fatal("fixture preparation failed")
	}
	start := httptest.NewRecorder()
	startRequest(start, httptest.NewRequest(http.MethodPost, "/api/start-volume", strings.NewReader(`{"room_id":"r0","target_id":"x","policy_revision":"p","alias_incarnation":"i"}`)))
	roomQueueStore.Lock()
	prepared, read := roomQueueStore.Prepared, roomQueueStore.Read
	roomQueueStore.Unlock()
	if prepared != nil || read != nil {
		t.Fatal("a newer start left the older queue preparation in place")
	}
	if commit := roomQueueCommit(t); commit.Code != 409 {
		t.Fatalf("superseded queue tap still committed: %d", commit.Code)
	}
}

// readOnlyQueue: a 200 read that shows the engine's queue without a route or the jump action.
func readOnlyQueue(out *httptest.ResponseRecorder) bool {
	var response struct {
		Route   json.RawMessage `json:"route"`
		Actions []string        `json:"actions"`
	}
	return json.Unmarshal(out.Body.Bytes(), &response) == nil && string(response.Route) == "null" &&
		response.Actions != nil && len(response.Actions) == 0
}

// Green 30 Nov 09:18: paused (OwnTone stopped), the room's queue is the engine's and is shown at once: rows,
// read-only. A paused engine's HomePod has no session, so OwnTone's bound-state is never asked.
func TestRoomQueuePausedShowsNativeQueueWithoutOutput(t *testing.T) {
	f := newRoomQueueFixture(t)
	outputReads := 0
	rpc := roomQueueRPC
	roomQueueRPC = func(ctx context.Context, base, method, path string, body []byte, autoplay bool) ([]byte, error) {
		if strings.HasSuffix(path, "/bound-state") {
			outputReads++
			return nil, fmt.Errorf("OwnTone answered 409")
		}
		return rpc(ctx, base, method, path, body, autoplay)
	}
	f.Claim.RT.live.mu.Lock()
	f.Claim.RT.live.st.Active, f.Claim.RT.live.st.Paused = true, true
	f.Claim.RT.live.mu.Unlock()
	for i := 0; i < 3; i++ {
		read := f.read(t)
		var response struct {
			Queue struct {
				Items []queueNativeItem `json:"items"`
			} `json:"queue"`
		}
		if read.Code != 200 || !readOnlyQueue(read) || json.Unmarshal(read.Body.Bytes(), &response) != nil ||
			len(response.Queue.Items) != 2 {
			t.Fatal("paused queue not shown", i, read.Code, read.Body.String())
		}
	}
	if outputReads != 0 {
		t.Fatal("a paused engine's route was read from OwnTone", outputReads)
	}
	if f.prepare(t, strings.Repeat("2", 24)).Code != 409 || len(f.Writes) != 0 {
		t.Fatal("read-only queue staged a jump", f.Writes)
	}
}

// A short context rest is followed by the exact autoplay preview rows, up to
// 20. A context row selects through the ordinary observation; an appended row
// selects its own native preview occurrence, like an all-autoplay read.
func TestRoomQueueContextTailAppendsAutoplayRows(t *testing.T) {
	const uri = "spotify:track:BBBBBBBBBBBBBBBBBBBBBB"
	tailItems := func(count int) ([]queueNativeItem, map[string]string) {
		items, ids := []queueNativeItem{}, map[string]string{}
		for i := 0; i < count; i++ {
			id := fmt.Sprintf("%024x", 0xabc000+i)
			items = append(items, queueNativeItem{id, i, uri, false})
			ids[id] = fmt.Sprintf("display-%024x", 0xdef000+i)
		}
		return items, ids
	}
	for _, name := range []string{"select-tail", "select-context", "capped", "queued-row", "wrong-revision", "not-opted"} {
		t.Run(name, func(t *testing.T) {
			f := newRoomQueueFixture(t)
			count := 3
			if name == "capped" {
				count = 20
			}
			items, ids := tailItems(count)
			tail := nativeQueueAutoplayPreview{Kind: "tail", DisplayIDs: ids, Observation: strings.Repeat("d", 32), Revision: 7, Expires: 4000, Items: items,
				Metadata: map[string]queueDisplayMetadata{uri: {"Autoplay Song", "Artist", ""}}}
			if name == "queued-row" {
				tail.Items[0].Queued = true
			}
			if name == "wrong-revision" {
				tail.Revision = 8
			}
			f.Autoplay, _ = json.Marshal(tail)
			headers := []string{"1"}
			if name == "not-opted" {
				headers = nil
			}
			out := f.read(t, headers...)
			if name == "queued-row" || name == "wrong-revision" {
				if out.Code != http.StatusConflict || roomQueueStore.Read != nil {
					t.Fatal("invalid tail was accepted", out.Code, out.Body.String())
				}
				return
			}
			var response struct {
				Queue struct {
					Observation string            `json:"observation_id"`
					Items       []queueNativeItem `json:"items"`
					Truncated   bool              `json:"truncated"`
				} `json:"queue"`
				Autoplay *queueAutoplayDisplay `json:"autoplay"`
			}
			if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &response) != nil {
				t.Fatal(out.Code, out.Body.String())
			}
			if name == "not-opted" {
				if len(response.Queue.Items) != 2 || response.Autoplay != nil {
					t.Fatal("tail reached a client that did not opt in", out.Body.String())
				}
				return
			}
			want := min(2+count, 20)
			if response.Queue.Observation != strings.Repeat("a", 32) || len(response.Queue.Items) != want ||
				response.Queue.Truncated != (name == "capped") || response.Autoplay == nil ||
				response.Autoplay.Kind != "promotion" || len(response.Autoplay.DisplayIDs) != want-2 {
				t.Fatal("tail not appended under the context's observation", out.Body.String())
			}
			for i, item := range response.Queue.Items {
				if item.Position != i || (i >= 2) != (response.Autoplay.DisplayIDs[item.ID] != "") {
					t.Fatal("tail rows misplaced or unmarked", out.Body.String())
				}
			}
			roomQueueStore.Lock()
			label := roomQueueStore.Read.Native.Metadata[uri]
			roomQueueStore.Unlock()
			if label.Name != "Autoplay Song" {
				t.Fatal("tail metadata lost")
			}
			selection := queueSelection{strings.Repeat("a", 32), f.Owner.Session, 7, strings.Repeat("2", 24)}
			wantNative := selection
			if name != "select-context" {
				selection.Occurrence = items[0].ID
				f.PrepareOccurrence = items[0].ID
				wantNative = queueSelection{tail.Observation, f.Owner.Session, 7, items[0].ID}
			}
			if name == "capped" {
				// A row beyond the 20 shown has no authority at all.
				beyond := selection
				beyond.Occurrence = items[18].ID
				if f.prepareSelection(t, beyond).Code != http.StatusConflict || len(f.Writes) != 0 {
					t.Fatal("hidden tail row was selectable")
				}
				if f.read(t, "1").Code != http.StatusOK {
					t.Fatal("re-read")
				}
			}
			result := f.prepareSelection(t, selection)
			var staged struct {
				Queue queueSelection `json:"queue"`
			}
			if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &staged) != nil || staged.Queue != selection {
				t.Fatal("prepare did not echo the client's selection", result.Code, result.Body.String())
			}
			if len(f.AutoplayPrepares) != 1 || f.AutoplayPrepares[0] != (name != "select-context") || f.LastSelection != wantNative {
				t.Fatalf("row did not select its own native authority: %v %v", f.AutoplayPrepares, f.LastSelection)
			}
			if roomQueueCommit(t).Code != http.StatusOK || roomQueueCommit(t).Code != http.StatusConflict {
				t.Fatal("exact action did not commit once")
			}
		})
	}
}

// A long or truncated context never carries a tail.
func TestRoomQueueContextTailNeedsShortCompleteRest(t *testing.T) {
	f := newRoomQueueFixture(t)
	n := nativeRoomQueueState{Observation: strings.Repeat("a", 32), Revision: 7, Expires: 5000, Owner: f.Owner}
	tail, _ := json.Marshal(nativeQueueAutoplayPreview{Kind: "tail", DisplayIDs: map[string]string{strings.Repeat("3", 24): "display-" + strings.Repeat("c", 24)},
		Observation: strings.Repeat("d", 32), Revision: 7, Expires: 4000, Items: []queueNativeItem{{strings.Repeat("3", 24), 0, "spotify:track:BBBBBBBBBBBBBBBBBBBBBB", false}}})
	for _, rows := range []int{0, queueAutoplayTailBelow} {
		for _, truncated := range []bool{false, true} {
			if rows == 0 && !truncated {
				continue
			}
			state := n
			state.Items = []queueNativeItem{}
			for i := 0; i < rows; i++ {
				state.Items = append(state.Items, queueNativeItem{fmt.Sprintf("%024x", i+1), i, "spotify:track:AAAAAAAAAAAAAAAAAAAAAA", false})
			}
			state.Truncated = truncated
			raw := json.RawMessage(tail)
			state.Autoplay = &raw
			if _, ok := projectQueueAutoplay(&state, true); ok {
				t.Fatalf("tail accepted for rows=%d truncated=%v", rows, truncated)
			}
		}
	}
}
