package app

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestBdPlaceItems(t *testing.T) {
	snap := herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "w1", Label: "alma"}, {ID: "w2", Label: "site"}, {ID: "w3", Label: "alma"}},
		Panes:      []herdr.Pane{{Cwd: "/u/code/alma"}, {Cwd: "/u/code/alma"}, {Cwd: "/u/code/site"}},
	}
	vals := func(items []tcSelItem) (out []string) {
		for _, it := range items {
			if it.header {
				out = append(out, "#"+it.label)
			} else {
				out = append(out, it.value)
			}
		}
		return out
	}
	eq := func(got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %q, want %q", got, want)
			}
		}
	}
	// A board: workspaces (deduped), then folders, busiest first.
	eq(vals(bdPlaceItems(snap, "", false, nil)), []string{"#Workspaces", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site"})
	// A card starts with the board's place.
	eq(vals(bdPlaceItems(snap, "site", true, nil)), []string{"", "#Workspaces", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site"})
	// A value set elsewhere stays listed in its group.
	eq(vals(bdPlaceItems(snap, "gone", false, nil)), []string{"#Workspaces", "gone", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site"})
	eq(vals(bdPlaceItems(snap, "~/x", false, nil)), []string{"#Workspaces", "alma", "site", "#Folders", "~/x", "/u/code/alma", "/u/code/site"})
	// No herdr: only what is set.
	eq(vals(bdPlaceItems(herdr.Snapshot{}, "", false, nil)), nil)
	// Alma's projects follow herdr's folders, once each.
	eq(vals(bdPlaceItems(snap, "", false, []string{"/u/code/site", "/u/p"})), []string{"#Workspaces", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site", "/u/p"})
	eq(vals(bdPlaceItems(herdr.Snapshot{}, "", false, []string{"/u/p"})), []string{"#Folders", "/u/p"})
}

// TestBdBoardHere: the Boards entry shows the board of the project the
// person is in, by workspace name, else by folder (Discord: Sloan).
func TestBdBoardHere(t *testing.T) {
	boards := []bdBoard{{ID: "b1", Workspace: "site"}, {ID: "b2", Cwd: "/u/code/alma/"}, {ID: "b3", Workspace: "alma", Cwd: "/u/x"}}
	for _, c := range []struct {
		h    bdHereAt
		want string
	}{
		{bdHereAt{ws: "site", cwd: "/u/code/site"}, "b1"},
		{bdHereAt{ws: "alma"}, "b3"},
		{bdHereAt{cwd: "/u/code/alma"}, "b2"},
		{bdHereAt{ws: "other", cwd: "/u/code/alma"}, "b2"},
		{bdHereAt{cwd: "/u/x"}, ""},
		{bdHereAt{}, ""},
	} {
		if got := bdBoardHere(boards, c.h); got != c.want {
			t.Errorf("bdBoardHere(%+v) = %q, want %q", c.h, got, c.want)
		}
	}
	if p := (bdHereAt{ws: "w", cwd: "/d"}).place(); p != "w" {
		t.Errorf("place = %q", p)
	}
	if p := (bdHereAt{cwd: "/d"}).place(); p != "/d" {
		t.Errorf("place = %q", p)
	}
}

// Two workspaces can share a name, and a board must keep to the one picked
// (X: @Gordo_Cheung): the value has the folder too, and the row shows it
// where the name alone would not tell.
func TestBdPlaceSameNames(t *testing.T) {
	snap := herdr.Snapshot{Workspaces: []herdr.Workspace{
		{ID: "w1", Label: "app", Folder: "/u/me/app"},
		{ID: "w2", Label: "app", Folder: "/u/work/app"},
		{ID: "w3", Label: "site", Folder: "/u/me/site"},
	}}
	var got [][2]string
	for _, it := range bdPlaceItems(snap, "site", false, nil) {
		if it.header && it.label == "Folders" {
			break
		}
		got = append(got, [2]string{it.label, it.value})
	}
	want := [][2]string{
		{"Workspaces", ""},
		{"app · /u/me/app", "app\n/u/me/app"},
		{"app · /u/work/app", "app\n/u/work/app"},
		{"site", "site\n/u/me/site"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}

	for _, c := range []struct{ place, now string }{
		{"site", "site\n/u/me/site"}, // set by name (the CLI, an older Alma)
		{"w2", "app\n/u/work/app"},
		{"app", "app"}, // which one isn't known
		{"gone", "gone"},
		{"site\n/u/old/site", "site\n/u/old/site"},
		{"/u/x", "/u/x"},
		{"", ""},
	} {
		if got := bdPlaceNow(snap, c.place); got != c.now {
			t.Errorf("bdPlaceNow(%q) = %q, want %q", c.place, got, c.now)
		}
	}
}

// What a form sends: the workspace with its folder, or a folder.
func TestBdPlaceSent(t *testing.T) {
	for _, c := range []struct {
		place string
		want  map[string]any
	}{
		{"", map[string]any{}},
		{"app", map[string]any{"workspace": "app"}},
		{"app\n/u/me/app", map[string]any{"workspace": "app", "workspaceFolder": "/u/me/app"}},
		{"/u/me/app", map[string]any{"cwd": "/u/me/app"}},
		{`C:\code\app`, map[string]any{"cwd": `C:\code\app`}},
	} {
		got := map[string]any{}
		bdPutPlace(got, c.place)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q sends %v, want %v", c.place, got, c.want)
		}
		ws, folder, cwd := bdPlace(c.place)
		if back := bdPlaceOf(ws, folder, cwd); back != c.place {
			t.Errorf("%q reads back as %q", c.place, back)
		}
	}
}

// A board of another project that has the same name isn't the board here.
func TestBdBoardHereOwnProject(t *testing.T) {
	boards := []bdBoard{
		{ID: "work", Workspace: "app", SpaceDir: "/u/work/app"},
		{ID: "mine", Workspace: "App", SpaceDir: "/u/me/app"}, // renamed since
		{ID: "site", Workspace: "site"},
	}
	for _, c := range []struct {
		h    bdHereAt
		want string
	}{
		{bdHereAt{ws: "app", dir: "/u/me/app"}, "mine"},
		{bdHereAt{ws: "app", dir: "/u/work/app/"}, "work"},
		{bdHereAt{ws: "app", dir: "/u/work/app/web"}, "work"}, // its terminals moved into a folder
		{bdHereAt{ws: "app", dir: "/u/other/app"}, ""},
		{bdHereAt{ws: "app"}, "work"}, // its folder isn't known
		{bdHereAt{ws: "site", dir: "/u/me/site"}, "site"},
	} {
		if got := bdBoardHere(boards, c.h); got != c.want {
			t.Errorf("bdBoardHere(%+v) = %q, want %q", c.h, got, c.want)
		}
	}
	// The dock's own pick is asked the same.
	at := bdHereAt{ws: "app", dir: "/u/me/app"}
	if got := bdDockPick(boards, "work", at); got != "mine" {
		t.Errorf("the dock keeps %q, another project's board", got)
	}
	if got := bdDockPick(boards, "site", at); got != "site" {
		t.Errorf("the dock dropped a board that was picked by hand: %q", got)
	}
}

// Multiple boards in the same workspace: prefer active boards (unfinished
// cards) over finished ones, then most recently updated/created.
func TestBdBoardHereMultipleBoards(t *testing.T) {
	here := bdHereAt{ws: "alma", dir: "/u/code/alma", cwd: "/u/code/alma"}

	t.Run("active beats finished old board", func(t *testing.T) {
		boards := []bdBoard{
			{
				ID: "w1-done", Workspace: "alma", SpaceDir: "/u/code/alma",
				Counts:    bdCounts{Done: 12},
				CreatedAt: "2026-12-01T00:00:00Z", UpdatedAt: "2026-12-28T12:00:00Z", // renamed recently, still all Done
			},
			{
				ID: "w5-active", Workspace: "alma", SpaceDir: "/u/code/alma",
				Counts:    bdCounts{Todo: 2, Doing: 1, Review: 1, Done: 3},
				CreatedAt: "2026-12-22T00:00:00Z", UpdatedAt: "2026-12-28T08:00:00Z",
			},
		}
		if got := bdBoardHere(boards, here); got != "w5-active" {
			t.Errorf("bdBoardHere = %q, want w5-active", got)
		}
		if got := bdDockPick(boards, "", here); got != "w5-active" {
			t.Errorf("bdDockPick = %q, want w5-active", got)
		}
	})

	t.Run("most recent wins among multiple active boards", func(t *testing.T) {
		boards := []bdBoard{
			{
				ID: "w3-active", Workspace: "alma", SpaceDir: "/u/code/alma",
				Counts:    bdCounts{Todo: 5},
				CreatedAt: "2026-12-08T00:00:00Z", UpdatedAt: "2026-12-10T00:00:00Z",
			},
			{
				ID: "w5-active", Workspace: "alma", SpaceDir: "/u/code/alma",
				Counts:    bdCounts{Review: 1},
				CreatedAt: "2026-12-22T00:00:00Z", UpdatedAt: "2026-12-28T09:00:00Z",
			},
			{
				ID: "w4-active", Workspace: "alma", SpaceDir: "/u/code/alma",
				Counts:    bdCounts{Doing: 1},
				CreatedAt: "2026-12-15T00:00:00Z", UpdatedAt: "2026-12-20T00:00:00Z",
			},
		}
		if got := bdBoardHere(boards, here); got != "w5-active" {
			t.Errorf("bdBoardHere = %q, want w5-active", got)
		}
	})

	t.Run("most recent wins when all matching boards are inactive", func(t *testing.T) {
		boards := []bdBoard{
			{
				ID: "w1-done", Workspace: "alma", SpaceDir: "/u/code/alma",
				Counts:    bdCounts{Done: 10},
				CreatedAt: "2026-12-01T00:00:00Z", UpdatedAt: "2026-12-05T00:00:00Z",
			},
			{
				ID: "w6-fresh", Workspace: "alma", SpaceDir: "/u/code/alma",
				CreatedAt: "2026-12-28T10:00:00Z",
			},
		}
		if got := bdBoardHere(boards, here); got != "w6-fresh" {
			t.Errorf("bdBoardHere = %q, want w6-fresh", got)
		}
	})

	t.Run("cwd-only boards prefer active and recent", func(t *testing.T) {
		cwdHere := bdHereAt{cwd: "/u/code/alma"}
		boards := []bdBoard{
			{ID: "old", Cwd: "/u/code/alma", Counts: bdCounts{Done: 4}, UpdatedAt: "2026-12-01T00:00:00Z"},
			{ID: "cur", Cwd: "/u/code/alma", Counts: bdCounts{Doing: 1}, UpdatedAt: "2026-12-28T00:00:00Z"},
		}
		if got := bdBoardHere(boards, cwdHere); got != "cur" {
			t.Errorf("bdBoardHere(cwd) = %q, want cur", got)
		}
	})

	t.Run("active cwd board beats finished workspace board in same folder", func(t *testing.T) {
		boards := []bdBoard{
			{ID: "ws-done", Workspace: "alma", SpaceDir: "/u/code/alma", Counts: bdCounts{Done: 8}, UpdatedAt: "2026-12-01T00:00:00Z"},
			{ID: "cwd-active", Cwd: "/u/code/alma", Counts: bdCounts{Todo: 2}, UpdatedAt: "2026-12-28T00:00:00Z"},
		}
		if got := bdBoardHere(boards, here); got != "cwd-active" {
			t.Errorf("bdBoardHere = %q, want cwd-active", got)
		}
	})
}

// Returning to Boards keeps the currently selected / last viewed board when it
// belongs to the current workspace, and otherwise picks the best board here.
func TestBdBoardHerePrefer(t *testing.T) {
	here := bdHereAt{ws: "alma", dir: "/u/code/alma", cwd: "/u/code/alma"}
	boards := []bdBoard{
		{ID: "old-done", Workspace: "alma", SpaceDir: "/u/code/alma", Counts: bdCounts{Done: 10}, UpdatedAt: "2026-12-01T00:00:00Z"},
		{ID: "mid-active", Workspace: "alma", SpaceDir: "/u/code/alma", Counts: bdCounts{Todo: 1}, UpdatedAt: "2026-12-15T00:00:00Z"},
		{ID: "new-active", Workspace: "alma", SpaceDir: "/u/code/alma", Counts: bdCounts{Doing: 2}, UpdatedAt: "2026-12-28T00:00:00Z"},
		{ID: "other-ws", Workspace: "site", SpaceDir: "/u/code/site", Counts: bdCounts{Todo: 3}, UpdatedAt: "2026-12-28T12:00:00Z"},
		{ID: "same-name-other-dir", Workspace: "alma", SpaceDir: "/u/work/alma", Counts: bdCounts{Todo: 4}, UpdatedAt: "2026-12-28T12:00:00Z"},
	}

	for _, c := range []struct {
		name string
		pref string
		want string
	}{
		{"keep selected active board", "mid-active", "mid-active"},
		{"keep explicitly selected archived board in same workspace", "old-done", "old-done"},
		{"ignore board from another workspace", "other-ws", "new-active"},
		{"ignore board from another project sharing workspace name", "same-name-other-dir", "new-active"},
		{"ignore deleted board", "deleted", "new-active"},
		{"no preference picks active recent board", "", "new-active"},
	} {
		if got := bdBoardHerePrefer(boards, here, c.pref); got != c.want {
			t.Errorf("%s: bdBoardHerePrefer(%q) = %q, want %q", c.name, c.pref, got, c.want)
		}
	}
}

func TestBdPickBoardPrefersRememberedAndActive(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.cancel()

	st := a.bdUse(herdr.LocalHostID)
	st.boards = []bdBoard{
		{ID: "old-done", Workspace: "alma", SpaceDir: "/u/code/alma", Counts: bdCounts{Done: 6}, UpdatedAt: "2026-12-01T00:00:00Z"},
		{ID: "new-active", Workspace: "alma", SpaceDir: "/u/code/alma", Counts: bdCounts{Todo: 2}, UpdatedAt: "2026-12-28T00:00:00Z"},
	}

	// Empty state falls back to the active/recent board rather than boards[0].
	a.bdPickBoardOf(st)
	if st.boardID != "new-active" {
		t.Fatalf("bdPickBoardOf picked %q, want new-active", st.boardID)
	}

	// Clearing in-memory boardID still recalls last viewed board via pref.
	artPrefSet(st.lastKey(), "old-done")
	st.boardID = ""
	if got := st.preferredBoard(); got != "old-done" {
		t.Fatalf("preferredBoard() = %q, want old-done", got)
	}
	here := bdHereAt{ws: "alma", dir: "/u/code/alma", cwd: "/u/code/alma"}
	if got := bdBoardHerePrefer(st.boards, here, st.preferredBoard()); got != "old-done" {
		t.Fatalf("bdBoardHerePrefer with pref = %q, want old-done", got)
	}
}
