package main

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// The pure core: latest wins to the HomePod, one trailing engine level, no echo.
func TestVolumeCoreLocalLatestWinsOneTrailingSpotify(t *testing.T) {
	oldTrail := volumeEngineTrail
	volumeEngineTrail = time.Second
	t.Cleanup(func() { volumeEngineTrail = oldTrail })
	at := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	c := newVolumeCore()
	var log []string
	take := func(now time.Time) {
		if hp, ok := c.takeHomePod(now); ok {
			log = append(log, fmt.Sprintf("homepod=%d", hp))
		}
		if e, ok := c.takeEngine(now); ok {
			log = append(log, fmt.Sprintf("spotify=%d", e))
		}
	}
	type event struct {
		after time.Duration
		level int
		by    string
		cmd   bool // a command (true) or an echo/no change (false)
	}
	events := []event{
		// A wall drag 20 -> 40: each step reaches the HomePod at once.
		{0, 20, volumeByCommand, true},
		{100 * time.Millisecond, 25, volumeByCommand, true},
		{150 * time.Millisecond, 30, volumeByCommand, true}, // 25 replaced before it was written
		{300 * time.Millisecond, 40, volumeByCommand, true},
		// OwnTone notifies the levels it was given: echoes, never commands.
		{400 * time.Millisecond, 30, volumeByHomePod, false},
		{450 * time.Millisecond, 41, volumeByHomePod, false},
	}
	for i, e := range events {
		now := at.Add(e.after)
		if got := c.apply(e.level, e.by, now); got != e.cmd {
			t.Fatalf("event %d (%d by %s): command=%t, want %t", i, e.level, e.by, got, e.cmd)
		}
		if i != 1 { // the writer was busy while 25 came: 30 replaced it
			take(now)
		}
	}
	take(at.Add(1200 * time.Millisecond)) // not yet 1 s after the last change
	take(at.Add(1300 * time.Millisecond)) // 1 s after 40: Spotify, once
	take(at.Add(5 * time.Second))
	want := "homepod=20 homepod=30 homepod=40 spotify=40"
	if got := strings.Join(log, " "); got != want {
		t.Fatalf("writes: %s\nwant:   %s", got, want)
	}

	// The engine reports our trailing level back: no command, nothing written.
	log = nil
	if c.apply(40, volumeBySpotify, at.Add(1400*time.Millisecond)) || c.apply(39, volumeBySpotify, at.Add(1500*time.Millisecond)) {
		t.Fatal("the engine's echo was taken as the Spotify app")
	}
	// The Spotify app: the HomePod now, nothing back to Spotify.
	if !c.apply(55, volumeBySpotify, at.Add(6*time.Second)) {
		t.Fatal("the Spotify app's level was ignored")
	}
	take(at.Add(6 * time.Second))
	take(at.Add(9 * time.Second))
	// The HomePod's own button: Spotify once, 1 s later; the HomePod is not written.
	if !c.apply(12, volumeByHomePod, at.Add(10*time.Second)) {
		t.Fatal("the HomePod button was ignored")
	}
	take(at.Add(10 * time.Second))
	take(at.Add(11 * time.Second))
	take(at.Add(12 * time.Second))
	// A command arriving while Spotify is due restarts the trail; the app cancels it.
	c.apply(14, volumeByCommand, at.Add(20*time.Second))
	take(at.Add(20 * time.Second))
	c.apply(30, volumeBySpotify, at.Add(20500*time.Millisecond))
	take(at.Add(20500 * time.Millisecond))
	take(at.Add(25 * time.Second))
	// The reconciler's repair writes the HomePod even at the same canonical level.
	if !c.apply(30, volumeByReconciler, at.Add(26*time.Second)) {
		t.Fatal("repair refused")
	}
	take(at.Add(26 * time.Second))
	take(at.Add(30 * time.Second))
	want = "homepod=55 spotify=12 homepod=14 homepod=30 homepod=30"
	if got := strings.Join(log, " "); got != want {
		t.Fatalf("writes: %s\nwant:   %s", got, want)
	}
	if c.level != 30 {
		t.Fatalf("canonical = %d", c.level)
	}
}

// The running owner: a fast drag reaches the HomePod latest-wins and Spotify
// exactly once with the final level.
func TestVolumeOwnerDragTellsSpotifyOnce(t *testing.T) {
	oldTrail := volumeEngineTrail
	volumeEngineTrail = 60 * time.Millisecond
	t.Cleanup(func() { volumeEngineTrail = oldTrail })
	var mu sync.Mutex
	var homepod, engine []int
	release := make(chan struct{})
	first := true
	v := newVolumeOwner("r0", func(level int) error {
		mu.Lock()
		homepod = append(homepod, level)
		wait := first
		first = false
		mu.Unlock()
		if wait {
			<-release // the first HomePod write is slow: the drag goes on meanwhile
		}
		return nil
	}, func(level int) {
		mu.Lock()
		engine = append(engine, level)
		mu.Unlock()
	}, time.Now, t.Logf)
	stop := make(chan struct{})
	defer close(stop)
	go v.run(stop)
	v.set(10, volumeByCommand)
	time.Sleep(10 * time.Millisecond)
	for level := 11; level <= 30; level++ {
		v.set(level, volumeByCommand)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		done := len(engine) > 0
		mu.Unlock()
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(homepod) != "[10 30]" {
		t.Fatalf("HomePod writes = %v, want [10 30] (latest wins)", homepod)
	}
	if fmt.Sprint(engine) != "[30]" {
		t.Fatalf("Spotify writes = %v, want one trailing [30]", engine)
	}
}

// In an owned room a room-control volume goes to the owner (no engine gap);
// while a duck holds the room, or without single_owner, it keeps today's path.
func TestRoomVolumeCommandOwnedRoom(t *testing.T) {
	t.Cleanup(func() { reconcileRunning.Store(nil) })
	var mu sync.Mutex
	var homepod []int
	hold := ""
	owner := newVolumeOwner("r0", func(level int) error { mu.Lock(); homepod = append(homepod, level); mu.Unlock(); return nil }, func(int) {}, time.Now, t.Logf)
	rc := newReconciler(reconcileModeShadow, newDesiredStore("", time.Now, t.Logf), nil)
	rc.logf = t.Logf
	reconcileRunning.Store(rc)
	if reconcileVolumeCommand("r0", 20) {
		t.Fatal("without single_owner the owner took the volume")
	}
	rc.owners = newReconcileOwners([]string{"r0"}, reconcileActions{
		volume: func(string) *volumeOwner { return owner },
		hold:   func(string) string { return hold },
		run:    func(f func()) { f() },
	}, time.Now, t.Logf)
	if !reconcileVolumeCommand("r0", 20) || reconcileVolumeCommand("r7", 20) {
		t.Fatal("ownership is per room")
	}
	owner.step()
	hold = "duck"
	if reconcileVolumeCommand("r0", 5) {
		t.Fatal("a duck's room took the owner's path")
	}
	// The HomePod echo of 20 is no wish; a real button press is.
	hold = ""
	desiredVolume("r0", 20, "homepod")
	if rc.desired.get("r0").Volume != -1 {
		t.Fatalf("echo recorded as a wish: %+v", rc.desired.get("r0"))
	}
	desiredVolume("r0", 44, "homepod")
	if rc.desired.get("r0").Volume != 44 || owner.level() != 44 {
		t.Fatalf("button press: desired %+v owner %d", rc.desired.get("r0"), owner.level())
	}
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(homepod) != "[20]" {
		t.Fatalf("HomePod writes = %v", homepod)
	}
}

// A generic engine volume event also carries a restored or remembered level
// (a transfer reports 100 %): in an owned room only an explicit volume action
// (the Spotify app's slider) is a wish, and only that one reaches the HomePod.
func TestOwnedRoomVolumeOnlyFromExplicitActions(t *testing.T) {
	oldDir, oldStore := dataDir, store
	dataDir = t.TempDir()
	store = newRoomStore()
	t.Cleanup(func() { dataDir, store = oldDir, oldStore; reconcileRunning.Store(nil) })
	var mu sync.Mutex
	var homepod []int
	owner := newVolumeOwner("r0", func(level int) error { mu.Lock(); homepod = append(homepod, level); mu.Unlock(); return nil }, func(int) {}, time.Now, t.Logf)
	rc := newReconciler(reconcileModeShadow, newDesiredStore("", time.Now, t.Logf), nil)
	rc.logf = t.Logf
	rc.owners = newReconcileOwners([]string{"r0"}, reconcileActions{
		volume: func(string) *volumeOwner { return owner },
		run:    func(f func()) { f() },
	}, time.Now, t.Logf)
	reconcileRunning.Store(rc)

	desiredFromEngineEvent("playing", glStatus{}, "r0")
	desiredFromEngineEvent("volume", glStatus{HasVol: true, VolPct: 100}, "r0") // restored, not a wish
	if v := rc.desired.get("r0").Volume; v != -1 || owner.level() != -1 {
		t.Fatalf("a generic volume event became a wish: desired %d owner %d", v, owner.level())
	}
	// The manager's own write is filtered before the queue; the app's slider is queued.
	queueVolumeAction(map[string]any{"origin": "api", "value": float64(30), "manager_process": "p", "request_id": "q"}, glStatus{}, "r0")
	queueVolumeAction(map[string]any{"origin": "spotify_connect", "value": float64(18)}, glStatus{}, "r0")
	if len(rc.engineEvents) != 1 {
		t.Fatalf("queued %d volume actions, want 1", len(rc.engineEvents))
	}
	e := <-rc.engineEvents
	desiredFromEngineEvent(e.typ, e.st, e.roomID)
	owner.step()
	mu.Lock()
	defer mu.Unlock()
	if rc.desired.get("r0").Volume != 18 || fmt.Sprint(homepod) != "[18]" {
		t.Fatalf("slider: desired %d, HomePod writes %v", rc.desired.get("r0").Volume, homepod)
	}

	// Without single_owner no volume action is queued (today's behaviour).
	rc.owners = nil
	queueVolumeAction(map[string]any{"origin": "spotify_connect", "value": float64(40)}, glStatus{}, "r0")
	if len(rc.engineEvents) != 0 {
		t.Fatal("a volume action was queued without single_owner")
	}
}
