package personal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type switchingModelHost struct {
	*fakeHost
	selected string
}

func (h *switchingModelHost) ThreadModel(context.Context, string) string { return h.selected }
func (h *switchingModelHost) DefaultModel(context.Context) string        { return h.selected }

func TestDecideApprovalUsesOriginatingModel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"settings":{"threadId":"main","permissions":{"send":"ask"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	base := &fakeHost{threads: map[string]bool{"main": true}}
	h := &switchingModelHost{fakeHost: base, selected: "prov:model-a"}
	a := New(dir, h)
	a.now = func() time.Time { return fixedNow }
	a.sleep = func(time.Duration) {}

	ctx := context.Background()
	run, err := a.Dispatch(ctx, DispatchInput{Task: "Send update"})
	if err != nil {
		t.Fatal(err)
	}
	th := sv(run, "threadId")
	waitFor(t, base, func() bool { return len(base.turns) == 1 })

	// Model A triggers a gated action that waits for approval.
	in := jsonx.NewObject()
	in.Set("command", `alma telegram send 1 "hi"`)
	msg := a.Gate(WithGateModel(ctx, "prov:model-a"), "Bash", in, th, "dispatch")
	if msg == "" {
		t.Fatal("expected call to be held for approval")
	}
	pending := a.PendingApprovals()
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending approval, got %d", len(pending))
	}
	apObj, _ := jsonx.AsObject(pending[0])
	apID := sv(apObj, "id")
	if got := sv(apObj, "model"); got != "prov:model-a" {
		t.Fatalf("approval model = %q, want prov:model-a", got)
	}

	// While approval is pending, user switches thread's selected model to Model C.
	h.selected = "prov:model-c"

	if _, err := a.DecideApproval(ctx, apID, true); err != nil {
		t.Fatalf("DecideApproval: %v", err)
	}
	base.mu.Lock()
	last := base.turns[len(base.turns)-1]
	base.mu.Unlock()
	// fakeHost formats turns as "<threadId>|<model>|<source>|...".
	wantPrefix := th + "|prov:model-a|dispatch|"
	if !strings.HasPrefix(last, wantPrefix) {
		t.Fatalf("resumed turn = %q, want prefix %q", last, wantPrefix)
	}
}
