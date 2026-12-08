package main

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Session volume (owner decision 27 Nov): the 35 % start level applies only
// when a listening session starts after 15 min of silence in the room. Within a
// session a new song, playlist or station keeps the room's current volume.

func sessionFixture(t *testing.T) *time.Time {
	t.Helper()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	previousClock, previousOutputs := sessionClock, sessionOutputs
	previousSet, previousState := sessionSetVolume, sessionPlayerState
	sessionClock = func() time.Time { return now }
	resetSessions := func() {
		roomSessions.Lock()
		roomSessions.rooms = map[string]roomSession{}
		roomSessions.Unlock()
	}
	resetSessions()
	t.Cleanup(func() {
		sessionClock, sessionOutputs = previousClock, previousOutputs
		sessionSetVolume, sessionPlayerState = previousSet, previousState
		resetSessions()
	})
	return &now
}

func TestStartLevelKeepsTheSessionLevelAndCapsOnlyAFreshSession(t *testing.T) {
	now := sessionFixture(t)
	if got := startLevelForRoomVolume("r0", 60); got != 35 {
		t.Fatalf("fresh session (never played) starts at %d, want 35", got)
	}
	if got := startLevelForRoomVolume("r0", 8); got != 8 {
		t.Fatalf("a room set lower starts at %d, want its own 8", got)
	}
	markRoomAudible("r0", 60)
	if got := startLevelForRoomVolume("r0", 60); got != 60 {
		t.Fatalf("within a session the start is %d, want the current 60", got)
	}
	// Another store remembering a louder level never wins over the session's own level.
	if got := startLevelForRoomVolume("r0", 90); got != 60 {
		t.Fatalf("within a session a stale 90 starts at %d, want the session's 60", got)
	}
	*now = now.Add(sessionQuietAfter - time.Second)
	if got := startLevelForRoomVolume("r0", 60); got != 60 {
		t.Fatalf("stopped 14:59 ago starts at %d, want 60", got)
	}
	*now = now.Add(time.Second)
	if got := startLevelForRoomVolume("r0", 60); got != 35 {
		t.Fatalf("after 15 min of silence the start is %d, want 35", got)
	}
	if got := startLevelForRoomVolume("r7", 60); got != 35 {
		t.Fatalf("another room's session leaked: %d", got)
	}
}

func TestSessionKeeperLowersAQuietRoomOnlyAfterFifteenMinutes(t *testing.T) {
	now := sessionFixture(t)
	rooms := []*Room{
		{ID: "r0", Idx: 0, Name: "Køkkenalrum", HomepodID: "101", OwnTone: "http://primary"},
		{ID: "r7", Idx: 7, Name: "Fridas", HomepodID: "107", OwnTone: "http://r7"},
	}
	state := "play"
	outputs := []device{
		{ID: "101", Selected: true, volume: 60, hasVolume: true},
		{ID: "107", Selected: false, volume: 20, hasVolume: true},
	}
	var sets []string
	sessionPlayerState = func(base string) string {
		if base != "http://primary" {
			t.Fatalf("read %s, want the primary OwnTone", base)
		}
		return state
	}
	sessionOutputs = func(string) ([]device, bool) { return outputs, true }
	sessionSetVolume = func(base, id string, pct int) {
		sets = append(sets, fmt.Sprintf("%s %s %d", base, id, pct))
	}
	noRadio := func(string) (bool, int) { return false, -1 }

	keepSessionVolumes(rooms, noRadio) // Køkkenalrum plays at 60 %
	if level, ok := roomSessionLevel("r0"); !ok || level != 60 {
		t.Fatalf("playing room session %d %v, want 60", level, ok)
	}
	if len(sets) != 0 {
		t.Fatalf("a playing room was touched: %q", sets)
	}
	state = "pause"
	*now = now.Add(14 * time.Minute)
	keepSessionVolumes(rooms, noRadio)
	if len(sets) != 0 {
		t.Fatalf("paused 14 min: the session's volume was lowered: %q", sets)
	}
	*now = now.Add(time.Minute)
	keepSessionVolumes(rooms, noRadio)
	if len(sets) != 1 || sets[0] != "http://primary 101 35" {
		t.Fatalf("quiet 15 min: sets %q, want Køkkenalrum's output back to 35", sets)
	}
	// Fridas never played and sits at 20 %: never raised, never touched.
	outputs[0].volume = 35
	keepSessionVolumes(rooms, noRadio)
	if len(sets) != 1 {
		t.Fatalf("an output at or under the ceiling was touched: %q", sets)
	}
}

func TestSessionKeeperCountsTheRadioAsListening(t *testing.T) {
	now := sessionFixture(t)
	rooms := []*Room{{ID: "r0", Idx: 0, Name: "Køkkenalrum", HomepodID: "101", OwnTone: "http://primary"}}
	sessionPlayerState = func(string) string { return "stop" }
	sessionOutputs = func(string) ([]device, bool) {
		return []device{{ID: "101", volume: 70, hasVolume: true}}, true
	}
	var sets int
	sessionSetVolume = func(string, string, int) { sets++ }
	radio := func(id string) (bool, int) { return id == "r0", 50 }
	keepSessionVolumes(rooms, radio)
	*now = now.Add(20 * time.Minute)
	keepSessionVolumes(rooms, radio)
	if sets != 0 {
		t.Fatal("the keeper lowered a room that plays the radio")
	}
	if level, ok := roomSessionLevel("r0"); !ok || level != 50 {
		t.Fatalf("radio session %d %v, want 50", level, ok)
	}
}

// Owner, 27 Nov: switching stations used to turn the radio down to 35 % every time.
func TestRadioStationChangeKeepsTheCurrentVolume(t *testing.T) {
	sessionFixture(t)
	p, fake, _ := newTestRadio(t)
	if err := radioStart(t, p, "a1", "p3", "r7", nil); err != nil {
		t.Fatal(err)
	}
	if fake.volumes["107"] != 35 {
		t.Fatalf("the session's first start is %d, want 35", fake.volumes["107"])
	}
	fifty := 50
	if _, err := p.execute(context.Background(), radioCommand{ActionID: "a2", Action: "volume", VolumePercent: &fifty}); err != nil {
		t.Fatal(err)
	}
	if err := radioStart(t, p, "a3", "p1", "r7", nil); err != nil {
		t.Fatal(err)
	}
	if fake.volumes["107"] != 50 || *p.snapshot().VolumePercent != 50 {
		t.Fatalf("station change started at %d, want the current 50", fake.volumes["107"])
	}
}

// Owner, 8 Dec: switching station while the radio plays must keep the level
// the owner set, also when it was turned down; only a cold start uses the
// start level. Repeated quick station changes keep it too.
func TestRadioStationChangeKeepsALoweredVolume(t *testing.T) {
	now := sessionFixture(t)
	p, fake, _ := newTestRadio(t)
	if err := radioStart(t, p, "b1", "p3", "r7", nil); err != nil {
		t.Fatal(err)
	}
	for i, level := range []int{12, 31} {
		v := level
		if _, err := p.execute(context.Background(), radioCommand{ActionID: fmt.Sprintf("b-vol-%d", i), Action: "volume", VolumePercent: &v}); err != nil {
			t.Fatal(err)
		}
		for j, station := range []string{"p1", "p3", "p1"} {
			if err := radioStart(t, p, fmt.Sprintf("b-%d-%d", i, j), station, "r7", nil); err != nil {
				t.Fatal(err)
			}
			if fake.volumes["107"] != level || *p.snapshot().VolumePercent != level {
				t.Fatalf("station change %d after setting %d played at %d (state %d)", j, level, fake.volumes["107"], *p.snapshot().VolumePercent)
			}
		}
	}
	// A cold start after the long quiet uses the start level again.
	if _, err := p.execute(context.Background(), radioCommand{ActionID: "b-stop", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	fake.volumes["107"] = 60
	*now = now.Add(sessionQuietAfter)
	if err := radioStart(t, p, "b-cold", "p3", "r7", nil); err != nil {
		t.Fatal(err)
	}
	if fake.volumes["107"] != 35 {
		t.Fatalf("cold start after the quiet played at %d, want 35", fake.volumes["107"])
	}
}

// Spotify played at 60 % in Køkkenalrum a minute ago: the radio there starts
// at 60, not at the radio player's own remembered level.
func TestRadioWithinASpotifySessionStartsAtTheSessionLevel(t *testing.T) {
	sessionFixture(t)
	p, fake, _ := newTestRadio(t)
	fake.volumes["101"] = 90 // the radio player's own stale level
	markRoomAudible("r0", 60)
	if err := radioStart(t, p, "a1", "p3", "r0", nil); err != nil {
		t.Fatal(err)
	}
	if fake.volumes["101"] != 60 {
		t.Fatalf("radio within a Spotify session started at %d, want 60", fake.volumes["101"])
	}
}

// Lead decision: a start is never refused because of the level; a room above
// the caller's max_volume starts at max_volume.
func TestRoomContentStartLevelIsClampedToTheCallersCeiling(t *testing.T) {
	for _, tc := range []struct {
		offered int
		ceiling any
		want    int
	}{{60, 100, 60}, {60, 40, 40}, {60, float64(40), 40}, {8, 35, 8}} {
		request := roomContentRequest{Offer: roomContentOffer{Percent: tc.offered}, Args: map[string]any{"max_volume": tc.ceiling}}
		if got := roomContentStartLevel(request); got != tc.want {
			t.Fatalf("offered %d under %v starts at %d, want %d", tc.offered, tc.ceiling, got, tc.want)
		}
	}
}
