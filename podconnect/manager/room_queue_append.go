package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
)

type queueAppendSelection struct {
	Observation string `json:"observation_id"`
	Session     string `json:"session_id"`
	Revision    uint64 `json:"queue_revision"`
	TrackURI    string `json:"track_uri"`
}

// The output gate still pins an exact occurrence. Both owners derive the
// prospective occurrence from the one-use read and the single selected track.
func queueAppendID(observation, uri string) string {
	sum := sha256.Sum256([]byte("enqueue_track\x00" + observation + "\x00" + uri))
	return hex.EncodeToString(sum[:12])
}

func decodeQueuePrepare(r *http.Request, request *roomQueuePrepareRequest) (string, error) {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8193))
	if err != nil || len(raw) > 8192 || r.URL.RawQuery != "" {
		return "", fmt.Errorf("body rejected")
	}
	if queueClosedJSON(raw, request) == nil {
		return "", nil
	}
	var appendRequest struct {
		Scope  roomTransportScope      `json:"scope"`
		Native roomTransportIdentity   `json:"native"`
		Route  outputTransportIdentity `json:"route"`
		Queue  queueAppendSelection    `json:"queue"`
	}
	if queueClosedJSON(raw, &appendRequest) != nil || !queueTrackURI.MatchString(appendRequest.Queue.TrackURI) {
		return "", fmt.Errorf("invalid queue selection")
	}
	q := appendRequest.Queue
	*request = roomQueuePrepareRequest{appendRequest.Scope, appendRequest.Native, appendRequest.Route, queueSelection{q.Observation, q.Session, q.Revision, queueAppendID(q.Observation, q.TrackURI)}}
	return q.TrackURI, nil
}

func (r *roomQueueRead) permitsAppend(q queueSelection) bool {
	return r.AllowAppend && q.Session == r.Native.Owner.Session && q.Revision == r.Native.Revision && q.Observation == r.Native.Observation && !validQueueSelection(q, r.Native)
}
