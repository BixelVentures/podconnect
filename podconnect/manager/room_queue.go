package main

// Room queue selection is a separate, one-use bound transport purpose. Read
// observes native and C ownership; prepare stages one exact occurrence without
// an effect; commit is the only possible-effect dispatch.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const roomQueuePurpose = "queue_occurrence_v1"
const roomQueueAutoplayHeader = "X-Podconnect-Queue-Autoplay"

// An older Control refuses a queue with fields it does not know: it gets the passed and the heard rows only when it asks for them.
const (
	roomQueuePassedHeader = "X-Podconnect-Queue-Passed"
	roomQueuePlayedHeader = "X-Podconnect-Queue-Played"
)

func askedFor(r *http.Request, header string) bool {
	values := r.Header.Values(header)
	return len(values) == 1 && values[0] == "1"
}

// queuePlayedItem is a song that was heard before the playing one.
type queuePlayedItem struct {
	ID     string `json:"id"`
	URI    string `json:"uri"`
	Queued bool   `json:"queued"`
}

type queueSelection struct {
	Observation string `json:"observation_id"`
	Session     string `json:"session_id"`
	Revision    uint64 `json:"queue_revision"`
	Occurrence  string `json:"occurrence_id"`
}
type queueProcessProof struct {
	BootID string `json:"boot_id"`
	PID    string `json:"pid"`
	Start  string `json:"proc_start_ticks"`
}
type queuePipeProof struct {
	Device string `json:"device"`
	Inode  string `json:"inode"`
	Type   string `json:"type"`
}
type queueWriterProof struct {
	Process        queueProcessProof `json:"native_process"`
	FD             string            `json:"writer_fd"`
	Pipe           queuePipeProof    `json:"pipe_identity"`
	Epoch          string            `json:"source_epoch"`
	OpenGeneration string            `json:"open_generation"`
	InputDigest    string            `json:"input_path_digest"`
}
type queueDisplayMetadata struct {
	Name    string `json:"name"`
	Artist  string `json:"artist"`
	Artwork string `json:"artwork,omitempty"`
}
type nativeRoomQueueState struct {
	Schema      string                          `json:"schema"`
	Ready       bool                            `json:"ready"`
	Purpose     string                          `json:"purpose"`
	Owner       roomTransportIdentity           `json:"native_owner"`
	Observation string                          `json:"observation_id"`
	Revision    uint64                          `json:"queue_revision"`
	Expires     int                             `json:"expires_after_ms"`
	Items       []queueNativeItem               `json:"items"`
	Metadata    map[string]queueDisplayMetadata `json:"metadata,omitempty"`
	Truncated   bool                            `json:"truncated"`
	Writer      queueWriterProof                `json:"writer_proof"`
	Physical    bool                            `json:"physical_result_verified"`
	Autoplay    *json.RawMessage                `json:"autoplay,omitempty"`
	// The playing row, and the rows before it that can still be chosen, nearest first.
	Playing string   `json:"playing,omitempty"`
	Passed  []string `json:"passed,omitempty"`
	// What was heard before it, oldest first.
	Played []queuePlayedItem `json:"played,omitempty"`
}

type queueAutoplayDisplay struct {
	Kind       string            `json:"kind"`
	DisplayIDs map[string]string `json:"display_ids,omitempty"`
	// tail maps each appended autoplay row to its exact native preview
	// selection. It never leaves the manager.
	tail map[string]queueSelection
}

// queueAutoplayTailBelow mirrors the native rule: only a complete context rest
// shorter than this is followed by Spotify's autoplay rows.
const queueAutoplayTailBelow = 10

type nativeQueueAutoplayPreview struct {
	Kind        string                          `json:"kind"`
	DisplayIDs  map[string]string               `json:"display_ids"`
	Observation string                          `json:"observation_id"`
	Revision    uint64                          `json:"queue_revision"`
	Expires     int                             `json:"expires_after_ms"`
	Items       []queueNativeItem               `json:"items"`
	Truncated   bool                            `json:"truncated"`
	Metadata    map[string]queueDisplayMetadata `json:"metadata,omitempty"`
}

type nativeQueueAutoplayPromotion struct {
	Kind       string                          `json:"kind"`
	DisplayIDs map[string]string               `json:"display_ids"`
	Metadata   map[string]queueDisplayMetadata `json:"metadata,omitempty"`
}
type outputRoomQueueState struct {
	Schema   string                  `json:"schema"`
	OK       bool                    `json:"ok"`
	Purpose  string                  `json:"purpose"`
	Identity outputTransportIdentity `json:"identity"`
	Busy     bool                    `json:"busy"`
	Actions  []string                `json:"actions"`
	Owner    roomTransportIdentity   `json:"native_owner"`
	Writer   queueWriterProof        `json:"writer_proof"`
	Physical bool                    `json:"physical_result_verified"`
}
type nativeRoomQueuePrepare struct {
	Schema    string                `json:"schema"`
	Purpose   string                `json:"purpose"`
	PrepareID string                `json:"prepare_id"`
	Owner     roomTransportIdentity `json:"native_owner"`
	Revision  string                `json:"native_revision"`
	Action    string                `json:"action"`
	Percent   int                   `json:"volume_percent"`
	Digest    string                `json:"args_digest"`
	Expires   int                   `json:"expires_after_ms"`
	Queue     queueSelection        `json:"queue"`
	Writer    queueWriterProof      `json:"writer_proof"`
}
type outputRoomQueuePrepare struct {
	Schema    string                  `json:"schema"`
	OK        bool                    `json:"ok"`
	Purpose   string                  `json:"purpose"`
	Token     string                  `json:"token"`
	Identity  outputTransportIdentity `json:"identity"`
	Owner     roomTransportIdentity   `json:"native_owner"`
	Revision  string                  `json:"native_revision"`
	PrepareID string                  `json:"native_prepare_id"`
	Digest    string                  `json:"args_digest"`
	Queue     queueSelection          `json:"queue"`
	Writer    queueWriterProof        `json:"writer_proof"`
	Expires   int                     `json:"expires_after_ms"`
}
type roomQueueRead struct {
	Native   nativeRoomQueueState
	Route    outputTransportIdentity
	Claim    startClaim
	Expires  time.Time
	Autoplay bool
	// Tail rows select through the native autoplay preview, by row.
	Tail        map[string]queueSelection
	AllowAppend bool
	Plain       string // the engine's own observation, which a passed row is chosen on
}
type roomQueuePrepareRequest struct {
	Scope  roomTransportScope      `json:"scope"`
	Native roomTransportIdentity   `json:"native"`
	Route  outputTransportIdentity `json:"route"`
	Queue  queueSelection          `json:"queue"`
}
type roomQueuePrepared struct {
	// The room's command order when the row was chosen (roomControlOrder).
	Order   uint64
	Sent    uint64
	Resumes uint64
	Append  bool
	Read    roomQueueRead
	Native  nativeRoomQueuePrepare
	Output  outputRoomQueuePrepare
	Expires time.Time
}

var roomQueueStore struct {
	sync.Mutex
	Read     *roomQueueRead   // the latest read
	Earlier  []*roomQueueRead // other screens' reads: a choice made on one of them still counts
	Prepared *roomQueuePrepared
	Replaced string // the press a newer one last put aside
	// The place the last queue press took in roomControlOrder, and the one before it.
	Place, Before uint64
}

const roomQueueEarlierReads = 4

// keepRoomQueueRead makes read the latest one. An autoplay preview is not kept: the engine knows only its newest.
func keepRoomQueueRead(read *roomQueueRead) {
	roomQueueStore.Lock()
	defer roomQueueStore.Unlock()
	earlier := roomQueueStore.Earlier
	if last := roomQueueStore.Read; last != nil {
		earlier = append(earlier, last)
	}
	roomQueueStore.Earlier = nil
	for _, r := range earlier {
		if !r.Autoplay && r.Native.Observation != read.Native.Observation && time.Now().Before(r.Expires) {
			roomQueueStore.Earlier = append(roomQueueStore.Earlier, r)
		}
	}
	if n := len(roomQueueStore.Earlier) - roomQueueEarlierReads; n > 0 {
		roomQueueStore.Earlier = roomQueueStore.Earlier[n:]
	}
	roomQueueStore.Read = read
}

func dropRoomQueueReads() {
	roomQueueStore.Lock()
	roomQueueStore.Read, roomQueueStore.Earlier = nil, nil
	roomQueueStore.Unlock()
}

// roomQueueReadFor finds the read a selection was made on (its store is locked): the latest when none matches.
func roomQueueReadFor(observation string) *roomQueueRead {
	for _, read := range roomQueueStore.Earlier {
		if read.Native.Observation == observation {
			return read
		}
	}
	return roomQueueStore.Read
}

// useRoomQueueRead: a read is one choice only (its store is locked).
func useRoomQueueRead(read *roomQueueRead) {
	if roomQueueStore.Read == read {
		roomQueueStore.Read = nil
	}
	roomQueueStore.Earlier = slices.DeleteFunc(slices.Clone(roomQueueStore.Earlier), func(r *roomQueueRead) bool { return r == read })
}

// putAsideRoomQueuePrepared drops an unused preparation for a newer one (its store is locked). A song that is only
// added to the queue is no newer wish for what plays, and none to one: the press it pushed out may be made again.
func putAsideRoomQueuePrepared(reason string, forAppend bool) {
	old := roomQueueStore.Prepared
	roomQueueStore.Prepared = nil
	if old == nil || !time.Now().Before(old.Expires) {
		return
	}
	if !old.Append && !forAppend {
		roomQueueStore.Replaced = old.Native.PrepareID
	}
	log.Printf("room_queue_prepare event=superseded reason=%s", reason)
}

var roomQueueClaim = currentStartClaim
var roomQueueRPC = doRoomQueueRPC

func queueClosedJSON(raw []byte, out any) error {
	if len(raw) == 0 || len(raw) > 32768 || queueDuplicateJSON(raw) != nil {
		return fmt.Errorf("queue JSON invalid")
	}
	return decodeQueueManagerJSON(raw, out)
}

// encoding/json accepts duplicate nested members; this walk closes that gap
// before the existing required-field and unknown-field decoder runs.
func queueDuplicateJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	var walk func() error
	walk = func() error {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				name, ok := key.(string)
				if err != nil || !ok || seen[name] {
					return fmt.Errorf("duplicate member")
				}
				seen[name] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err := d.Token()
			return err
		case json.Delim('['):
			for d.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err := d.Token()
			return err
		default:
			return nil
		}
	}
	if err := walk(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("trailing queue JSON")
	}
	return nil
}

func queuePositiveDecimal(value string) bool {
	if !transportDecimal.MatchString(value) {
		return false
	}
	n, err := strconv.ParseUint(value, 10, 64)
	return err == nil && n > 0
}
func queueUnsignedDecimal(value string) bool {
	if !transportDecimal.MatchString(value) {
		return false
	}
	_, err := strconv.ParseUint(value, 10, 64)
	return err == nil
}
func queueRouteValid(route outputTransportIdentity, homepod string) bool {
	return validOutputTransportIdentity(route, homepod) && queuePositiveDecimal(route.Device) && queuePositiveDecimal(route.Incarnation) && queuePositiveDecimal(route.Session) && queueUnsignedDecimal(route.Route) && queueUnsignedDecimal(route.Selection) && queuePositiveDecimal(route.Input) && queuePositiveDecimal(route.Item)
}
func queueOwnerText(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e || value[i] == '"' || value[i] == '\\' {
			return false
		}
	}
	return true
}
func queueOwnerSafe(owner roomTransportIdentity) bool {
	if !queueOwnerText(owner.Account, 160) {
		return false
	}
	for _, value := range []string{owner.Target, owner.Room, owner.Connection, owner.Session} {
		if !queueOwnerText(value, 255) {
			return false
		}
	}
	return queuePositiveDecimal(owner.Homepod) && queueObservationPattern.MatchString(owner.Incarnation)
}
func validQueueWriter(w queueWriterProof, claim startClaim) bool {
	if !transportUUID.MatchString(w.Process.BootID) || !queuePositiveDecimal(w.Process.PID) || !queuePositiveDecimal(w.Process.Start) || !queueUnsignedDecimal(w.FD) || !queuePositiveDecimal(w.Pipe.Device) || !queuePositiveDecimal(w.Pipe.Inode) || w.Pipe.Type != "fifo" || !queueUnsignedDecimal(w.Epoch) || !queuePositiveDecimal(w.OpenGeneration) || !transportDigest.MatchString(w.InputDigest) || w.InputDigest != configuredTransportInput(claim) {
		return false
	}
	pid, _ := strconv.ParseUint(w.Process.PID, 10, 32)
	fd, _ := strconv.ParseUint(w.FD, 10, 32)
	return pid > 0 && pid <= 1<<31-1 && fd <= 1<<31-1
}
func validQueueItems(items []queueNativeItem) bool {
	if items == nil || len(items) > 20 {
		return false
	}
	seen := map[string]bool{}
	for i, item := range items {
		if !queueOptionPattern.MatchString(item.ID) || seen[item.ID] || item.Position != i || !queueTrackURI.MatchString(item.URI) {
			return false
		}
		seen[item.ID] = true
	}
	return true
}
func validQueueSelection(s queueSelection, state nativeRoomQueueState) bool {
	if !queueObservationPattern.MatchString(s.Observation) || !queueOptionPattern.MatchString(s.Occurrence) || s.Observation != state.Observation || s.Session != state.Owner.Session || s.Revision != state.Revision {
		return false
	}
	for _, item := range state.Items {
		if item.ID == s.Occurrence {
			return true
		}
	}
	return slices.Contains(state.Passed, s.Occurrence) || state.heard(s.Occurrence)
}

func (n nativeRoomQueueState) heard(id string) bool {
	return slices.ContainsFunc(n.Played, func(song queuePlayedItem) bool { return song.ID == id })
}

func validQueuePassed(n nativeRoomQueueState) bool {
	rows := map[string]bool{"": true}
	for _, item := range n.Items {
		rows[item.ID] = true
	}
	for _, id := range append(slices.Clone(n.Passed), n.Playing) {
		if id != "" && (rows[id] || !queueOptionPattern.MatchString(id)) {
			return false
		}
		rows[id] = true
	}
	for _, song := range n.Played {
		if rows[song.ID] || !queueOptionPattern.MatchString(song.ID) || !queueTrackURI.MatchString(song.URI) {
			return false
		}
		rows[song.ID] = true
	}
	return len(n.Passed) <= 20 && !slices.Contains(n.Passed, "") && len(n.Played) <= 20
}
func validQueueState(n nativeRoomQueueState, claim startClaim, scope roomTransportScope) bool {
	return n.Schema == "podconnect.native_room_queue_state.v1" && n.Ready && n.Purpose == roomQueuePurpose && !n.Physical && validTransportIdentity(n.Owner, scope) && queueOwnerSafe(n.Owner) && n.Owner.Incarnation == claim.Proof.AliasBinding.Incarnation && n.Owner.Registry == claim.Proof.AliasBinding.Registry && queueObservationPattern.MatchString(n.Observation) && n.Revision < 1<<53 && n.Expires > 0 && n.Expires <= 10000 && validQueueItems(n.Items) && validQueuePassed(n) && validQueueWriter(n.Writer, claim)
}

// projectQueueAutoplay changes queue authority only for a fully bound preview.
func projectQueueAutoplay(n *nativeRoomQueueState, opted bool) (queueAutoplayDisplay, bool) {
	if n.Autoplay == nil {
		return queueAutoplayDisplay{}, true
	}
	var discriminator struct {
		Kind string `json:"kind"`
	}
	if !opted || json.Unmarshal(*n.Autoplay, &discriminator) != nil {
		return queueAutoplayDisplay{}, false
	}
	var ids map[string]string
	var metadata map[string]queueDisplayMetadata
	switch discriminator.Kind {
	case "pending":
		if queueClosedJSON(*n.Autoplay, &discriminator) != nil || len(n.Items) != 0 || n.Truncated {
			return queueAutoplayDisplay{}, false
		}
		n.Autoplay = nil
		return queueAutoplayDisplay{Kind: "pending"}, true
	case "preview":
		var preview nativeQueueAutoplayPreview
		if queueClosedJSON(*n.Autoplay, &preview) != nil || len(n.Items) != 0 || n.Truncated ||
			!queueObservationPattern.MatchString(preview.Observation) || preview.Observation == n.Observation ||
			preview.Revision != n.Revision || preview.Expires < 1 || preview.Expires > 10000 ||
			len(preview.Items) == 0 || !validQueueItems(preview.Items) || len(preview.DisplayIDs) != len(preview.Items) {
			return queueAutoplayDisplay{}, false
		}
		for _, item := range preview.Items {
			if item.Queued {
				return queueAutoplayDisplay{}, false
			}
		}
		n.Observation, n.Expires, n.Items, n.Truncated = preview.Observation, min(n.Expires, preview.Expires), preview.Items, preview.Truncated
		ids, metadata = preview.DisplayIDs, preview.Metadata
	case "tail":
		// A short complete context rest followed by the exact autoplay preview
		// rows, up to the queue's 20. Context rows keep their own authority.
		var tail nativeQueueAutoplayPreview
		if queueClosedJSON(*n.Autoplay, &tail) != nil || len(n.Items) == 0 || len(n.Items) >= queueAutoplayTailBelow || n.Truncated ||
			!queueObservationPattern.MatchString(tail.Observation) || tail.Observation == n.Observation ||
			tail.Revision != n.Revision || tail.Expires < 1 || tail.Expires > 10000 ||
			len(tail.Items) == 0 || !validQueueItems(tail.Items) || len(tail.DisplayIDs) != len(tail.Items) {
			return queueAutoplayDisplay{}, false
		}
		keep := tail.Items[:min(len(tail.Items), 20-len(n.Items))]
		ids = make(map[string]string, len(keep))
		routes := make(map[string]queueSelection, len(keep))
		items := append(make([]queueNativeItem, 0, len(n.Items)+len(keep)), n.Items...)
		kept := make(map[string]bool, len(keep))
		for _, item := range keep {
			display, ok := tail.DisplayIDs[item.ID]
			if !ok || item.Queued {
				return queueAutoplayDisplay{}, false
			}
			ids[item.ID], kept[item.URI] = display, true
			routes[item.ID] = queueSelection{tail.Observation, n.Owner.Session, tail.Revision, item.ID}
			item.Position = len(items)
			items = append(items, item)
		}
		if !validQueueItems(items) {
			return queueAutoplayDisplay{}, false
		}
		labels := make(map[string]queueDisplayMetadata, len(tail.Metadata))
		for uri, label := range tail.Metadata {
			if kept[uri] {
				labels[uri] = label
			}
		}
		n.Items, n.Truncated, n.Expires = items, tail.Truncated || len(keep) < len(tail.Items), min(n.Expires, tail.Expires)
		metadata = labels
		display, valid := queueAutoplayDisplayRows(n, ids, metadata)
		if !valid {
			return queueAutoplayDisplay{}, false
		}
		// Control knows two display shapes: all rows (preview) or some rows
		// (promotion). Appended autoplay rows are some rows.
		display.Kind, display.tail = "promotion", routes
		return display, true
	case "promotion":
		var promotion nativeQueueAutoplayPromotion
		if queueClosedJSON(*n.Autoplay, &promotion) != nil {
			return queueAutoplayDisplay{}, false
		}
		ids, metadata = promotion.DisplayIDs, promotion.Metadata
	default:
		return queueAutoplayDisplay{}, false
	}
	return queueAutoplayDisplayRows(n, ids, metadata)
}

func queueAutoplayDisplayRows(n *nativeRoomQueueState, ids map[string]string, metadata map[string]queueDisplayMetadata) (queueAutoplayDisplay, bool) {
	var discriminator struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(*n.Autoplay, &discriminator) != nil {
		return queueAutoplayDisplay{}, false
	}
	if len(ids) == 0 || len(ids) > len(n.Items) {
		return queueAutoplayDisplay{}, false
	}
	seen := make(map[string]bool, len(ids))
	uris := make(map[string]bool, len(ids))
	for _, item := range n.Items {
		if display, ok := ids[item.ID]; ok {
			suffix, ok := strings.CutPrefix(display, "display-")
			if !ok || !queueOptionPattern.MatchString(suffix) || seen[display] || item.Queued {
				return queueAutoplayDisplay{}, false
			}
			seen[display], uris[item.URI] = true, true
		}
	}
	if len(seen) != len(ids) {
		return queueAutoplayDisplay{}, false
	}
	for uri, label := range metadata {
		if !uris[uri] {
			return queueAutoplayDisplay{}, false
		}
		if n.Metadata == nil {
			n.Metadata = make(map[string]queueDisplayMetadata)
		}
		n.Metadata[uri] = label
	}
	n.Autoplay = nil
	return queueAutoplayDisplay{Kind: discriminator.Kind, DisplayIDs: ids}, true
}

func validQueueOutputState(o outputRoomQueueState, n nativeRoomQueueState, claim startClaim, scope roomTransportScope) bool {
	return o.Schema == "podconnect.output_queue_state.v1" && o.OK && o.Purpose == roomQueuePurpose && !o.Physical && !o.Busy && len(o.Actions) == 1 && o.Actions[0] == "queue" && o.Owner == n.Owner && o.Writer == n.Writer && queueRouteValid(o.Identity, scope.Homepod) && o.Identity.InputDigest == configuredTransportInput(claim)
}
func roomQueueCurrent(read roomQueueRead, scope roomTransportScope) bool {
	return roomQueueClaimCurrent(read.Claim, scope) && time.Now().Before(read.Expires)
}
func roomQueueClaimCurrent(claim startClaim, scope roomTransportScope) bool {
	next, ok := roomQueueClaim(scope.Room, scope.Target)
	return ok && transportClaimMatches(next, scope) && next.RT == claim.RT && next.Intent == claim.Intent && claim.RT.live.startIntentCurrent(claim.Intent) && sameAliasBinding(next.Proof.AliasBinding, claim.Proof.AliasBinding)
}
func roomQueueScopeQuery(q url.Values) (roomTransportScope, bool) {
	s := roomTransportScope{q.Get("target_id"), q.Get("room_id"), q.Get("homepod_id"), q.Get("account_user_id")}
	if len(q) != 4 || !validTransportScope(s) || !queuePositiveDecimal(s.Homepod) {
		return s, false
	}
	for _, values := range q {
		if len(values) != 1 {
			return s, false
		}
	}
	return s, true
}
func roomQueueStateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		roomReject(w, "room_queue_state", "method", "method", 405)
		return
	}
	scope, ok := roomQueueScopeQuery(r.URL.Query())
	if !ok {
		roomReject(w, "room_queue_state", "arguments", "arguments", 400)
		return
	}
	if !acquireRoomQueueRead(r.Context()) {
		roomReject(w, "room_queue_state", "busy", "busy", 409)
		return
	}
	defer releaseRoomQueue()
	offered := false
	defer func() {
		if !offered { // No row to press now: an earlier read is out of date too.
			dropRoomQueueReads()
		}
	}()
	claim, ok := roomQueueClaim(scope.Room, scope.Target)
	if !ok || !transportClaimMatches(claim, scope) {
		roomReject(w, "room_queue_state", "route", "route", 409)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	started := time.Now()
	q := url.Values{"account_user_id": {scope.Account}, "target_id": {scope.Target}, "room_id": {scope.Room}, "homepod_id": {scope.Homepod}}
	values := r.Header.Values(roomQueueAutoplayHeader)
	opted := len(values) == 1 && values[0] == "1"
	raw, err := roomQueueRPC(ctx, claim.RT.room.Librespot, http.MethodGet, "/player/room_transport/bound-queue?"+q.Encode(), nil, opted)
	var n nativeRoomQueueState
	if err != nil || queueClosedJSON(raw, &n) != nil || !validQueueState(n, claim, scope) || !roomQueueClaimCurrent(claim, scope) {
		roomReject(w, "room_queue_state", "native_room_queue_unavailable", "native room queue unavailable", 409)
		return
	}
	plain := n.Observation
	display, valid := projectQueueAutoplay(&n, opted)
	if !valid {
		roomReject(w, "room_queue_state", "native_room_queue_unavailable", "native room queue unavailable", 409)
		return
	}
	remaining := n.Expires - int(time.Since(started).Milliseconds())
	if remaining <= 0 {
		roomReject(w, "room_queue_state", "expired", "expired", 409)
		return
	}
	stateBody, _ := json.Marshal(map[string]any{"native_owner": n.Owner, "writer_proof": n.Writer})
	quiet := pausedEngine(claim.RT)
	if !quiet {
		raw, err = roomQueueRPC(ctx, claim.RT.room.OwnTone, http.MethodPost, "/api/outputs/"+url.PathEscape(scope.Homepod)+"/transport/bound-state", stateBody, false)
	}
	var o outputRoomQueueState
	// The queue is the engine's own (its Connect state: what plays and what comes next). OwnTone's output only
	// gates a jump: while it has no session (paused = OwnTone stopped, a resume still healing) the queue is
	// shown read-only, without a route and without the jump action (Green 30 Nov: »Køen kunne ikke hentes«
	// for the whole pause).
	routed := !quiet && err == nil && queueClosedJSON(raw, &o) == nil && validQueueOutputState(o, n, claim, scope)
	if !roomQueueClaimCurrent(claim, scope) {
		roomReject(w, "room_queue_state", "route", "route", 409)
		return
	}
	if !routed && !quiet {
		log.Printf("room_queue_state event=read_only stage=output_room_queue_unavailable")
	}
	remaining = n.Expires - int(time.Since(started).Milliseconds())
	if remaining <= 0 {
		roomReject(w, "room_queue_state", "expired", "expired", 409)
		return
	}
	passed, played := askedFor(r, roomQueuePassedHeader) && len(n.Passed) > 0, askedFor(r, roomQueuePlayedHeader) && n.Played != nil
	actions := []string{}
	if routed && display.Kind != "pending" {
		edit := r.Header.Values("X-PodConnect-Queue-Edit")
		// The new occurrence must fit in the bounded native observation.
		allowAppend := len(edit) == 1 && edit[0] == "1" && len(values) == 0 && n.Revision < (1<<53)-1 && (len(n.Items) < 20 || !n.Items[19].Queued)
		read := roomQueueRead{n, o.Identity, claim, started.Add(time.Duration(n.Expires) * time.Millisecond), display.Kind == "preview", display.tail, allowAppend, plain}
		keepRoomQueueRead(&read)
		offered = true
		if !allowAppend || len(n.Items) > 0 || passed || played && len(n.Played) > 0 {
			actions = append(actions, "play_queue_occurrence")
		}
		if allowAppend {
			actions = append(actions, "enqueue_track")
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	queue := map[string]any{"observation_id": n.Observation, "queue_revision": n.Revision, "expires_after_ms": remaining, "items": n.Items, "truncated": n.Truncated}
	if values := r.Header.Values("X-Podconnect-Queue-Metadata"); len(values) == 1 && values[0] == "1" && len(n.Metadata) > 0 {
		queue["metadata"] = n.Metadata
	}
	if passed {
		queue["passed"] = n.Passed
	}
	if played {
		queue["played"] = n.Played
	}
	if askedFor(r, roomQueuePassedHeader) && n.Playing != "" {
		queue["playing"] = n.Playing
	}
	var route any // null: read-only, no output route to jump on
	if routed {
		route = o.Identity
	}
	response := map[string]any{"schema": "podconnect.room_queue_state.v1", "ok": true, "purpose": roomQueuePurpose,
		"native": n.Owner, "route": route, "queue": queue, "actions": actions, "physical_result_verified": false}
	if display.Kind != "" {
		response["autoplay"] = display
	}
	writeJSON(w, response)
}

func decodeRoomQueueBody(r *http.Request, out any) error {
	if r.URL.RawQuery != "" {
		return fmt.Errorf("query rejected")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8193))
	defer r.Body.Close()
	if err != nil || len(raw) > 8192 {
		return fmt.Errorf("body rejected")
	}
	return queueClosedJSON(raw, out)
}

// roomQueueReadWait bounds how long a queue read waits for another read or a
// command on the same manager to finish. Screens poll the queue; a second
// screen must not fail just because the first one is reading.
const roomQueueReadWait = 2 * time.Second

func acquireRoomQueue() bool {
	// The existing bound transport admission serializes queue preparation and
	// commit with ordinary transport commands on the same manager process.
	return acquireRoomTransport()
}

// acquireRoomQueueRead waits, bounded by roomQueueReadWait, for the shared
// admission.
func acquireRoomQueueRead(ctx context.Context) bool {
	return waitRoomQueue(ctx, time.Now().Add(roomQueueReadWait), acquireRoomQueue)
}

func waitRoomQueue(ctx context.Context, deadline time.Time, try func() bool) bool {
	for !try() {
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(25 * time.Millisecond):
		}
	}
	return true
}
func releaseRoomQueue() {
	releaseRoomTransport()
}
func roomQueuePrepareHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		roomReject(w, "room_queue_prepare", "method", "method", 405)
		return
	}
	var request roomQueuePrepareRequest
	trackURI, err := decodeQueuePrepare(r, &request)
	if err != nil || !validTransportScope(request.Scope) || !queuePositiveDecimal(request.Scope.Homepod) || !validTransportIdentity(request.Native, request.Scope) || !queueOwnerSafe(request.Native) || !queueRouteValid(request.Route, request.Scope.Homepod) {
		roomReject(w, "room_queue_prepare", "arguments", "arguments", 400)
		return
	}
	// A tap on a queue row waits briefly for a concurrent read or command
	// instead of failing as busy (Green 2026-11-27: an immediate busy 409 sent
	// the tap down a fallback start path).
	if !acquireRoomQueueRead(r.Context()) {
		roomReject(w, "room_queue_prepare", "busy", "busy", 409)
		return
	}
	defer releaseRoomQueue()
	order, sent, resumes := roomControlOrder.gen.Load(), roomControlOrder.sent.Load(), roomControlOrder.resumes.Load()
	roomQueueStore.Lock()
	read := roomQueueReadFor(request.Queue.Observation)
	stale := ""
	switch {
	case read == nil:
		stale = "no_current_read"
	case read.Native.Owner != request.Native:
		stale = "native_owner_changed"
	case read.Route != request.Route:
		stale = "route_changed"
	case trackURI != "" && !read.permitsAppend(request.Queue):
		stale = "append_not_in_read"
	case trackURI == "" && !validQueueSelection(request.Queue, read.Native):
		stale = "selection_not_in_read"
	default:
		useRoomQueueRead(read) // Selected observation is one-use before staging.
	}
	if stale != "" {
		read = nil
	}
	roomQueueStore.Unlock()
	if stale == "" && !roomQueueCurrent(*read, request.Scope) {
		stale = "claim_not_current"
	}
	if stale != "" {
		roomReject(w, "room_queue_prepare", stale, "stale room queue", 409)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), read.Expires)
	defer cancel()
	// An appended autoplay row selects its exact native preview occurrence,
	// exactly as a row of an all-autoplay read does.
	selection, autoplay := request.Queue, read.Autoplay
	if routed, ok := read.Tail[request.Queue.Occurrence]; ok {
		selection, autoplay = routed, true
	} else if slices.Contains(read.Native.Passed, request.Queue.Occurrence) || read.Native.heard(request.Queue.Occurrence) {
		selection.Observation, autoplay = read.Plain, false
	}
	nativeBody := map[string]any{"account_user_id": request.Scope.Account, "target_id": request.Scope.Target, "room_id": request.Scope.Room, "homepod_id": request.Scope.Homepod, "action": "queue", "volume_percent": 0, "queue": selection}
	var echoed any = request.Queue
	if trackURI != "" {
		nativeBody["track_uri"] = trackURI
		echoed = queueAppendSelection{selection.Observation, selection.Session, selection.Revision, trackURI}
	}
	requestBody, _ := json.Marshal(nativeBody)
	started := time.Now()
	raw, err := roomQueueRPC(ctx, read.Claim.RT.room.Librespot, http.MethodPost, "/player/room_transport/bound-prepare", requestBody, autoplay)
	var n nativeRoomQueuePrepare
	if err != nil {
		roomReject(w, "room_queue_prepare", "native_rpc_failed", "native queue preparation unavailable", 409)
		return
	}
	// The engine holds one preparation: the newest press replaces an unused older one.
	roomQueueStore.Lock()
	putAsideRoomQueuePrepared("newer_choice", trackURI != "")
	roomQueueStore.Unlock()
	if queueClosedJSON(raw, &n) != nil || n.Schema != "podconnect.native_room_queue_prepare.v1" || n.Purpose != roomQueuePurpose || !queueObservationPattern.MatchString(n.PrepareID) || n.Owner != read.Native.Owner || !validBoundNativeRevision(n.Revision) || n.Action != "queue" || n.Percent != 0 || !transportDigest.MatchString(n.Digest) || n.Expires < 1 || n.Expires > 5000 || n.Queue != selection || n.Writer != read.Native.Writer || !roomQueueCurrent(*read, request.Scope) {
		roomReject(w, "room_queue_prepare", "native_queue_preparation_unavailable", "native queue preparation unavailable", 409)
		return
	}
	// The native deadline is fixed before the C calls and never refreshed.
	nativeDeadline := started.Add(time.Duration(n.Expires) * time.Millisecond)
	if nativeDeadline.After(read.Expires) {
		nativeDeadline = read.Expires
	}
	if !time.Now().Before(nativeDeadline) {
		roomReject(w, "room_queue_prepare", "expired", "expired", 409)
		return
	}
	stateBody, _ := json.Marshal(map[string]any{"native_owner": n.Owner, "writer_proof": n.Writer})
	raw, err = roomQueueRPC(ctx, read.Claim.RT.room.OwnTone, http.MethodPost, "/api/outputs/"+url.PathEscape(request.Scope.Homepod)+"/transport/bound-state", stateBody, false)
	var state outputRoomQueueState
	if err != nil || queueClosedJSON(raw, &state) != nil || !validQueueOutputState(state, read.Native, read.Claim, request.Scope) || state.Identity != request.Route || !roomQueueCurrent(*read, request.Scope) || !time.Now().Before(nativeDeadline) {
		roomReject(w, "room_queue_prepare", "output_queue_state_unavailable", "output queue state unavailable", 409)
		return
	}
	outputBody, _ := json.Marshal(map[string]any{"native_prepare_id": n.PrepareID, "args_digest": n.Digest, "action": "queue", "native_owner": n.Owner, "native_revision": n.Revision, "queue": n.Queue, "writer_proof": n.Writer})
	cStarted := time.Now()
	raw, err = roomQueueRPC(ctx, read.Claim.RT.room.OwnTone, http.MethodPost, "/api/outputs/"+url.PathEscape(request.Scope.Homepod)+"/transport/bound-prepare", outputBody, false)
	var o outputRoomQueuePrepare
	if err != nil || queueClosedJSON(raw, &o) != nil || o.Schema != "podconnect.output_queue_prepare.v1" || !o.OK || o.Purpose != roomQueuePurpose || !queueObservationPattern.MatchString(o.Token) || o.Identity != request.Route || o.Owner != n.Owner || o.Revision != n.Revision || o.PrepareID != n.PrepareID || o.Digest != n.Digest || o.Queue != n.Queue || o.Writer != n.Writer || o.Expires < 1 || o.Expires > 10000 || !roomQueueCurrent(*read, request.Scope) || !time.Now().Before(nativeDeadline) {
		roomReject(w, "room_queue_prepare", "output_queue_preparation_unavailable", "output queue preparation unavailable", 409)
		return
	}
	cDeadline := cStarted.Add(time.Duration(o.Expires) * time.Millisecond)
	if cDeadline.Before(nativeDeadline) {
		nativeDeadline = cDeadline
	}
	remaining := int(time.Until(nativeDeadline).Milliseconds())
	if remaining <= 0 {
		roomReject(w, "room_queue_prepare", "expired", "expired", 409)
		return
	}
	prepared := roomQueuePrepared{order, sent, resumes, trackURI != "", *read, n, o, nativeDeadline}
	roomQueueStore.Lock()
	if order == roomQueueStore.Before {
		prepared.Order = roomQueueStore.Place // Only an older queue press came in between: this one is newer.
	}
	roomQueueStore.Prepared = &prepared
	roomQueueStore.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"schema": "podconnect.room_queue_prepare.v1", "ok": true, "purpose": roomQueuePurpose, "prepare_id": n.PrepareID, "native": n.Owner, "route": o.Identity, "queue": echoed, "writer_proof": n.Writer, "expires_after_ms": remaining, "physical_result_verified": false})
}

// supersedeRoomQueue drops any unconsumed queue read and preparation: the
// user's latest start wins over an older queue tap, which can then never
// block or replay over the new start.
func supersedeRoomQueue() {
	roomQueueStore.Lock()
	roomQueueStore.Read, roomQueueStore.Earlier = nil, nil
	putAsideRoomQueuePrepared("newer_start", false)
	roomQueueStore.Unlock()
}

// newStart: a chosen song is on its way to the engine. It is newer than any queue press or resume still at work.
func newStart() {
	supersedeRoomQueue()
	roomControlOrder.gen.Add(1)
}

// currentRoomQueuePrepared: the unused preparation with this id, or why it cannot be sent any more. use consumes it.
func currentRoomQueuePrepared(id string, use bool) (*roomQueuePrepared, string) {
	roomQueueStore.Lock()
	defer roomQueueStore.Unlock()
	switch prepared := roomQueueStore.Prepared; {
	case prepared != nil && prepared.Native.PrepareID == id:
		if use {
			roomQueueStore.Prepared = nil
		}
		return prepared, ""
	case roomQueueStore.Replaced == id:
		return nil, "superseded"
	}
	return nil, "stale_room_queue"
}

// overtaken: why a press at this place in the order is not sent now that others came after it.
func (p *roomQueuePrepared) overtaken(place uint64) string {
	if roomControlOrder.gen.Load()-place <= roomControlOrder.resumes.Load()-p.Resumes {
		return "engine_moved" // Only resumes: the press may be made again.
	}
	return "superseded"
}

// takePlace puts the press in the room's order of commands, unless a newer command came after the row was chosen.
func (p *roomQueuePrepared) takePlace() (healTicket, bool) {
	roomQueueStore.Lock()
	defer roomQueueStore.Unlock()
	if !roomControlOrder.gen.CompareAndSwap(p.Order, p.Order+1) {
		return 0, false
	}
	roomQueueStore.Before, roomQueueStore.Place = p.Order, p.Order+1
	return healTicket(p.Order + 1), true
}

// roomQueueCommitHandler sends the prepared choice. Every refusal (409) comes before the engine is asked, so the
// caller knows that nothing was sent; every answer after it is accepted or unknown.
func roomQueueCommitHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		roomReject(w, "room_queue_commit", "method", "method", 405)
		return
	}
	var body struct {
		PrepareID string `json:"prepare_id"`
	}
	if decodeRoomQueueBody(r, &body) != nil || !queueObservationPattern.MatchString(body.PrepareID) {
		roomReject(w, "room_queue_commit", "arguments", "arguments", 400)
		return
	}
	refuse := func(stage string) {
		message := strings.ReplaceAll(stage, "_", " ")
		roomReject(w, "room_queue_commit", stage, message, 409)
	}
	prepared, stale := currentRoomQueuePrepared(body.PrepareID, false)
	if stale != "" {
		refuse(stale)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), prepared.Expires)
	defer cancel()
	var place healTicket
	if !prepared.Append { // Adding to the queue changes nothing that plays: it takes no place, only its turn.
		mine, ok := prepared.takePlace()
		if !ok {
			refuse(prepared.overtaken(prepared.Order))
			return
		}
		place = mine
	}
	if !waitRoomQueue(ctx, prepared.Expires, roomControlOrder.mu.TryLock) {
		refuse("busy")
		return
	}
	defer roomControlOrder.mu.Unlock()
	if !prepared.Append && place.superseded() {
		refuse(prepared.overtaken(uint64(place)))
		return
	}
	if roomControlOrder.sent.Load() != prepared.Sent {
		refuse("engine_moved")
		return
	}
	if !waitRoomQueue(ctx, prepared.Expires, acquireRoomQueue) {
		refuse("busy")
		return
	}
	defer releaseRoomQueue()
	// Consume before any awaited possible effect.
	if prepared, stale = currentRoomQueuePrepared(body.PrepareID, true); stale != "" {
		refuse(stale)
		return
	}
	scope := roomTransportScope{prepared.Read.Native.Owner.Target, prepared.Read.Native.Owner.Room, prepared.Read.Native.Owner.Homepod, prepared.Read.Native.Owner.Account}
	if !roomQueueCurrent(prepared.Read, scope) || !time.Now().Before(prepared.Expires) {
		refuse("stale_room_queue")
		return
	}
	if !prepared.Append {
		radioYieldRooms(ctx, []string{scope.Room}) // Only a press that is sent stops the radio.
		defer roomControlMoves()
	}
	encoded, _ := json.Marshal(map[string]any{"prepare_id": body.PrepareID, "own_tone_token": prepared.Output.Token})
	raw, err := roomQueueRPC(ctx, prepared.Read.Claim.RT.room.Librespot, http.MethodPost, "/player/room_transport/bound-commit", encoded, false)
	var ack struct {
		Schema      string                `json:"schema"`
		Accepted    bool                  `json:"accepted_native"`
		Purpose     string                `json:"purpose"`
		PrepareID   string                `json:"prepare_id"`
		Observation string                `json:"observation_id"`
		Occurrence  string                `json:"occurrence_id"`
		Revision    uint64                `json:"queue_revision"`
		Owner       roomTransportIdentity `json:"native_owner"`
		NativeRev   string                `json:"native_revision"`
		Digest      string                `json:"args_digest"`
		Physical    bool                  `json:"physical_result_verified"`
	}
	schema, revision := "podconnect.native_room_queue_commit.v1", prepared.Native.Queue.Revision
	if prepared.Append {
		schema = "podconnect.native_room_queue_append.v1"
		revision++
	}
	accepted := err == nil && queueClosedJSON(raw, &ack) == nil && ack.Schema == schema && ack.Accepted && ack.Purpose == roomQueuePurpose && ack.PrepareID == body.PrepareID && ack.Observation == prepared.Native.Queue.Observation && ack.Occurrence == prepared.Native.Queue.Occurrence && ack.Revision == revision && ack.Owner == prepared.Native.Owner && ack.NativeRev == prepared.Native.Revision && ack.Digest == prepared.Native.Digest && !ack.Physical
	outcome := "unknown"
	if accepted {
		outcome = "accepted"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"schema": "podconnect.room_queue_commit.v1", "ok": accepted, "prepare_id": body.PrepareID, "outcome": outcome, "accepted_native": accepted, "retry_allowed": false, "physical_result_verified": false})
}

// roomReject names the first failed check in one bounded line (#140): finite
// stage names only, never identifiers, URIs or payloads.
func roomReject(w http.ResponseWriter, event, stage, message string, code int) {
	log.Printf("%s event=rejected stage=%s status=%d", event, stage, code)
	http.Error(w, message, code)
}
