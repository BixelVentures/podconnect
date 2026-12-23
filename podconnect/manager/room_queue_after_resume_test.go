package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A command that did not move the engine's queue must not cost a queue press that was already chosen: a resume put
// aside by the press itself, or a seek. The press was answered »the engine moved« (409), though nothing had moved.
func TestQueuePressAfterACommandThatMovedNothingIsSent(t *testing.T) {
	for name, command := range map[string]func(*jumpEngine){
		"a resume put aside": func(e *jumpEngine) {
			if err := roomControlResume(&Room{}, &Room{}, healTicket(roomControlOrder.gen.Load()-1)); err != nil {
				t.Fatal(err)
			}
		},
		"a seek the engine refused": func(e *jumpEngine) {
			gen := roomControlOrder.gen.Load()
			_ = roomControlSpotify(&Room{Librespot: "http://127.0.0.1:1"}, &Room{}, roomControlRequest{Action: "seek", PositionMS: new(int)})
			roomControlOrder.gen.Store(gen) // Only what moved the engine is asked about here, not the place in the order.
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJumpEngine(t)
			if e.read(t).Code != 200 {
				t.Fatal("read")
			}
			roomControlOrder.gen.Add(1)
			id := preparedID(t, e.choose(t, "4"))
			command(e)
			if out := commitID(id); !accepted(out) || e.playing != "4" {
				t.Fatalf("the press was refused although nothing moved the engine: %d %s", out.Code, out.Body.String())
			}
		})
	}
}

// A row chosen while a next is on its way comes from the queue before it. When the engine has moved, the press is refused
// before the engine is asked: »unknown« would keep the caller from making it again.
func TestQueuePressPreparedDuringASkipKnowsThatTheEngineMoved(t *testing.T) {
	e := newJumpEngine(t)
	atEngine, answer, skipped := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(atEngine)
		<-answer
	}))
	defer engine.Close()
	go func() {
		skipped <- roomControlSkip(context.Background(), &Room{Librespot: engine.URL}, &Room{}, "next", glStatus{}, roomControlOrder.gen.Load())
	}()
	<-atEngine
	if e.read(t).Code != 200 {
		t.Fatal("read")
	}
	id := preparedID(t, e.choose(t, "4"))
	e.revision++
	close(answer)
	if err := <-skipped; err != nil {
		t.Fatal(err)
	}
	if out := commitID(id); out.Code != 409 || e.commits != 0 {
		t.Fatalf("sent on the queue before the skip: %d %s", out.Code, out.Body.String())
	}
}
