package genreg

import (
	"reflect"
	"testing"
)

// localTurn registers a Node-less Go turn on thread th as the idle driver
// does (Reserve, Create, GoOwnGen, MarkLocal).
func localTurn(t *testing.T, r *Registry, th, turn string) {
	t.Helper()
	gid := r.Reserve(th, "c-"+th)
	r.Create(th, gid)
	if !r.GoOwnGen(th, turn, gid) || !r.MarkLocal(th, turn) {
		t.Fatalf("%s: not registered as a Node-less turn", th)
	}
}

// TestLocalSurvivesNode: a Node that connects mid-turn (its sync of its own
// generations and queues), clears, or goes away leaves a Node-less turn's
// entry and steering queue alone; Node's own entries follow Node.
func TestLocalSurvivesNode(t *testing.T) {
	var r Registry
	localTurn(t, &r, "loc", "turn-1")
	r.SteerAppend("loc", "s1", []byte(`{"id":"s1"}`))
	r.NodeSetGen("node", 7)
	r.SteerSetBodies("node", []string{"n1"}, raws(`{"id":"n1"}`))

	r.NodeSyncGen([]string{"other"}, []uint64{9})
	r.SteerSyncBodies(map[string][]string{"other": {"o1"}}, nil)
	if got, ok := r.GoTurn("loc"); !ok || got != "turn-1" || !r.Local("loc") {
		t.Fatalf("sync dropped the Node-less turn: %q %v", got, ok)
	}
	if _, ok := r.Get("node"); ok {
		t.Fatal("sync kept a generation Node no longer lists")
	}
	if ids, b := r.SteerSnapshot("loc"); !reflect.DeepEqual(ids, []string{"s1"}) || len(b) != 1 {
		t.Fatalf("sync dropped the Node-less queue: %v %s", ids, b)
	}
	if r.Steers("node") != nil || r.Steers("other") == nil {
		t.Fatalf("Node's queues: node %v other %v", r.Steers("node"), r.Steers("other"))
	}
	if got := r.Ordered(); !reflect.DeepEqual(got, []string{"other", "loc"}) {
		t.Fatalf("order %v", got)
	}
	all, nonLocal, local := r.OrderedSplit()
	if !reflect.DeepEqual(all, []string{"other", "loc"}) || !reflect.DeepEqual(nonLocal, []string{"other"}) || !reflect.DeepEqual(local, []string{"loc"}) {
		t.Fatalf("OrderedSplit: all=%v nonLocal=%v local=%v", all, nonLocal, local)
	}

	r.NodeClear()
	r.SteerClear()
	if !r.Local("loc") || r.Steers("loc") == nil || r.Running("other") || r.Steers("other") != nil {
		t.Fatalf("clear: local %v steers %v other %v", r.Local("loc"), r.Steers("loc"), r.Running("other"))
	}

	r.NodeSetGen("gone", 3)
	r.GoOwnGen("gone", "turn-2", 3)
	if turns := r.Reset(); !reflect.DeepEqual(turns, []string{"turn-2"}) {
		t.Fatalf("reset returned %v, want only the Node-held Go turn", turns)
	}
	if !r.Local("loc") || r.Steers("loc") == nil {
		t.Fatal("reset dropped the Node-less turn")
	}

	// Node syncing a generation on the same thread: the thread is Node's.
	r.NodeSyncGen([]string{"loc"}, []uint64{99})
	if r.Local("loc") {
		t.Fatal("a generation Node lists on the thread kept the local mark")
	}
	if e, _ := r.Get("loc"); e.Owner != OwnerNode {
		t.Fatalf("entry %+v", e)
	}
}

// TestLocalMarkEnds: the mark goes with the turn's entry.
func TestLocalMarkEnds(t *testing.T) {
	var r Registry
	if r.MarkLocal("x", "t") {
		t.Fatal("marked a thread with no entry")
	}
	localTurn(t, &r, "a", "ta")
	if _, ok := r.EndGoTurn("a", "ta"); !ok || r.Local("a") {
		t.Fatal("EndGoTurn kept the mark")
	}
	localTurn(t, &r, "b", "tb")
	r.EndGo("b", "tb")
	if r.Local("b") {
		t.Fatal("EndGo kept the mark")
	}
	localTurn(t, &r, "c", "tc")
	r.NodeSetGen("c", 42) // a new generation supersedes the turn
	if r.Local("c") {
		t.Fatal("a Node set kept the mark")
	}
	r.NodeSyncGen(nil, nil)
	if r.Running("c") {
		t.Fatal("the superseded entry survived Node's sync")
	}
}

// TestSteerAppendTake: Go's own queue for a Node-less turn — appended with
// bodies, taken by the fold, later steers kept.
func TestSteerAppendTake(t *testing.T) {
	var r Registry
	n := 0
	r.OnChange = func() { n++ }
	r.SteerAppend("t", "a", []byte(`{"id":"a"}`))
	r.SteerAppend("t", "b", []byte(`{"id":"b"}`))
	ids, b := r.SteerSnapshot("t")
	if !reflect.DeepEqual(ids, []string{"a", "b"}) || len(b) != 2 || string(b[1]) != `{"id":"b"}` {
		t.Fatalf("append: %v %s", ids, b)
	}
	r.SteerAppend("t", "c", []byte(`{"id":"c"}`))
	r.SteerTake("t", []string{"a", "b"})
	ids, b = r.SteerSnapshot("t")
	if !reflect.DeepEqual(ids, []string{"c"}) || len(b) != 1 || string(b[0]) != `{"id":"c"}` {
		t.Fatalf("take: %v %s", ids, b)
	}
	r.SteerTake("t", []string{"c"})
	if r.Steers("t") != nil {
		t.Fatal("queue left after taking all")
	}
	if n != 5 {
		t.Fatalf("%d notifications, want 5", n)
	}
	// A queue without bodies stays without: never a misaligned body.
	r.SteerSet("u", []string{"x"})
	r.SteerAppend("u", "y", []byte(`{"id":"y"}`))
	if ids, b := r.SteerSnapshot("u"); len(ids) != 2 || b != nil {
		t.Fatalf("misaligned append: %v %s", ids, b)
	}
}

func TestResetDroppedPreservesLocalClaimsAndReportsDropped(t *testing.T) {
	var r Registry
	localTurn(t, &r, "loc-turn", "turn-local")
	r.NodeSetGen("node-running", 5)
	r.NodeSetGen("go-nonlocal", 6)
	r.GoOwnGen("go-nonlocal", "turn-nonlocal", 6)

	if !r.ClaimIdle("lane-node", "c-node") {
		t.Fatal("claim lane-node failed")
	}
	gidNode := r.Reserve("lane-node", "c-node")
	if !r.ClaimIdle("lane-local", "c-local") {
		t.Fatal("claim lane-local failed")
	}
	gidLocal := r.Reserve("lane-local", "c-local")

	turns, dropped := r.ResetDropped(func(cid string) bool { return cid == "c-local" })
	if !reflect.DeepEqual(turns, []string{"turn-nonlocal"}) {
		t.Fatalf("turns = %v, want [turn-nonlocal]", turns)
	}
	wantDropped := []string{"go-nonlocal", "lane-node", "node-running"}
	if !reflect.DeepEqual(dropped, wantDropped) {
		t.Fatalf("dropped = %v, want %v", dropped, wantDropped)
	}
	if !r.Local("loc-turn") {
		t.Fatal("local running turn was dropped")
	}
	if !r.Claimed("lane-local") || !r.Reserved(gidLocal) {
		t.Fatal("local-prepare claim or its reservation was dropped")
	}
	if r.Claimed("lane-node") || r.Reserved(gidNode) {
		t.Fatal("Node-bound claim or its reservation survived reset")
	}
}
