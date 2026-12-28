package workspaces

import (
	"database/sql"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// createDirLink creates a directory junction on Windows (mklink /J, which needs
// no admin privilege) or a directory symlink elsewhere. Skips the test if the
// environment refuses link creation.
func createDirLink(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/d", "/c", "mklink", "/J", link, target).CombinedOutput()
		if err != nil {
			t.Skipf("mklink /J unsupported in this environment: %v (%s)", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("os.Symlink unsupported in this environment: %v", err)
	}
}

func findTreeNode(nodes []any, name string) *jsonx.Object {
	for _, n := range nodes {
		o, ok := jsonx.AsObject(n)
		if ok && o.Val("name") == name {
			return o
		}
	}
	return nil
}

func childNodes(t *testing.T, dir *jsonx.Object) []any {
	t.Helper()
	if dir == nil {
		t.Fatal("directory node is nil")
	}
	ch, ok := dir.Val("children").([]any)
	if !ok {
		t.Fatalf("node %q missing children array: %s", dir.Val("name"), jsonx.MarshalString(dir))
	}
	return ch
}

func TestBuildTreeFollowsLinkedDirectories(t *testing.T) {
	base := t.TempDir()
	container := filepath.Join(base, "container")
	repoA := filepath.Join(base, "repos", "repo-a")
	repoB := filepath.Join(base, "repos", "repo-b")

	for _, d := range []string{
		filepath.Join(container, "local"),
		filepath.Join(repoA, "src"),
		filepath.Join(repoB, ".git"),
		filepath.Join(repoB, "node_modules", "pkg"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for p, content := range map[string]string{
		filepath.Join(container, "mount.sh"):                    "#!/bin/sh\n",
		filepath.Join(container, "local", "note.txt"):           "local note",
		filepath.Join(repoA, "README.md"):                       "# Repo A",
		filepath.Join(repoA, "src", "main.go"):                  "package main\n",
		filepath.Join(repoB, "app.ts"):                          "export const ok = true;\n",
		filepath.Join(repoB, ".git", "HEAD"):                    "ref: refs/heads/main\n",
		filepath.Join(repoB, "node_modules", "pkg", "index.js"): "module.exports = {};\n",
	} {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	createDirLink(t, filepath.Join(container, "repo-a"), repoA)
	createDirLink(t, filepath.Join(container, "repo-b"), repoB)

	nodes, ok := buildTree(container, false, treeMaxEntries)
	if !ok {
		t.Fatal("buildTree returned ok=false")
	}

	// Directories sort before files: local, repo-a, repo-b, mount.sh.
	if len(nodes) != 4 {
		t.Fatalf("top-level count = %d, want 4: %s", len(nodes), jsonx.MarshalString(nodes))
	}
	wantOrder := []struct {
		name string
		typ  string
	}{
		{"local", "directory"},
		{"repo-a", "directory"},
		{"repo-b", "directory"},
		{"mount.sh", "file"},
	}
	for i, w := range wantOrder {
		o, _ := jsonx.AsObject(nodes[i])
		if o.Val("name") != w.name || o.Val("type") != w.typ || o.Val("path") != w.name {
			t.Fatalf("node[%d] = %s, want name=%q type=%q", i, jsonx.MarshalString(o), w.name, w.typ)
		}
	}

	// Normal directory and file behavior unchanged.
	localNode := findTreeNode(nodes, "local")
	localNote := findTreeNode(childNodes(t, localNode), "note.txt")
	if localNote == nil || localNote.Val("path") != "local/note.txt" || localNote.Val("size") != int64(len("local note")) {
		t.Fatalf("local/note.txt = %s", jsonx.MarshalString(localNote))
	}
	mountNode := findTreeNode(nodes, "mount.sh")
	if mountNode.Val("size") != int64(len("#!/bin/sh\n")) || mountNode.Val("modifiedAt") == nil {
		t.Fatalf("mount.sh metadata missing: %s", jsonx.MarshalString(mountNode))
	}

	// Linked directory repo-a is listed and recursed into.
	repoANode := findTreeNode(nodes, "repo-a")
	repoAChildren := childNodes(t, repoANode)
	srcNode := findTreeNode(repoAChildren, "src")
	if srcNode == nil || srcNode.Val("path") != "repo-a/src" || srcNode.Val("type") != "directory" {
		t.Fatalf("repo-a/src = %s", jsonx.MarshalString(srcNode))
	}
	mainGo := findTreeNode(childNodes(t, srcNode), "main.go")
	if mainGo == nil || mainGo.Val("path") != "repo-a/src/main.go" || mainGo.Val("type") != "file" {
		t.Fatalf("repo-a/src/main.go = %s", jsonx.MarshalString(mainGo))
	}
	readme := findTreeNode(repoAChildren, "README.md")
	if readme == nil || readme.Val("path") != "repo-a/README.md" {
		t.Fatalf("repo-a/README.md = %s", jsonx.MarshalString(readme))
	}

	// Ignored dirs (.git, node_modules) inside linked directories are still skipped.
	repoBNode := findTreeNode(nodes, "repo-b")
	repoBChildren := childNodes(t, repoBNode)
	if len(repoBChildren) != 1 || findTreeNode(repoBChildren, "app.ts") == nil {
		t.Fatalf("repo-b children = %s, want only app.ts", jsonx.MarshalString(repoBChildren))
	}

	// TreeAt drills directly into a linked directory.
	subNodes, err := buildTreeAt(container, "repo-a", false, treeMaxEntries, 1)
	if err != nil {
		t.Fatalf("buildTreeAt(repo-a): %v", err)
	}
	if len(subNodes) != 2 || findTreeNode(subNodes, "src") == nil || findTreeNode(subNodes, "README.md") == nil {
		t.Fatalf("buildTreeAt(repo-a) = %s", jsonx.MarshalString(subNodes))
	}

	// GET /api/workspaces/:id/files returns linked directories and their nested files.
	db := turnProjectDB(t)
	_, err = db.Exec(`INSERT INTO workspaces (id, path, name, is_temporary, show_in_list, is_session, is_worktree, auto_worktree, created_at, updated_at) VALUES ('w1', ?, 'container', 0, 1, 0, 0, 0, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, container)
	if err != nil {
		t.Fatal(err)
	}
	reg := router.New("")
	(&Service{DB: func() *sql.DB { return db }}).Register(reg)
	resp := routetest.Obj(t, reg, http.MethodGet, "/api/workspaces/w1/files?refresh=true", "", 200)
	apiFiles, _ := resp.Val("files").([]any)
	if findTreeNode(apiFiles, "repo-a") == nil || findTreeNode(apiFiles, "repo-b") == nil {
		t.Fatalf("GET /api/workspaces/w1/files missing linked dirs: %s", jsonx.MarshalString(resp))
	}
}

func TestBuildTreeLinkedDirectoryCycles(t *testing.T) {
	t.Run("self-loop", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "root.txt"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, filepath.Join(root, "loop"), root)

		nodes, ok := buildTree(root, false, treeMaxEntries)
		if !ok {
			t.Fatal("buildTree returned ok=false")
		}
		loopNode := findTreeNode(nodes, "loop")
		if loopNode == nil || loopNode.Val("type") != "directory" {
			t.Fatalf("loop node missing: %s", jsonx.MarshalString(nodes))
		}
		if ch := childNodes(t, loopNode); len(ch) != 0 {
			t.Fatalf("self-loop should not recurse, got children: %s", jsonx.MarshalString(ch))
		}
		if findTreeNode(nodes, "root.txt") == nil {
			t.Fatalf("root.txt missing: %s", jsonx.MarshalString(nodes))
		}
	})

	t.Run("ancestor-loop", func(t *testing.T) {
		root := t.TempDir()
		sub := filepath.Join(root, "sub")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "item.txt"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, filepath.Join(sub, "back-root"), root)
		createDirLink(t, filepath.Join(sub, "back-sub"), sub)

		nodes, ok := buildTree(root, false, treeMaxEntries)
		if !ok {
			t.Fatal("buildTree returned ok=false")
		}
		subNode := findTreeNode(nodes, "sub")
		subCh := childNodes(t, subNode)
		if findTreeNode(subCh, "item.txt") == nil {
			t.Fatalf("sub/item.txt missing: %s", jsonx.MarshalString(subCh))
		}
		for _, name := range []string{"back-root", "back-sub"} {
			n := findTreeNode(subCh, name)
			if n == nil || len(childNodes(t, n)) != 0 {
				t.Fatalf("%s should not recurse: %s", name, jsonx.MarshalString(n))
			}
		}
	})

	t.Run("mutual-loop", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "ws")
		dirA := filepath.Join(base, "dirA")
		dirB := filepath.Join(base, "dirB")
		for _, d := range []string{root, dirA, dirB} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dirA, "a.txt"), []byte("a"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dirB, "b.txt"), []byte("b"), 0o644); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, filepath.Join(root, "a"), dirA)
		createDirLink(t, filepath.Join(dirA, "to-b"), dirB)
		createDirLink(t, filepath.Join(dirB, "to-a"), dirA)

		nodes, ok := buildTree(root, false, treeMaxEntries)
		if !ok {
			t.Fatal("buildTree returned ok=false")
		}
		aNode := findTreeNode(nodes, "a")
		aCh := childNodes(t, aNode)
		if findTreeNode(aCh, "a.txt") == nil {
			t.Fatalf("a/a.txt missing: %s", jsonx.MarshalString(aCh))
		}
		toB := findTreeNode(aCh, "to-b")
		toBCh := childNodes(t, toB)
		if findTreeNode(toBCh, "b.txt") == nil {
			t.Fatalf("a/to-b/b.txt missing: %s", jsonx.MarshalString(toBCh))
		}
		toA := findTreeNode(toBCh, "to-a")
		if toA == nil || len(childNodes(t, toA)) != 0 {
			t.Fatalf("a/to-b/to-a should break cycle with empty children: %s", jsonx.MarshalString(toA))
		}
	})

	t.Run("parent-of-target-loop", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "ws")
		parent := filepath.Join(base, "parent")
		child := filepath.Join(parent, "child")
		for _, d := range []string{root, child} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(child, "leaf.txt"), []byte("leaf"), 0o644); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, filepath.Join(root, "link"), child)
		createDirLink(t, filepath.Join(child, "up"), parent)

		nodes, ok := buildTree(root, false, treeMaxEntries)
		if !ok {
			t.Fatal("buildTree returned ok=false")
		}
		linkNode := findTreeNode(nodes, "link")
		linkCh := childNodes(t, linkNode)
		if findTreeNode(linkCh, "leaf.txt") == nil {
			t.Fatalf("link/leaf.txt missing: %s", jsonx.MarshalString(linkCh))
		}
		upNode := findTreeNode(linkCh, "up")
		upCh := childNodes(t, upNode)
		reenteredChild := findTreeNode(upCh, "child")
		if reenteredChild == nil || len(childNodes(t, reenteredChild)) != 0 {
			t.Fatalf("link/up/child should stop cycle on non-link re-entry: %s", jsonx.MarshalString(reenteredChild))
		}
	})
}

func TestBuildTreeBrokenLinkSkipped(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	gone := filepath.Join(base, "gone")
	for _, d := range []string{root, gone} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	createDirLink(t, filepath.Join(root, "broken"), gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	nodes, ok := buildTree(root, false, treeMaxEntries)
	if !ok {
		t.Fatal("buildTree returned ok=false")
	}
	if len(nodes) != 1 || findTreeNode(nodes, "keep.txt") == nil {
		t.Fatalf("expected only keep.txt after skipping broken link, got: %s", jsonx.MarshalString(nodes))
	}
}
