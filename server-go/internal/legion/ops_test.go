package legion

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestSpawnEffortOverride(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	var eng string
	for _, sl := range list(at(s, "slots")) {
		if at(sl, "unit.role") != "cmd" {
			eng = at(sl, "unit.callsign").(string)
			break
		}
	}
	if _, err := r.svc.UpdateUnit(obj("unit", eng, "agent", "agy", "model", "gemini-4-carbon", "effort", "medium")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("confirmBrief", false))); err != nil {
		t.Fatal(err)
	}
	dv, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Effort override", "lead", "herdr:hc:t1", "self", true))
	d := must(t, dv, err)
	opID := at(d, "op.id")
	plan := obj("rounds", arr(obj("title", "R1", "tasks", arr(obj("callsign", eng, "what", "probe")))))
	if _, err := r.svc.Plan(obj("op", opID, "plan", plan)); err != nil {
		t.Fatal(err)
	}

	// Explicit effort on spawn overrides the unit's default for this launch without mutating the standing unit.
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", eng, "text", "probe", "effort", "high")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	b := r.spawned[len(r.spawned)-1]
	r.mu.Unlock()
	if got := jsonx.ToString(b.Val("effort")); got != "high" {
		t.Fatalf("spawn effort = %q, want high", got)
	}
	if got := at(r.unitBy(eng), "effort"); got != "medium" {
		t.Fatalf("standing unit effort mutated to %v, want medium", got)
	}
	op := r.op(opID.(string))
	var memberEffort any
	for _, m := range list(at(op, "op.members")) {
		if at(m, "callsign") == eng {
			memberEffort = at(m, "effort")
		}
	}
	if memberEffort != "high" {
		t.Fatalf("op member effort = %v, want high", memberEffort)
	}

	// reasoningEffort alias is accepted on spawn too.
	r.setChild(0, "done", nil)
	r.tick()
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", eng, "text", "probe again", "reasoningEffort", "xhigh")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	b2 := r.spawned[len(r.spawned)-1]
	r.mu.Unlock()
	if got := jsonx.ToString(b2.Val("effort")); got != "xhigh" {
		t.Fatalf("spawn reasoningEffort = %q, want xhigh", got)
	}
}
