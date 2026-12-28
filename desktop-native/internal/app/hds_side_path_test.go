package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func hdsSidePathWaitStore(t *testing.T, st *herdr.Store, ok func(herdr.State) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok(st.State()) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("herdr store did not reach expected state: %+v", st.State())
}

func TestHdsSidePathStaleAndLivePane(t *testing.T) {
	srv := hdsEmptyPageFake(t, true, map[string]any{
		"version":    "1",
		"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "alma"}},
		"tabs":       []any{map[string]any{"tab_id": "t1", "workspace_id": "w1", "label": "active"}},
		"panes": []any{
			map[string]any{
				"pane_id":      "p-alive",
				"tab_id":       "t1",
				"workspace_id": "w1",
				"agent":        "claude",
				"agent_status": "idle",
				"last_active":  2000,
			},
		},
	})
	a := hdsEmptyPageApp(t, srv)
	store := a.hds.reg.Store(herdr.LocalHostID)
	hdsSidePathWaitStore(t, store, func(st herdr.State) bool {
		return st.Connected && st.Live && st.HerdrOnline && st.Snapshot.FindPane("p-alive") != nil
	})

	// Live pane route is preserved.
	aliveRoute := herdr.PaneRoute(herdr.LocalHostID, "p-alive")
	a.hds.lastAgents = aliveRoute
	if got := a.hdsSidePath(true); got != aliveRoute {
		t.Fatalf("live pane route = %q, want %q", got, aliveRoute)
	}

	// Closed/archived pane route falls back to /agents so hdsPage picks the latest active chat.
	a.hds.lastAgents = herdr.PaneRoute(herdr.LocalHostID, "p-closed")
	if got := a.hdsSidePath(true); got != "/agents" {
		t.Fatalf("stale pane route = %q, want /agents", got)
	}

	// Empty lastAgents also falls back to /agents.
	a.hds.lastAgents = ""
	if got := a.hdsSidePath(true); got != "/agents" {
		t.Fatalf("empty lastAgents = %q, want /agents", got)
	}
}

func TestHdsSidePathUnknownHostFallsBack(t *testing.T) {
	srv := hdsEmptyPageFake(t, true, map[string]any{
		"version":    "1",
		"workspaces": []any{},
		"tabs":       []any{},
		"panes":      []any{},
	})
	a := hdsEmptyPageApp(t, srv)
	a.hds.lastAgents = herdr.PaneRoute("forgotten-host", "p1")
	if got := a.hdsSidePath(true); got != "/agents" {
		t.Fatalf("unknown host route = %q, want /agents", got)
	}
}

func TestHdsSidePathUnreadyStorePreservesLastAgents(t *testing.T) {
	stale := herdr.PaneRoute(herdr.LocalHostID, "p-old")

	t.Run("nil registry", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		a.hds.lastAgents = stale
		if got := a.hdsSidePath(true); got != stale {
			t.Fatalf("nil registry = %q, want %q", got, stale)
		}
	})

	t.Run("hosts not ready", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		reg := herdr.NewRegistry("http://127.0.0.1:1", nil, nil)
		t.Cleanup(reg.Close)
		a.hds.reg = reg
		a.hds.lastAgents = stale
		if got := a.hdsSidePath(true); got != stale {
			t.Fatalf("hosts not ready = %q, want %q", got, stale)
		}
	})

	t.Run("store not started", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		reg := herdr.NewRegistry("http://127.0.0.1:1", nil, nil)
		reg.Refresh()
		t.Cleanup(reg.Close)
		a.hds.reg = reg
		a.hds.lastAgents = stale
		if got := a.hdsSidePath(true); got != stale {
			t.Fatalf("store not started = %q, want %q", got, stale)
		}
	})

	t.Run("store not connected", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		reg := herdr.NewRegistry("http://127.0.0.1:1", nil, nil)
		reg.Refresh()
		t.Cleanup(reg.Close)
		_ = reg.Store(herdr.LocalHostID)
		a.hds.reg = reg
		a.hds.lastAgents = stale
		if got := a.hdsSidePath(true); got != stale {
			t.Fatalf("store not connected = %q, want %q", got, stale)
		}
	})

	t.Run("connected without live snapshot", func(t *testing.T) {
		srv := hdsEmptyPageFake(t, true, nil)
		a := hdsEmptyPageApp(t, srv)
		store := a.hds.reg.Store(herdr.LocalHostID)
		hdsSidePathWaitStore(t, store, func(st herdr.State) bool {
			return st.Connected && st.HerdrOnline && !st.Live
		})
		a.hds.lastAgents = stale
		if got := a.hdsSidePath(true); got != stale {
			t.Fatalf("connected without live snapshot = %q, want %q", got, stale)
		}
	})

	t.Run("herdr offline", func(t *testing.T) {
		srv := hdsEmptyPageFake(t, false, nil)
		a := hdsEmptyPageApp(t, srv)
		store := a.hds.reg.Store(herdr.LocalHostID)
		hdsSidePathWaitStore(t, store, func(st herdr.State) bool {
			return st.Connected && st.Live && !st.HerdrOnline
		})
		a.hds.lastAgents = stale
		if got := a.hdsSidePath(true); got != stale {
			t.Fatalf("herdr offline = %q, want %q", got, stale)
		}
	})
}

func TestHdsSidePathPreservesSpecialAndPendingRoutes(t *testing.T) {
	srv := hdsEmptyPageFake(t, true, map[string]any{
		"version":    "1",
		"workspaces": []any{},
		"tabs":       []any{},
		"panes":      []any{},
	})
	a := hdsEmptyPageApp(t, srv)
	store := a.hds.reg.Store(herdr.LocalHostID)
	hdsSidePathWaitStore(t, store, func(st herdr.State) bool {
		return st.Connected && st.Live && st.HerdrOnline
	})

	for _, route := range []string{
		"/agents",
		bdRoute,
		lgRoute,
		herdr.ArchiveRoute(herdr.LocalHostID, "arch-42"),
		herdr.ScreenRoute(herdr.LocalHostID),
	} {
		a.hds.lastAgents = route
		if got := a.hdsSidePath(true); got != route {
			t.Fatalf("route %q = %q, want preserved", route, got)
		}
	}

	// In-flight creating route is preserved until creation ends.
	creatingRoute := herdr.PaneRoute(herdr.LocalHostID, "creating:1")
	a.hds.creating = &hdsCreating{id: "creating:1", host: herdr.LocalHostID}
	a.hds.lastAgents = creatingRoute
	if got := a.hdsSidePath(true); got != creatingRoute {
		t.Fatalf("creating route = %q, want %q", got, creatingRoute)
	}
	a.hds.creating = nil
	if got := a.hdsSidePath(true); got != "/agents" {
		t.Fatalf("finished creating route = %q, want /agents", got)
	}

	// Freshly opened pane not yet listed in snapshot is preserved until it expires.
	freshRoute := herdr.PaneRoute(herdr.LocalHostID, "p-fresh")
	a.hds.fresh = herdr.Pane{ID: "p-fresh"}
	a.hds.freshHost = herdr.LocalHostID
	a.hds.freshUntil = time.Now().Add(time.Minute)
	a.hds.lastAgents = freshRoute
	if got := a.hdsSidePath(true); got != freshRoute {
		t.Fatalf("fresh pane route = %q, want %q", got, freshRoute)
	}
}
