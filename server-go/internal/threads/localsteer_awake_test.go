package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type nodeLessSteerRunner struct {
	nodeLessCtlRunner
}

func (r *nodeLessSteerRunner) SteerTurn(turnID string) (bool, bool) {
	return r.live[turnID], false
}

func TestSteerSendServesNodeLessTurnAfterNodeAwake(t *testing.T) {
	r := newLocalHubRig(t)
	runner := &nodeLessSteerRunner{nodeLessCtlRunner{ctlRunner: ctlRunner{log: r.log, live: map[string]bool{"tu1": true}}, stopped: map[string]bool{}}}
	r.svc.ctl.Runner = runner
	r.svc.ctl.PersonalMain = func(context.Context) (string, bool) { return "", true }
	r.svc.SteerSave = func(_ context.Context, _ string, _ json.RawMessage, _ json.RawMessage, _ func(context.Context, string, any) error, _ func(string, string, string)) (*jsonx.Object, *jsonx.Object, bool, string) {
		out := jsonx.NewObject()
		out.Set("id", "row-s1")
		out.Set("broadcast", true)
		msg := jsonx.NewObject()
		msg.Set("id", "user-steer-1")
		msg.Set("role", "user")
		return out, msg, false, ""
	}
	gen := r.svc.ctl.Gen
	gen.NodeSet("th1")
	if !gen.GoOwn("th1", "tu1") {
		t.Fatal("GoOwn")
	}
	// Simulate Node waking up mid-turn (e.g. for a Node tool shell).
	r.svc.onUpstreamUp()
	if r.svc.local() {
		t.Fatal("expected local()=false once Node woke up")
	}
	if !r.svc.HasNodeLessTurn("th1") {
		t.Fatal("expected HasNodeLessTurn(th1)=true")
	}
	if r.svc.HasNodeLessTurn("th-other") {
		t.Fatal("expected HasNodeLessTurn(th-other)=false")
	}

	frame := []byte(`{"type":"steer_generation","data":{"threadId":"th1","userMessage":{"role":"user","parts":[{"type":"text","text":"hi"}]},"userMessageMetadata":{"automated":true}}}`)
	served, live := r.svc.SteerSend(frame)
	if !served || !live {
		t.Fatalf("SteerSend on awake Node-less turn = (%v, %v), want (true, true)", served, live)
	}
	if q := gen.Steers("th1"); len(q) != 1 || q[0] != "user-steer-1" {
		t.Fatalf("steer queue = %v, want [user-steer-1]", q)
	}

	// Non-Node-less thread while Node is awake must still defer to Node (false, true).
	otherFrame := []byte(`{"type":"steer_generation","data":{"threadId":"th-other","userMessage":{"role":"user","parts":[{"type":"text","text":"hi"}]}}}`)
	served, live = r.svc.SteerSend(otherFrame)
	if served || !live {
		t.Fatalf("SteerSend on awake non-Node-less turn = (%v, %v), want (false, true)", served, live)
	}
}

// A steer that missed the turn's end runs on the chat's own model, or on the
// one standing in for it, and then says so: the chat is not moved to it.
func TestLocalFollowUpFrameModel(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, model TEXT);
		INSERT INTO chat_threads VALUES ('own', 'p:own'), ('dead', 'p:dead'), ('none', NULL);`)
	s := &Service{ctl: &Controls{DB: func() *sql.DB { return db }}}
	want := func(id, exp string) {
		t.Helper()
		if got := string(s.localFollowUpFrame(context.Background(), id)); got != exp {
			t.Errorf("%s: frame %s, want %s", id, got, exp)
		}
	}
	const tail = `"userMessage":null,"source":"steering-followup","goSettle":true}}`
	want("dead", `{"type":"generate_response","data":{"threadId":"dead","model":"p:dead",`+tail)
	s.ctl.TurnModel = func(_ context.Context, id string) (string, bool) {
		if id == "dead" {
			return "p:other", true
		}
		return "p:own", false
	}
	want("own", `{"type":"generate_response","data":{"threadId":"own","model":"p:own",`+tail)
	want("dead", `{"type":"generate_response","data":{"threadId":"dead","model":"p:other","standInModel":true,`+tail)
	want("none", "")
}

func TestSteerSendServesSourcedPersonalSteerOnNodeLessTurn(t *testing.T) {
	r := newLocalHubRig(t)
	runner := &nodeLessSteerRunner{nodeLessCtlRunner{ctlRunner: ctlRunner{log: r.log, live: map[string]bool{"tu1": true}}, stopped: map[string]bool{}}}
	r.svc.ctl.Runner = runner
	// Even when the thread is the personal main conversation and BusyFork is
	// unset (or PersonalMain is unknown), a sourced steer_generation must steer
	// rather than fork or defer to Node.
	r.svc.ctl.PersonalMain = func(context.Context) (string, bool) { return "th1", true }
	seq := 0
	r.svc.SteerSave = func(_ context.Context, _ string, _ json.RawMessage, _ json.RawMessage, _ func(context.Context, string, any) error, _ func(string, string, string)) (*jsonx.Object, *jsonx.Object, bool, string) {
		seq++
		id := "user-steer-1"
		if seq == 2 {
			id = "user-steer-2"
		}
		out := jsonx.NewObject()
		out.Set("id", "row-"+id)
		out.Set("broadcast", true)
		msg := jsonx.NewObject()
		msg.Set("id", id)
		msg.Set("role", "user")
		return out, msg, false, ""
	}
	gen := r.svc.ctl.Gen
	gen.NodeSet("th1")
	if !gen.GoOwn("th1", "tu1") {
		t.Fatal("GoOwn")
	}
	gen.MarkLocal("th1", "tu1")
	r.svc.onUpstreamUp()

	dispatchFrame := []byte(`{"type":"steer_generation","data":{"threadId":"th1","userMessage":{"role":"user","parts":[{"type":"text","text":"continue and send once"}]},"source":"dispatch","userMessageMetadata":{"personalRunId":"r1"}}}`)
	served, live := r.svc.SteerSend(dispatchFrame)
	if !served || !live {
		t.Fatalf("SteerSend(source=dispatch) = (%v, %v), want (true, true)", served, live)
	}
	// PersonalMain unavailable must still serve sourced steer_generation.
	r.svc.ctl.PersonalMain = func(context.Context) (string, bool) { return "", false }
	personalFrame := []byte(`{"type":"steer_generation","data":{"threadId":"th1","userMessage":{"role":"user","parts":[{"type":"text","text":"status update"}]},"source":"personal"}}`)
	served, live = r.svc.SteerSend(personalFrame)
	if !served || !live {
		t.Fatalf("SteerSend(source=personal) = (%v, %v), want (true, true)", served, live)
	}
	if q := gen.Steers("th1"); len(q) != 2 || q[0] != "user-steer-1" || q[1] != "user-steer-2" {
		t.Fatalf("steer queue = %v, want [user-steer-1 user-steer-2]", q)
	}
}

func TestOnGenAbortsSupersededNodeLessTurn(t *testing.T) {
	for _, action := range []string{"set", "create", "sync"} {
		t.Run(action, func(t *testing.T) {
			r := newLocalHubRig(t)
			runner := &nodeLessCtlRunner{
				ctlRunner: ctlRunner{log: r.log, live: map[string]bool{"tu1": true}},
				stopped:   map[string]bool{},
			}
			r.svc.ctl.Runner = runner
			gen := r.svc.ctl.Gen
			gid := gen.Reserve("th1", "c1")
			gen.Create("th1", gid)
			if !gen.GoOwnGen("th1", "tu1", gid) {
				t.Fatal("GoOwnGen")
			}
			gen.MarkLocal("th1", "tu1")

			switch action {
			case "set":
				r.svc.onGen(envelope{Action: "set", ThreadID: "th1", Gid: 99})
			case "create":
				ngid := gen.Reserve("th1", "c2")
				r.svc.onGen(envelope{Action: "create", ThreadID: "th1", Gid: ngid})
			case "sync":
				r.svc.onGen(envelope{Action: "sync", IDs: []string{"th1"}, Gids: []uint64{99}})
			}
			if !runner.stopped["tu1"] {
				t.Fatalf("action %s: expected superseded Node-less turn tu1 to be aborted", action)
			}
			if e, ok := gen.Get("th1"); !ok || e.Owner != "node" {
				t.Fatalf("action %s: registry entry = (%+v, %v), want owner node", action, e, ok)
			}
		})
	}

	// Non-Node-less Go turn: Node already owns its AbortController, so onGen must not call StopLocal.
	r := newLocalHubRig(t)
	runner := &nodeLessCtlRunner{
		ctlRunner: ctlRunner{log: r.log, live: map[string]bool{}}, // NodeLess("tu-bridged") == false
		stopped:   map[string]bool{},
	}
	r.svc.ctl.Runner = runner
	gen := r.svc.ctl.Gen
	gen.NodeSetGen("th1", 10)
	if !gen.GoOwnGen("th1", "tu-bridged", 10) {
		t.Fatal("GoOwnGen")
	}
	r.svc.onGen(envelope{Action: "set", ThreadID: "th1", Gid: 11})
	if runner.stopped["tu-bridged"] {
		t.Fatal("expected non-Node-less turn not to be locally stopped by onGen")
	}
}

func TestSupersedeNodeLess(t *testing.T) {
	r := newLocalHubRig(t)
	runner := &nodeLessCtlRunner{
		ctlRunner: ctlRunner{log: r.log, live: map[string]bool{"tu1": true}},
		stopped:   map[string]bool{},
	}
	r.svc.ctl.Runner = runner
	gen := r.svc.ctl.Gen
	gen.NodeSet("th1")
	if !gen.GoOwn("th1", "tu1") {
		t.Fatal("GoOwn")
	}
	gen.MarkLocal("th1", "tu1")
	gen.SteerAppend("th1", "s1", json.RawMessage(`{"id":"s1"}`))

	if !r.svc.SupersedeNodeLess("th1") {
		t.Fatal("SupersedeNodeLess(th1) = false, want true")
	}
	if !runner.stopped["tu1"] {
		t.Fatal("expected tu1 to be stopped")
	}
	if gen.Busy("th1") || len(gen.Steers("th1")) != 0 {
		t.Fatalf("expected registry and steers cleared, busy=%v steers=%v", gen.Busy("th1"), gen.Steers("th1"))
	}
	// Already stopped / idle: returns false.
	if r.svc.SupersedeNodeLess("th1") {
		t.Fatal("SupersedeNodeLess(idle) = true, want false")
	}
}
