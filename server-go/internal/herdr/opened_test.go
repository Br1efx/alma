package herdr

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// pseudoyu's report: `alma herdr new --cwd '~/Developer/alma'` on a machine
// whose only workspace was ~ opened the chat in ~. The ~ expands to this
// machine's home, a home workspace does not hold every folder under it, and
// the workspace it opens is remembered for `alma herdr close`.
func TestTaskTildeCwdOpensItsOwnWorkspace(t *testing.T) {
	old := lookupHome
	defer func() { lookupHome = old }()
	lookupHome = func() (string, bool) { return "/u", true }
	oldDir := isDir
	defer func() { isDir = oldDir }()
	isDir = func(string) bool { return true }
	f := newHub()
	v, _ := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"wh","label":"~"}],
		"tabs":[{"tab_id":"t1","workspace_id":"wh","number":1}],
		"panes":[{"pane_id":"p1","tab_id":"t1","workspace_id":"wh","agent":"claude","agent_status":"idle","cwd":"/u"}]}`))
	f.snap = v
	var created string
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		created = js(p)
		return map[string]any{"workspace": map[string]any{"workspace_id": "w7"}, "root_pane": map[string]any{"pane_id": "w7:p1"}}, nil
	}
	for _, m := range []string{"agent.start", "agent.prompt", "tab.rename"} {
		f.calls[m] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{}, nil }
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	// Without new_workspace: refuses to implicitly create a new workspace.
	refused := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"~/Developer/alma","text":"go"}`, 200)
	if created != "" || refused.Val("error") == nil {
		t.Fatalf("expected not_found refusal without new_workspace, created=%s got=%s", created, js(refused))
	}
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"~/Developer/alma","text":"go","new_workspace":true}`, 200)
	if created != `{"label":"alma","cwd":"/u/Developer/alma","focus":false}` {
		t.Fatalf("workspace.create %s (%s)", created, js(got))
	}
	if ids := s.readOpened(); js(ids) != `["w7"]` {
		t.Fatalf("opened %s", js(ids))
	}
	// Continuing a chat in a workspace the user had is never remembered.
	routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`, 200)
	if ids := s.readOpened(); js(ids) != `["w7"]` {
		t.Fatalf("opened %s", js(ids))
	}
	if strings.Contains(f.ops(), "workspace.close") {
		t.Fatal(f.ops())
	}
}

func TestMarkOpenedKeepsTheNewest(t *testing.T) {
	s := &Service{DataDir: t.TempDir()}
	for _, id := range []string{"a", "b", "a"} {
		s.markOpened(id)
	}
	if js(s.readOpened()) != `["b","a"]` {
		t.Fatal(js(s.readOpened()))
	}
	(&Service{}).markOpened("x") // no DataDir: nothing, no panic
}

// A handoff from another computer named that computer's folder; herdr's
// shell could not start in it and said only `cannot start "/bin/zsh": No
// such file or directory`. A folder that is not here is said so, and
// nothing is opened.
func TestTaskCwdThatIsNotHere(t *testing.T) {
	old := lookupHome
	defer func() { lookupHome = old }()
	home := t.TempDir()
	lookupHome = func() (string, bool) { return home, true }
	f := newHub()
	v, _ := jsonx.Parse([]byte(`{"workspaces":[],"tabs":[],"panes":[]}`))
	f.snap = v
	opened := false
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		opened = true
		return map[string]any{"workspace": map[string]any{"workspace_id": "w7"}, "root_pane": map[string]any{"pane_id": "w7:p1"}}, nil
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"/Users/someone-else/code/app/","agent":"claude","text":"go"}`, 200)
	wantJSON(t, got, `{"error":{"code":"not_found","message":"there is no folder /Users/someone-else/code/app here"}}`)
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"~/code/app","agent":"claude","text":"go"}`, 200)
	msg, _ := json.Marshal("there is no folder " + home + "/code/app here")
	wantJSON(t, got, `{"error":{"code":"not_found","message":`+string(msg)+`}}`)
	if opened {
		t.Fatal("opened a workspace for a folder that is not here")
	}
}

// A Mac handing a chat over to a Windows computer, in a folder inside WSL
// there (/home/u/app), was told there was no such folder: the Go server
// looked for it as C:\home\u\app (Discord: -。-). It is checked and opened
// as the distro's folder.
func TestTaskCwdInWsl(t *testing.T) {
	oldHost, oldDir := hostDir, isDir
	defer func() { hostDir, isDir = oldHost, oldDir }()
	const unc = `\\wsl.localhost\Ubuntu\home\u\app`
	hostDir = func(p string) string {
		if p == "/home/u/app" || p == "/home/u/app/" {
			return unc
		}
		return ""
	}
	isDir = func(p string) bool { return p == unc }
	f := newHub()
	v, _ := jsonx.Parse([]byte(`{"workspaces":[],"tabs":[],"panes":[]}`))
	f.snap = v
	var created string
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		created = js(p)
		return map[string]any{"workspace": map[string]any{"workspace_id": "w7"}, "root_pane": map[string]any{"pane_id": "w7:p1"}}, nil
	}
	for _, m := range []string{"agent.start", "agent.prompt", "tab.rename"} {
		f.calls[m] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{}, nil }
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	refused := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"/home/u/app/","agent":"pi","text":"go"}`, 200)
	if created != "" || refused.Val("error") == nil {
		t.Fatalf("expected refusal without new_workspace, created=%s got=%s", created, js(refused))
	}
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"/home/u/app/","agent":"pi","text":"go","new_workspace":true}`, 200)
	u, _ := json.Marshal(unc)
	if want := `{"label":"app","cwd":` + string(u) + `,"focus":false}`; created != want {
		t.Fatalf("workspace.create %s (%s)", created, js(got))
	}
}

// Handing off a chat in an SSH remote workspace (and its remote worktree) must
// not reject the remote cwd against this computer's filesystem or rewrite it
// through local ~ / WSL path helpers (GitHub: #1371, @sourceag).
func TestTaskRemoteMachineWorkspace(t *testing.T) {
	oldHome, oldHost, oldDir := lookupHome, hostDir, isDir
	defer func() {
		lookupHome, hostDir, isDir = oldHome, oldHost, oldDir
	}()
	lookupHome = func() (string, bool) { return "/Users/mac", true }
	hostDir = func(p string) string {
		// Simulate a Windows host where WSL path probing would rewrite POSIX paths.
		if strings.HasPrefix(p, "/") {
			return `\\wsl.localhost\Ubuntu` + strings.ReplaceAll(p, "/", `\`)
		}
		return ""
	}
	isDir = func(string) bool { return false }

	snap := `{
		"workspaces": [
			{"workspace_id": "hc:local1", "label": "local-proj", "folder": "/home/dev/project"},
			{"workspace_id": "hc:sp1", "label": "project", "folder": "/data2/xxx/project", "machine": "box"},
			{"workspace_id": "hc:remote-same", "label": "remote-proj", "folder": "/home/dev/project", "machine": "box"}
		],
		"tabs": [
			{"tab_id": "hc:tb1", "workspace_id": "hc:local1", "number": 1},
			{"tab_id": "hc:tb2", "workspace_id": "hc:sp1", "number": 1},
			{"tab_id": "hc:tb3", "workspace_id": "hc:sp1", "number": 2},
			{"tab_id": "hc:tb4", "workspace_id": "hc:remote-same", "number": 1}
		],
		"panes": [
			{"pane_id": "hc:t0", "tab_id": "hc:tb1", "workspace_id": "hc:local1", "agent": "claude", "agent_status": "idle", "cwd": "/home/dev/project"},
			{"pane_id": "hc:box/t1", "tab_id": "hc:tb2", "workspace_id": "hc:sp1", "agent": "agy", "agent_status": "idle", "cwd": "/data2/xxx/alma/worktrees/project/xxx"},
			{"pane_id": "hc:box/t2", "tab_id": "hc:tb3", "workspace_id": "hc:sp1", "agent": "agy", "agent_status": "idle", "cwd": "/data2/custom-wt/feat-a"},
			{"pane_id": "hc:box/t3", "tab_id": "hc:tb4", "workspace_id": "hc:remote-same", "agent": "agy", "agent_status": "idle", "cwd": "/home/dev/project"}
		]
	}`
	_, reg, _, tabCreates, wsCreates := setupPlanBHub(t, snap)

	// 1. Remote managed worktree handoff with caller_workspace folds into hc:sp1
	// and forwards the remote POSIX cwd untouched.
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/data2/xxx/alma/worktrees/project/xxx","caller_workspace":"hc:sp1","agent":"codex","text":"handoff"}`, 200)
	if got.Val("error") != nil {
		t.Fatalf("remote worktree handoff failed: %s", js(got))
	}
	if len(*wsCreates) != 0 || len(*tabCreates) != 1 {
		t.Fatalf("expected 1 tab.create and 0 workspace.create, got tabs=%v ws=%v", *tabCreates, *wsCreates)
	}
	if want := `{"workspace_id":"hc:sp1","focus":false,"cwd":"/data2/xxx/alma/worktrees/project/xxx"}`; (*tabCreates)[0] != want {
		t.Fatalf("tab.create[0] = %s, want %s", (*tabCreates)[0], want)
	}

	// 2. Remote custom worktree outside /alma/worktrees/ folds into hc:sp1 via
	// matching remote pane cwd (both with and without caller_workspace).
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/data2/custom-wt/feat-a","caller_workspace":"hc:sp1","agent":"claude","text":"handoff"}`, 200)
	if got.Val("error") != nil {
		t.Fatalf("remote custom worktree with caller_workspace failed: %s", js(got))
	}
	if want := `{"workspace_id":"hc:sp1","focus":false,"cwd":"/data2/custom-wt/feat-a"}`; (*tabCreates)[1] != want {
		t.Fatalf("tab.create[1] = %s, want %s", (*tabCreates)[1], want)
	}
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/data2/custom-wt/feat-a","agent":"claude","text":"direct"}`, 200)
	if got.Val("error") != nil {
		t.Fatalf("remote custom worktree direct match failed: %s", js(got))
	}
	if want := `{"workspace_id":"hc:sp1","focus":false,"cwd":"/data2/custom-wt/feat-a"}`; (*tabCreates)[2] != want {
		t.Fatalf("tab.create[2] = %s, want %s", (*tabCreates)[2], want)
	}

	// 3. Explicit remote workspace keeps ~/ paths unexpanded for remote resolution.
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"workspace":"hc:sp1","cwd":"~/repo","agent":"claude","text":"go"}`, 200)
	if got.Val("error") != nil {
		t.Fatalf("explicit remote workspace with ~ cwd failed: %s", js(got))
	}
	if want := `{"workspace_id":"hc:sp1","focus":false,"cwd":"~/repo"}`; (*tabCreates)[3] != want {
		t.Fatalf("tab.create[3] = %s, want %s", (*tabCreates)[3], want)
	}

	// 4. Direct match under remote workspace folder skips local isDir.
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/data2/xxx/project/sub","agent":"claude","text":"go"}`, 200)
	if got.Val("error") != nil {
		t.Fatalf("remote workspace subdir failed: %s", js(got))
	}
	if want := `{"workspace_id":"hc:sp1","focus":false,"cwd":"/data2/xxx/project/sub"}`; (*tabCreates)[4] != want {
		t.Fatalf("tab.create[4] = %s, want %s", (*tabCreates)[4], want)
	}

	// 5. Same path open locally and remotely stays on caller's remote workspace.
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/home/dev/project","caller_workspace":"hc:remote-same","agent":"codex","text":"handoff"}`, 200)
	if got.Val("error") != nil {
		t.Fatalf("same-path remote handoff failed: %s", js(got))
	}
	if want := `{"workspace_id":"hc:remote-same","focus":false,"cwd":"/home/dev/project"}`; (*tabCreates)[5] != want {
		t.Fatalf("tab.create[5] = %s, want %s", (*tabCreates)[5], want)
	}

	// 6. Missing local folders are still rejected, even when targeting a local workspace.
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"workspace":"hc:local1","cwd":"/Users/mac/does-not-exist","agent":"claude","text":"go"}`, 200)
	wantJSON(t, got, `{"error":{"code":"not_found","message":"there is no folder /Users/mac/does-not-exist here"}}`)
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/data2/does-not-exist","agent":"claude","text":"go"}`, 200)
	wantJSON(t, got, `{"error":{"code":"not_found","message":"there is no folder /data2/does-not-exist here"}}`)
	if len(*wsCreates) != 0 || len(*tabCreates) != 6 {
		t.Fatalf("missing local folders must not open tabs/workspaces: tabs=%v ws=%v", *tabCreates, *wsCreates)
	}
}
