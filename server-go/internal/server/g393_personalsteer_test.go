package server

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/threads"
)

// G393: a busy personal thread whose Node-less turn runs takes the text as
// a steer in Go and returns at once; one Go does not serve still goes to
// Node's op.
func TestG393PersonalSteer(t *testing.T) {
	ctx := context.Background()
	g := newG179Start(t)
	g.busyNow = true
	var steers []string
	g.p.steer = func(frame []byte) (bool, bool) {
		steers = append(steers, string(frame))
		return true, true
	}
	meta := jsonx.NewObject()
	meta.Set("personalRunId", "r1")
	ok, err := g.p.start(ctx, "t1", "openai:gpt", "more", "dispatch", meta, "")
	if !ok || err != nil {
		t.Fatalf("start: %v %v", ok, err)
	}
	want := `{"type":"steer_generation","data":{"threadId":"t1","userMessage":{"role":"user","parts":[{"type":"text","text":"more"}]},"source":"dispatch","userMessageMetadata":{"personalRunId":"r1"}}}`
	if len(steers) != 1 || steers[0] != want {
		t.Fatalf("steers %v", steers)
	}
	if len(g.frames) != 0 || g.sleeps != 0 {
		t.Errorf("started %d turns, waited %d polls", len(g.frames), g.sleeps)
	}

	// No source: still one, so the main conversation does not fork.
	steers = nil
	if ok, _ := g.p.start(ctx, "t1", "m", "x", "", nil, ""); !ok {
		t.Fatal("not steered")
	}
	if want := `{"type":"steer_generation","data":{"threadId":"t1","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"personal"}}`; steers[0] != want {
		t.Errorf("frame %s", steers[0])
	}

	// Not served (a Node turn, or none to take it): Node's op, as before.
	for _, live := range []bool{true, false} {
		g := newG179Start(t)
		g.busyNow = true
		g.p.steer = func([]byte) (bool, bool) { return false, live }
		ok, err := g.p.start(ctx, "t1", "m", "x", "dispatch", nil, "")
		if ok || !errors.Is(err, httpx.ErrDefer) || httpx.DeferWhy(err) != "thread busy, Node steers" || len(g.frames) != 0 {
			t.Errorf("live %v: %v %v", live, ok, err)
		}
	}
}

type g393NodeLessRunner struct {
	live    map[string]bool
	stopped map[string]bool
}

func (r *g393NodeLessRunner) HoldStop(turnID string) (func(), bool) {
	if !r.live[turnID] {
		return func() {}, false
	}
	return func() {}, true
}
func (r *g393NodeLessRunner) Abort(turnID string) { r.stopped[turnID] = true }
func (r *g393NodeLessRunner) StopGate(string) string {
	return "claimed"
}
func (r *g393NodeLessRunner) NodeLess(turnID string) bool { return r.live[turnID] }
func (r *g393NodeLessRunner) StopLocal(turnID string) bool {
	if !r.live[turnID] || r.stopped[turnID] {
		return false
	}
	r.stopped[turnID] = true
	return true
}
func (r *g393NodeLessRunner) SteerTurn(turnID string) (bool, bool) {
	return r.live[turnID] && !r.stopped[turnID], false
}

// TestG393PersonalSteerRealSteerSendAndSingleDelivery (GitHub #1382):
// wires personalStart to the real threads.Service.SteerSend and
// SupersedeNodeLess with a running Node-less Go turn (and no Node-side
// generation).
//
//  1. Normal path: personal send's steer_generation (carrying source="dispatch")
//     is served in Go and queued once into the active Go turn, never deferring
//     to Node, so the supplemental message is consumed once and delivery runs
//     exactly once.
//  2. Forced handoff path (e.g. ALMA_NODE_LOCAL_STEER=1): when Go cannot steer
//     a live Node-less turn and must defer to Node, the old Go turn loses
//     execution rights before Node can start a new turn, keeping delivery at 1.
func TestG393PersonalSteerRealSteerSendAndSingleDelivery(t *testing.T) {
	ctx := context.Background()

	t.Run("steers running Node-less Go turn without waking Node", func(t *testing.T) {
		gen := &genreg.Registry{}
		runner := &g393NodeLessRunner{
			live:    map[string]bool{"tu1": true},
			stopped: map[string]bool{},
		}
		svc := threads.New(func() string { return "" }, "", nil, nil, nil)
		svc.EnableControls(&threads.Controls{
			Gen:          gen,
			Runner:       runner,
			PersonalMain: func(context.Context) (string, bool) { return "main", true },
		})
		var savedCount int
		svc.SteerSave = func(_ context.Context, _ string, _ json.RawMessage, _ json.RawMessage, _ func(context.Context, string, any) error, _ func(string, string, string)) (*jsonx.Object, *jsonx.Object, bool, string) {
			savedCount++
			out := jsonx.NewObject()
			out.Set("id", "row-steer-1")
			out.Set("broadcast", true)
			msg := jsonx.NewObject()
			msg.Set("id", "user-steer-1")
			msg.Set("role", "user")
			return out, msg, false, ""
		}

		gid := gen.Reserve("t1", "c1")
		gen.Create("t1", gid)
		if !gen.GoOwnGen("t1", "tu1", gid) {
			t.Fatal("GoOwnGen")
		}
		gen.MarkLocal("t1", "tu1")

		g := newG179Start(t)
		g.p.busy = svc.Busy
		g.p.steer = svc.SteerSend
		g.p.stopNodeLess = svc.SupersedeNodeLess

		meta := jsonx.NewObject()
		meta.Set("personalRunId", "run-1")
		ok, err := g.p.start(ctx, "t1", "openai:gpt", "report progress and send once", "dispatch", meta, "")
		if !ok || err != nil {
			t.Fatalf("start on busy Node-less Go turn = (%v, %v), want (true, nil)", ok, err)
		}
		if runner.stopped["tu1"] {
			t.Fatal("expected running Go turn to stay active when steered")
		}
		if savedCount != 1 {
			t.Fatalf("SteerSave called %d times, want 1", savedCount)
		}
		queued := gen.Steers("t1")
		if len(queued) != 1 || queued[0] != "user-steer-1" {
			t.Fatalf("steer queue = %v, want [user-steer-1]", queued)
		}

		// Simulate the single active Go turn folding the steer and delivering once.
		var deliveries atomic.Int32
		if !runner.stopped["tu1"] {
			gen.SteerTake("t1", queued)
			deliveries.Add(1)
		}
		if got := deliveries.Load(); got != 1 {
			t.Fatalf("deliveries = %d, want 1", got)
		}
		if rem := gen.Steers("t1"); len(rem) != 0 {
			t.Fatalf("remaining steers = %v, want empty", rem)
		}
	})

	t.Run("revokes unsteered Node-less Go turn before Node handoff", func(t *testing.T) {
		t.Setenv("ALMA_NODE_LOCAL_STEER", "1")
		gen := &genreg.Registry{}
		runner := &g393NodeLessRunner{
			live:    map[string]bool{"tu1": true},
			stopped: map[string]bool{},
		}
		svc := threads.New(func() string { return "" }, "", nil, nil, nil)
		svc.EnableControls(&threads.Controls{
			Gen:          gen,
			Runner:       runner,
			PersonalMain: func(context.Context) (string, bool) { return "main", true },
		})

		gid := gen.Reserve("t1", "c1")
		gen.Create("t1", gid)
		if !gen.GoOwnGen("t1", "tu1", gid) {
			t.Fatal("GoOwnGen")
		}
		gen.MarkLocal("t1", "tu1")

		g := newG179Start(t)
		g.p.busy = svc.Busy
		g.p.steer = svc.SteerSend
		g.p.stopNodeLess = svc.SupersedeNodeLess

		ok, err := g.p.start(ctx, "t1", "openai:gpt", "continue and send once", "dispatch", nil, "")
		if ok || !errors.Is(err, httpx.ErrDefer) || httpx.DeferWhy(err) != "thread busy, Node steers" {
			t.Fatalf("start with local steer disabled = (%v, %v), want defer", ok, err)
		}
		if !runner.stopped["tu1"] {
			t.Fatal("expected unsteered Node-less Go turn to be aborted before deferring to Node")
		}
		if gen.Busy("t1") {
			t.Fatal("expected Node-less Go turn removed from registry before Node handoff")
		}

		// Simulate old Go turn attempting delivery after handoff + Node's new turn delivering.
		var deliveries atomic.Int32
		if !runner.stopped["tu1"] {
			deliveries.Add(1) // old Go turn must not execute tools
		}
		deliveries.Add(1) // Node's new turn executes once
		if got := deliveries.Load(); got != 1 {
			t.Fatalf("deliveries = %d, want 1", got)
		}
	})
}
