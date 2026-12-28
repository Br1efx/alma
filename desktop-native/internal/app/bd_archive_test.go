package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestBdPartitionAndSelectionIgnoreArchived(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	boards := []bdBoard{
		{ID: "b_old", Name: "Old Sprint", Workspace: "alma", Archived: true},
		{ID: "b_act", Name: "Current Sprint", Workspace: "alma"},
		{ID: "b_old2", Name: "Legacy", Cwd: "/code/site", Archived: true},
	}

	active, archived := bdPartitionBoards(boards)
	if len(active) != 1 || active[0].ID != "b_act" {
		t.Fatalf("active = %+v, want [b_act]", active)
	}
	if len(archived) != 2 || archived[0].ID != "b_old" || archived[1].ID != "b_old2" {
		t.Fatalf("archived = %+v, want [b_old, b_old2]", archived)
	}

	// bdBoardHere picks active board, never an archived one.
	if got := bdBoardHere(boards, bdHereAt{ws: "alma"}); got != "b_act" {
		t.Fatalf("bdBoardHere(alma) = %q, want b_act", got)
	}
	if got := bdBoardHere(boards, bdHereAt{cwd: "/code/site"}); got != "" {
		t.Fatalf("bdBoardHere(archived only site) = %q, want empty", got)
	}

	// bdDockPick ignores an archived remembered board and falls back to active.
	if got := bdDockPick(boards, "b_old", bdHereAt{ws: "alma"}); got != "b_act" {
		t.Fatalf("bdDockPick(remembered archived) = %q, want b_act", got)
	}
	if got := bdDockPick(boards, "b_old2", bdHereAt{cwd: "/code/site"}); got != "" {
		t.Fatalf("bdDockPick(archived only) = %q, want empty", got)
	}

	// bdPickBoardOf picks the first active board even if an archived board comes first.
	a := New()
	defer a.cancel()
	st := &bdState{host: herdr.LocalHostID, boards: boards, prefRead: true}
	a.bdPickBoardOf(st)
	if st.boardID != "b_act" {
		t.Fatalf("bdPickBoardOf picked %q, want b_act", st.boardID)
	}

	// When every board is archived, bdPickBoardOf still falls back to the first archived board.
	stAllArch := &bdState{host: herdr.LocalHostID, boards: []bdBoard{boards[0], boards[2]}, prefRead: true}
	a.bdPickBoardOf(stAllArch)
	if stAllArch.boardID != "b_old" {
		t.Fatalf("bdPickBoardOf(all archived) picked %q, want b_old", stAllArch.boardID)
	}
}

func TestBdSetArchivedSwitchesToActiveAndRestores(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	var mu sync.Mutex
	store := map[string]*bdBoard{
		"b1": {ID: "b1", Name: "Sprint 1", Parallel: 5},
		"b2": {ID: "b2", Name: "Sprint 2", Parallel: 5},
	}
	var patches []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/boards":
			_ = json.NewEncoder(w).Encode(map[string]any{"boards": []bdBoard{*store["b1"], *store["b2"]}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/boards/b1":
			_ = json.NewEncoder(w).Encode(map[string]any{"board": *store["b1"], "cards": []bdCard{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/boards/b2":
			_ = json.NewEncoder(w).Encode(map[string]any{"board": *store["b2"], "cards": []bdCard{}})
		case r.Method == http.MethodPatch && (r.URL.Path == "/api/boards/b1" || r.URL.Path == "/api/boards/b2"):
			id := r.URL.Path[len("/api/boards/"):]
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			patches = append(patches, body)
			if v, ok := body["archived"].(bool); ok {
				store[id].Archived = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"board": *store[id]})
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"not found"}}`))
		}
	}))
	defer srv.Close()

	ch := make(chan func(), 64)
	a := New()
	defer a.cancel()
	a.post = func(fn func()) { ch <- fn }
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case fn := <-ch:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}

	st := &bdState{
		host:     herdr.LocalHostID,
		be:       &herdr.Backend{HostID: herdr.LocalHostID, Base: srv.URL, HTTP: srv.Client()},
		probed:   true,
		avail:    true,
		prefRead: true,
		boards:   []bdBoard{*store["b1"], *store["b2"]},
		boardID:  "b1",
		settings: true,
	}

	// Archive currently shown board from Board Settings: closes settings and switches to b2.
	a.bdSetArchived(st, "b1", true, true)
	until("archive b1", func() bool { return !st.archiving && !st.settings && st.boardID == "b2" && !st.probing })
	if !st.boards[0].Archived {
		t.Fatalf("expected b1 to be archived, got %+v", st.boards[0])
	}

	// Unarchive b1 from switcher one-click button (fromSettings=false).
	a.bdSetArchived(st, "b1", false, false)
	until("unarchive b1", func() bool { return !st.archiving && !st.boards[0].Archived && !st.probing })

	mu.Lock()
	defer mu.Unlock()
	if len(patches) != 2 || patches[0]["archived"] != true || patches[1]["archived"] != false {
		t.Fatalf("patches = %+v, want [{archived:true} {archived:false}]", patches)
	}
}
