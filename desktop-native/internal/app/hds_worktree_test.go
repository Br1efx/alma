package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type wtDialogFake struct {
	mu      sync.Mutex
	creates []map[string]any
	failErr map[string]any
}

func (f *wtDialogFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /api/herdr/worktrees":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"worktrees": []map[string]any{
				{"path": "/Users/me/code/alma", "branch": "main", "main": true, "here": true, "workspace": "w1"},
			},
		})
	case "POST /api/herdr/rpc":
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Method == "workspace.create" {
			f.creates = append(f.creates, body.Params)
			if f.failErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": f.failErr})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{
					"workspace": map[string]any{"workspace_id": "w9"},
					"root_pane": map[string]any{"pane_id": ""},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{}})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}
}

func TestHdsWorktreeDialogCustomAndRandomBranch(t *testing.T) {
	fake := &wtDialogFake{}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	a := New()
	t.Cleanup(a.Close)
	updates := make(chan func(), 64)
	a.post = func(fn func()) { updates <- fn }
	reg := herdr.NewRegistry(srv.URL, nil, nil)
	reg.Refresh()
	t.Cleanup(reg.Close)
	a.hds.reg, a.hds.watched = reg, map[string]bool{}

	ws := herdr.Workspace{ID: "w1", Label: "alma", Folder: "/Users/me/code/alma", GitRepo: true}
	p := theme.Light()
	selOf := func() hdsSel {
		sel := a.hdsSelected()
		sel.State.Snapshot = herdr.Snapshot{Workspaces: []herdr.Workspace{ws}}
		return sel
	}
	tt := ui.NewTester(func(c *ui.Context) {
		a.hdsWorktreeDialog(c, p, selOf())
	}, 640, 520)

	drain := func() {
		for {
			select {
			case fn := <-updates:
				fn()
			default:
				tt.Frame()
				return
			}
		}
	}
	wait := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			drain()
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s (err=%q, open=%v)", desc, a.hds.worktree.err, a.hds.worktree.open)
	}

	// 1. Blank branch name preserves default random-branch behavior (no "branch" field sent).
	a.hdsOpenWorktree(ws)
	wait("worktree list", func() bool { return len(a.hds.worktree.list) == 1 })
	a.hds.worktree.base = "develop"
	a.hds.worktree.branch = "   "
	tt.Frame()
	if err := tt.Click("New worktree"); err != nil {
		t.Fatalf("click New worktree: %v; texts: %s", err, strings.Join(tt.Texts(), " | "))
	}
	wait("random worktree created", func() bool { return !a.hds.worktree.open && a.hds.worktree.opening == "" })
	fake.mu.Lock()
	if len(fake.creates) != 1 {
		t.Fatalf("creates = %d, want 1", len(fake.creates))
	}
	wt1, _ := fake.creates[0]["worktree"].(map[string]any)
	fake.mu.Unlock()
	if wt1["name"] != "branch" || wt1["base"] != "develop" {
		t.Fatalf("random create worktree = %v", wt1)
	}
	if _, has := wt1["branch"]; has {
		t.Fatalf("blank branch must omit worktree.branch, got %v", wt1)
	}

	// 2. Filling a custom branch name sends worktree.branch trimmed.
	a.hdsOpenWorktree(ws)
	wait("worktree list 2", func() bool { return len(a.hds.worktree.list) == 1 })
	if a.hds.worktree.branch != "" {
		t.Fatalf("reopened dialog kept previous branch %q", a.hds.worktree.branch)
	}
	a.hds.worktree.branch = "  feat/custom-name  "
	tt.Frame()
	if err := tt.Click("New worktree"); err != nil {
		t.Fatalf("click New worktree: %v", err)
	}
	wait("custom worktree created", func() bool { return !a.hds.worktree.open && a.hds.worktree.opening == "" })
	fake.mu.Lock()
	if len(fake.creates) != 2 {
		t.Fatalf("creates = %d, want 2", len(fake.creates))
	}
	wt2, _ := fake.creates[1]["worktree"].(map[string]any)
	fake.mu.Unlock()
	if wt2["name"] != "branch" || wt2["branch"] != "feat/custom-name" || wt2["base"] != nil {
		t.Fatalf("custom create worktree = %v", wt2)
	}

	// 3. Invalid branch name shows a user-friendly error immediately without sending RPC.
	a.hdsOpenWorktree(ws)
	wait("worktree list 3", func() bool { return len(a.hds.worktree.list) == 1 })
	for _, bad := range []string{"bad branch", "-flag", "feat/", "a..b", "HEAD"} {
		a.hds.worktree.branch = bad
		a.hds.worktree.err = ""
		a.hdsGoWorktree(selOf(), nil)
		if a.hds.worktree.err == "" || !strings.Contains(a.hds.worktree.err, bad) {
			t.Errorf("invalid branch %q: err = %q", bad, a.hds.worktree.err)
		}
		if !a.hds.worktree.open || a.hds.worktree.opening != "" {
			t.Errorf("invalid branch %q changed open=%v opening=%q", bad, a.hds.worktree.open, a.hds.worktree.opening)
		}
	}
	fake.mu.Lock()
	if len(fake.creates) != 2 {
		t.Fatalf("invalid branches sent %d extra RPCs", len(fake.creates)-2)
	}
	fake.mu.Unlock()

	// 4. Duplicate branch error from backend keeps dialog open with readable error and input intact.
	fake.mu.Lock()
	fake.failErr = map[string]any{"code": "branch_exists", "message": "A branch named “main” already exists."}
	fake.mu.Unlock()
	a.hds.worktree.branch = "main"
	a.hds.worktree.err = ""
	a.hdsGoWorktree(selOf(), nil)
	wait("duplicate branch error", func() bool { return a.hds.worktree.opening == "" && a.hds.worktree.err != "" })
	if !a.hds.worktree.open {
		t.Fatalf("dialog closed on duplicate branch error")
	}
	if a.hds.worktree.branch != "main" {
		t.Fatalf("typed branch cleared on error: %q", a.hds.worktree.branch)
	}
	if !strings.Contains(a.hds.worktree.err, "main") {
		t.Fatalf("duplicate branch err = %q, want branch name", a.hds.worktree.err)
	}
}
