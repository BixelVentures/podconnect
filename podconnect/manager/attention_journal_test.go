package main

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Every conversation is written to the room's journal several times. Finished ones must not pile up in it, or each
// new conversation costs more than the last until the journal is full and the room refuses duck and music alike.
func TestFinishedConversationsLeaveTheJournal(t *testing.T) {
	setupAttentionRoom(t)
	a := attentionFor("r0")
	path := filepath.Join(dataDir, "rooms", "r0", "attention-custody.json")
	a.loadCustody(path, "r0")
	add := func(retired bool) string {
		nonce, request := attentionUUID(), attentionUUID()
		original := nativeAttentionIdentity{testNativeProcess, "1", "1", "0", "1", "0", "1", "0", 65, 65, false}
		a.custody.Sessions = append(a.custody.Sessions, &custodySession{
			Process: attentionManagerProcess(), Revision: strconv.Itoa(len(a.custody.Sessions) + 1), Nonce: nonce,
			Retired: retired, Outputs: map[string]*custodyOutput{request: {Base: "http://127.0.0.1:3689", DeviceID: "1",
				Origin: nativeAttentionOrigin{testNativeProcess, request}, Original: original,
				Retired: retired, NoSubmission: retired}}})
		return nonce
	}
	open := add(false) // the oldest, and its volume is still owed
	for i := 0; i < 1000; i++ {
		add(true)
	}
	newest := attentionUUID()
	if !a.engageOwned(newest, a.challenge(), true, 6, "voice", defaultAttentionTTL, time.Now()) {
		t.Fatalf("the conversation was refused: %v", a.custody.fault)
	}

	// What a restart right now would find.
	restarted := &attention{}
	restarted.loadCustody(path, "r0")
	if restarted.custody.fault != nil {
		t.Fatalf("the journal cannot be read back: %v", restarted.custody.fault)
	}
	kept := map[string]bool{}
	for _, s := range restarted.custody.Sessions {
		kept[s.Nonce] = s.Retired
	}
	if len(kept) > custodyKeepFinished+2 {
		t.Fatalf("the journal still holds %d conversations", len(kept))
	}
	for name, nonce := range map[string]string{"unfinished": open, "new": newest} {
		if retired, ok := kept[nonce]; !ok || retired {
			t.Errorf("the %s conversation left the journal", name)
		}
	}
	if !restarted.custody.imported {
		t.Error("a restart no longer gives the unfinished conversations their volume back")
	}
}
