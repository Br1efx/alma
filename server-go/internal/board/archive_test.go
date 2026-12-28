package board

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func archObj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func TestBoardArchivePersistenceAndAPI(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "boards.json")
	herdr := newFake()
	var changed []string
	svc := New(Options{
		File:    file,
		Host:    func() Host { return herdr },
		Changed: func(id string) { changed = append(changed, id) },
	})
	reg := router.New("")
	svc.Register(reg, "")

	do := func(method, target string, body string) (int, string) {
		t.Helper()
		raw := []byte(body)
		req := httptest.NewRequest(method, target, bytes.NewReader(raw))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatalf("no route %s %s", method, target)
		}
		rec := httptest.NewRecorder()
		if err := rt.Handler(rec, req, raw, false); err != nil {
			t.Fatal(err)
		}
		svc.Wait()
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}

	code, body := do("POST", "/api/boards", `{"name":"Sprint 1","workspace":"alma","parallel":2}`)
	if code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	v, _ := jsonx.Parse([]byte(body))
	bo, _ := jsonx.AsObject(v)
	bv, _ := jsonx.AsObject(bo.Val("board"))
	id := str(bv, "id")
	if bv.Has("archived") {
		t.Fatalf("new board should omit archived: %s", body)
	}

	// Non-boolean archived is rejected with 400.
	if code, body = do("PATCH", "/api/boards/"+id, `{"archived":"yes"}`); code != 400 || !strings.Contains(body, "archived is true or false") {
		t.Fatalf("bad archived: %d %s", code, body)
	}

	// Archive via PATCH /api/boards/:boardId.
	changed = nil
	code, body = do("PATCH", "/api/boards/"+id, `{"archived":true}`)
	if code != 200 || !strings.Contains(body, `"archived":true`) {
		t.Fatalf("archive: %d %s", code, body)
	}
	// List change ("") must be broadcast so switchers refresh.
	if !contains(changed, "") || !contains(changed, id) {
		t.Fatalf("changed = %v, want list + board id", changed)
	}

	// Persists across reload of boards.json.
	reloaded := New(Options{File: file, Host: func() Host { return herdr }})
	got, err := reloaded.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	gotBoard, _ := jsonx.AsObject(got.Val("board"))
	if gotBoard.Val("archived") != true {
		t.Fatalf("reloaded board archived = %v, want true", gotBoard.Val("archived"))
	}

	// Unarchive clears archived and omits it from JSON.
	code, body = do("PATCH", "/api/boards/"+id, `{"archived":false}`)
	if code != 200 || strings.Contains(body, `"archived"`) {
		t.Fatalf("unarchive: %d %s", code, body)
	}
	reloaded2 := New(Options{File: file, Host: func() Host { return herdr }})
	got2, err := reloaded2.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	gotBoard2, _ := jsonx.AsObject(got2.Val("board"))
	if gotBoard2.Has("archived") {
		t.Fatalf("unarchived reloaded board still has archived field")
	}
}

func TestBoardArchiveProjectFileSerialization(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(proj, 0o777); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "boards.json")
	svc := New(Options{File: file})
	bObj, err := svc.CreateBoard(archObj("name", "Team", "cwd", proj, "parallel", float64(0), "project", true))
	if err != nil {
		t.Fatal(err)
	}
	id := str(bObj, "id")

	// Archive writes "archived": true into .alma/boards.json.
	if _, err := svc.UpdateBoard(id, archObj("archived", true)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(ProjectFile(proj))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"archived": true`) {
		t.Fatalf("project file missing archived: true:\n%s", string(raw))
	}

	// Another Alma instance reading the project file picks up archived: true.
	peer := New(Options{
		File: filepath.Join(dir, "peer-boards.json"),
		Host: func() Host {
			h := newFake()
			h.spaces = []Workspace{{ID: "w1", Label: "repo", Folder: proj}}
			return h
		},
	})
	got, err := peer.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	bv, _ := jsonx.AsObject(got.Val("board"))
	if bv.Val("archived") != true {
		t.Fatalf("peer board archived = %v, want true", bv.Val("archived"))
	}

	// Unarchiving removes "archived" from .alma/boards.json.
	if _, err := svc.UpdateBoard(id, archObj("archived", false)); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(ProjectFile(proj))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"archived"`) {
		t.Fatalf("project file still contains archived after unarchive:\n%s", string(raw))
	}
}

func TestBoardArchiveStopsAutoRunAndResumesOnUnarchive(t *testing.T) {
	herdr := newFake()
	svc := New(Options{Host: func() Host { return herdr }})
	bObj, err := svc.CreateBoard(archObj("name", "Auto", "workspace", "alma", "parallel", float64(2)))
	if err != nil {
		t.Fatal(err)
	}
	id := str(bObj, "id")

	// Archive before adding cards: adding cards and sweeping must not auto-start anything.
	if _, err := svc.UpdateBoard(id, archObj("archived", true)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddCard(context.Background(), id, archObj("title", "Wait while archived"), From{}); err != nil {
		t.Fatal(err)
	}
	svc.AutoRun(id)
	svc.Sweep()
	svc.Wait()
	if len(herdr.started) != 0 {
		t.Fatalf("archived board started %d cards, want 0", len(herdr.started))
	}

	// Unarchive resumes auto-run and starts the pending todo card.
	if _, err := svc.UpdateBoard(id, archObj("archived", false)); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if len(herdr.started) != 1 {
		t.Fatalf("unarchived board started %d cards, want 1", len(herdr.started))
	}
}

func TestBoardArchiveStopsBackgroundIssueAndProjectSync(t *testing.T) {
	dir := t.TempDir()
	// Minimal git config so remoteOf recognises a GitHub repo.
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/acme/app.git\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	svc := New(Options{
		Now: func() time.Time { return now },
		RunCLI: func(_ context.Context, _ string, _ []string, _ string) CLIResult {
			calls.Add(1)
			return CLIResult{Code: 0, Stdout: `[]`}
		},
	})
	bObj, err := svc.CreateBoard(archObj("name", "Synced", "cwd", dir, "parallel", float64(0)))
	if err != nil {
		t.Fatal(err)
	}
	id := str(bObj, "id")

	// Attach issues & projectSync directly on an archived board and advance clock past IssueSyncTime.
	svc.lock()
	for _, b := range svc.boards {
		if b.ID == id {
			b.Archived = true
			b.Issues = &IssueSync{IssueRemote: IssueRemote{Provider: "github", Host: "github.com", Repo: "acme/app"}}
			b.ProjectSync = &ProjectLink{Provider: "github", Host: "github.com", Owner: "acme", Number: 5}
		}
	}
	svc.unlock()

	now = now.Add(10 * time.Minute)
	svc.Sweep()
	svc.Wait()
	if n := calls.Load(); n != 0 {
		t.Fatalf("archived board ran %d background sync CLI calls, want 0", n)
	}

	// Unarchiving allows the next sweep to poll again.
	if _, err := svc.UpdateBoard(id, archObj("archived", false)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Minute)
	svc.Sweep()
	svc.Wait()
	if n := calls.Load(); n == 0 {
		t.Fatalf("unarchived board ran 0 background sync CLI calls, want > 0")
	}
}
