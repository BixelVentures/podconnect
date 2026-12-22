package main

// The family's Spotify accounts on the one engine. Control names the accounts and asks for a change; the engine keeps
// their logins and is the only truth about who is logged in (/api/rooms, engine_account_sha256). Only hashes pass here:
// never a name, a login or either of them in the log.

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"
)

var (
	// The engine gives up a login after 15 s, so its answer is always the final one.
	accountsClient = &http.Client{Timeout: 25 * time.Second}
	// A conversation turns the music down through the current login: the change waits for it to end.
	accountsTalkWait = 10 * time.Second
	accountsTalkPoll = 250 * time.Millisecond
)

func accountsFail(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": reason})
}

func accountsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		accountsFail(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	// JSON only: a web page can't make a browser send that here without asking first.
	if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		accountsFail(w, http.StatusUnsupportedMediaType, "invalid_request")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	primary := primaryRoom()
	if err != nil {
		accountsFail(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if primary == nil {
		accountsFail(w, http.StatusServiceUnavailable, "speaker_unavailable")
		return
	}
	login := r.URL.Path == "/api/accounts/login"
	path := "/accounts"
	if login {
		path = "/accounts/login"
		if !waitForTalk(r) {
			accountsFail(w, http.StatusConflict, "talk_in_progress")
			return
		}
	}
	before := accountOf(primary)
	reply, err := accountsClient.Post(primary.Librespot+path, "application/json", bytes.NewReader(body))
	if err != nil {
		log.Printf("accounts: login=%t outcome=unknown", login) // the engine restarted or did not answer
		accountsFail(w, http.StatusBadGateway, "speaker_unavailable")
		return
	}
	defer reply.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(reply.Body, 8192))
	var now struct {
		Account string `json:"account_sha256"`
	}
	if err != nil || json.Unmarshal(raw, &now) != nil {
		accountsFail(w, http.StatusBadGateway, "speaker_unavailable")
		return
	}
	if login && reply.StatusCode == http.StatusOK && now.Account != before {
		accountChanged()
	}
	roomsChanged.signal()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.StatusCode)
	_, _ = w.Write(raw)
}

func waitForTalk(r *http.Request) bool {
	for deadline := time.Now().Add(accountsTalkWait); anyRoomDucked(time.Now()); {
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-r.Context().Done():
			return false
		case <-time.After(accountsTalkPoll):
		}
	}
	return true
}

func accountOf(primary *Room) string {
	st, _ := readEngineStatus(primary.Librespot)
	return canonicalUsernameDigest(st.Username)
}

// accountChanged: the last account's music ended by the family's own choice. No heal, continue offer or wish may start
// it again on the new one. The radio's rooms keep playing.
func accountChanged() {
	roomControlOrder.gen.Add(1) // A heal of the last account's song stops at its next step.
	for _, room := range loadRooms() {
		noteUserCommand(room.ID)
		if desiredSource(room.ID) == sourceSpotify {
			desiredCommand(room.ID, sourceSpotify, false, "account")
		}
	}
}
