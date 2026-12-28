package lead

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestLeadCodexHooksReviewAttentionAndNoSyntheticCompletion(t *testing.T) {
	r := newRig(t)
	f := &askFake{fake: r.f, asks: map[string]*Ask{}, next: map[string]*Ask{}}
	r.svc.Stop()
	r.svc = r.open(Options{Host: f})
	t.Cleanup(r.svc.Stop)

	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","title":"Hooks child","brief":"Wait on hooks review"}`)))
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","title":"Finished child","brief":"Already done"}`)))

	// Move past the fresh-start window so herdr statuses are no longer masked as starting.
	r.now.Add(freshMs + 1)

	// Control: when both children report done, Lead counts 0 children needing attention.
	r.f.setPane(0, "done")
	r.f.setPane(1, "done")
	r.svc.Sweep(r.ctx)
	expectAt(t, r.svc.All(r.ctx), map[string]any{
		"leads.0.counts.needs_you": 0,
		"leads.0.counts.done":      2,
	})

	// Child 0 surfaces the distinct manual hook review state (blocked / review) with no selectable Ask.
	r.f.mu.Lock()
	r.f.panes[0].AgentStatus = "blocked"
	r.f.panes[0].BlockedKind = "review"
	r.f.mu.Unlock()
	r.svc.Sweep(r.ctx)
	expectAt(t, r.svc.All(r.ctx), map[string]any{
		"leads.0.counts.needs_you": 1,
		"leads.0.counts.done":      1,
	})
	l := links(r, t)
	expectAt(t, l, map[string]any{
		"children.0.state": "needs_you",
		"children.1.state": "done",
	})
	if c0 := at(l, "children.0").(*jsonx.Object); c0.Val("ask") != nil {
		t.Fatalf("manual hook review must not expose a selectable ask, got %s", js(c0))
	}

	// A repeated sweep while still on hook review does not fire a second attention transition.
	r.f.mu.Lock()
	sentBefore := len(r.f.sent)
	r.f.mu.Unlock()
	r.svc.Sweep(r.ctx)
	r.f.mu.Lock()
	sentAfter := len(r.f.sent)
	r.f.mu.Unlock()
	if sentAfter != sentBefore {
		t.Fatalf("repeated sweep while blocked/review sent %d extra notifications, want 0", sentAfter-sentBefore)
	}

	// Explicit review dismissal transitions child 0 to idle (not done): no synthetic completion.
	r.f.mu.Lock()
	r.f.panes[0].AgentStatus = "idle"
	r.f.panes[0].BlockedKind = ""
	sentBeforeDismiss := len(r.f.sent)
	r.f.mu.Unlock()
	r.svc.Sweep(r.ctx)
	expectAt(t, r.svc.All(r.ctx), map[string]any{
		"leads.0.counts.needs_you": 0,
	})
	expectAt(t, links(r, t), map[string]any{
		"children.0.state": "idle",
		"children.1.state": "done",
	})
	r.f.mu.Lock()
	sentAfterDismiss := len(r.f.sent)
	r.f.mu.Unlock()
	for _, msg := range r.f.sent[sentBeforeDismiss:sentAfterDismiss] {
		if strings.Contains(msg.text, "finished") || strings.Contains(msg.text, "is done") {
			t.Fatalf("unexpected synthetic completion report on review dismissal: %+v", msg)
		}
	}
}
