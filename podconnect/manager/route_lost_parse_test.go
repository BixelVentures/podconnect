package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Green 10 Dec 16:56: OwnTone reported the dead route as "route_lost", but the
// manager's closed word list dropped it, so the watchdog never saw it and the
// next start stayed silent (17:39 output_silent). The word must survive the
// real /api/outputs parser.
func TestFetchOutputsKeepsRouteLost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"outputs":[{"id":"47226606268305","type":"AirPlay 2","name":"Køkkenalrum HomePod","selected":true,"emission":"route_lost","emitted_packets":4253},{"id":"7","type":"AirPlay 2","name":"Other","selected":false,"emission":"none"}]}`))
	}))
	defer srv.Close()
	devs, ok := fetchOutputsFrom(srv.URL)
	if !ok || len(devs) != 2 {
		t.Fatalf("outputs: %v %v", ok, devs)
	}
	if devs[0].emission != routeLost {
		t.Fatalf("route_lost dropped by the parser: %q", devs[0].emission)
	}
	if id, lost := routeLostOutput(devs); !lost || id != "47226606268305" {
		t.Fatalf("routeLostOutput: %q %v", id, lost)
	}
	if outputEmission("bogus") != "" {
		t.Fatal("unknown words must still be dropped")
	}
}

// After the session left the room (no Spotify session active), a dead route is
// still retired, without playing anything.
func TestRouteLostWithoutSessionIsRetired(t *testing.T) {
	h, w := newWatchdogHarness(t)
	retires, natives := 0, 0
	w.act.retire = func(watchdogObservation) bool { retires++; return true }
	w.act.native = func(watchdogObservation) bool { natives++; return true }
	h.obs = watchdogObservation{Active: false, Known: true, OutputID: "47226606268305", Emission: routeLost}
	h.run(w, 2*time.Minute)
	if retires != 1 || natives != 0 || h.reselects != 0 || h.resets != 0 {
		t.Fatalf("idle route_lost: retires=%d natives=%d reselects=%d resets=%d %v", retires, natives, h.reselects, h.resets, h.lines)
	}
	if !strings.Contains(strings.Join(h.lines, "\n"), "nothing resumed") {
		t.Fatalf("no log line: %v", h.lines)
	}
}
