package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNestWorktrees(t *testing.T) {
	w := func(id, folder, of string) Workspace { return Workspace{ID: id, Folder: folder, WorktreeOf: of} }
	order := func(in []Workspace, apart func(Workspace) bool) string {
		var out []string
		for _, x := range NestWorktrees(in, apart) {
			if x.Nested {
				x.ID = ">" + x.ID
			}
			out = append(out, x.ID)
		}
		return strings.Join(out, " ")
	}
	// The worktrees follow their own, in their order; the group stands
	// where its first one stood. One whose repository isn't open stays.
	in := []Workspace{w("fix", "/wt/fix", "/code/alma"), w("docs", "/code/docs", ""), w("alma", "/code/alma/", ""),
		w("lost", "/wt/lost", "/code/gone"), w("feat", "/wt/feat", "/code/alma")}
	if got := order(in, nil); got != "alma >fix >feat docs lost" {
		t.Error(got)
	}
	// A pinned one keeps its place, and so does a pinned repository's.
	if got := order(in, func(x Workspace) bool { return x.ID == "fix" }); got != "fix docs alma >feat lost" {
		t.Error(got)
	}
	if got := order(in, func(x Workspace) bool { return x.ID == "alma" }); got != "fix docs alma lost feat" {
		t.Error(got)
	}
	// The same path on another machine is another repository.
	far := w("far", "/wt/far", "/code/alma")
	far.Machine = "box"
	if got := order([]Workspace{far, w("alma", "/code/alma", "")}, nil); got != "far alma" {
		t.Error(got)
	}
	// Windows spells a folder either way.
	if got := order([]Workspace{w("wt", `C:\wt\x`, "C:/code/alma"), w("alma", `c:\code\alma`, "")}, nil); got != "alma >wt" {
		t.Error(got)
	}
}

func TestValidWorktreeBranch(t *testing.T) {
	for _, ok := range []string{"fix-login", "feat/custom-branch", "release/v1.2", "user@home", "it's-fine", "修复/登录"} {
		if !ValidWorktreeBranch(ok) {
			t.Errorf("ValidWorktreeBranch(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "@", "HEAD", "-x", "a b", "a..b", "a@{0}", "/a", "a/", "a//b", ".a", "a/.b", "a.", "a.lock", "a.lock/b", "a~1", "a^2", "a:b", "a?", "a*", "a[0]", `a\b`} {
		if ValidWorktreeBranch(bad) {
			t.Errorf("ValidWorktreeBranch(%q) = true, want false", bad)
		}
	}
}

func TestNewWorktreeWorkspaceBranchParam(t *testing.T) {
	var got []map[string]any
	var respErr map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body.Params)
		w.Header().Set("Content-Type", "application/json")
		if respErr != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": respErr})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"root_pane": map[string]any{"pane_id": ""}}})
	}))
	defer srv.Close()

	st := NewStore(&Backend{Base: srv.URL, HTTP: srv.Client()})
	if _, err := st.NewWorktreeWorkspace(context.Background(), "/repo", "main", "feat/login"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.NewWorktreeWorkspace(context.Background(), "/repo", "", "  "); err != nil {
		t.Fatal(err)
	}
	respErr = map[string]any{"code": "branch_exists", "message": "A branch named “feat/login” already exists."}
	_, err := st.NewWorktreeWorkspace(context.Background(), "/repo", "", "feat/login")
	var refused *WorktreeRefused
	if !errors.As(err, &refused) || refused.Code != "branch_exists" {
		t.Fatalf("duplicate branch err = %T %v, want WorktreeRefused(branch_exists)", err, err)
	}
	if len(got) != 3 {
		t.Fatalf("calls = %d", len(got))
	}
	if wt := got[0]["worktree"].(map[string]any); wt["branch"] != "feat/login" || wt["base"] != "main" || wt["name"] != "branch" {
		t.Fatalf("custom call: %v", wt)
	}
	if wt := got[1]["worktree"].(map[string]any); wt["base"] != nil || wt["name"] != "branch" {
		t.Fatalf("random call: %v", wt)
	} else if _, has := wt["branch"]; has {
		t.Fatalf("blank branch must not send branch key: %v", wt)
	}
}
