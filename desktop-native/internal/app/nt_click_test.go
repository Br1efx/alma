package app

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func ntClickTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	t.Cleanup(a.Close)
	a.settingsTree = map[string]any{}
	reg := herdr.NewRegistry("http://127.0.0.1:1", nil, nil)
	t.Cleanup(reg.Close)
	a.hds.reg = reg
	a.hds.watched = map[string]bool{}
	return a
}

// TestNwOpenThreadSwitchesBackFromRemoteHost verifies that clicking a local
// Alma thread notification while viewing a remote computer switches the main
// window back to this computer instead of navigating underneath the remote
// chat.
func TestNwOpenThreadSwitchesBackFromRemoteHost(t *testing.T) {
	a := ntClickTestApp(t)
	a.threads = []api.Thread{{ID: "t1", Title: "Local"}}
	a.rc.loaded = true
	a.rc.sel = "mini"
	a.rc.pending = "other"
	a.hds.lastAlma = "old-alma"
	a.hds.lastAgents = herdr.PaneRoute("mini", "p9")
	a.hds.followed = "mini"
	a.current = ""
	a.cv.page = herdr.PaneRoute("mini", "p9")
	a.hds.reg.Select("mini")

	a.nwOpenThread("t1")

	if a.rc.sel != "" || a.rc.pending != "" {
		t.Fatalf("remote host not cleared: sel=%q pending=%q", a.rc.sel, a.rc.pending)
	}
	if a.cvRoute() != "t1" {
		t.Fatalf("cvRoute=%q, want t1", a.cvRoute())
	}
	if got := a.rcFront(); got != a {
		t.Fatalf("rcFront did not return local root App")
	}
	if got := a.hds.reg.State().Selected; got != herdr.LocalHostID {
		t.Fatalf("herdr selected=%q, want %q", got, herdr.LocalHostID)
	}
	if a.hds.followed != "" {
		t.Fatalf("stale hds.followed=%q not cleared", a.hds.followed)
	}
	if a.hds.lastAgents != "" {
		t.Fatalf("remote lastAgents=%q not cleared", a.hds.lastAgents)
	}
	if !slices.Equal(a.navBack, []string{herdr.PaneRoute("mini", "p9")}) {
		t.Fatalf("navBack=%v, want single entry [/agents/mini/p9]", a.navBack)
	}

	// With syncSidebarHost disabled, a local Alma notification still must
	// switch rc.sel back to local so the thread is visible, while leaving
	// Herdr's host selection alone.
	a.settingsTree = map[string]any{"general": map[string]any{"syncSidebarHost": false}}
	a.rc.sel = "mini"
	a.hds.reg.Select("mini")
	a.current = "other-thread"
	a.nwOpenThread("t1")
	if a.rc.sel != "" {
		t.Fatalf("syncSidebarHost=false: rc.sel=%q, want empty", a.rc.sel)
	}
	if a.current != "t1" {
		t.Fatalf("syncSidebarHost=false: current=%q, want t1", a.current)
	}
	if got := a.hds.reg.State().Selected; got != "mini" {
		t.Fatalf("syncSidebarHost=false: herdr selected=%q, want mini", got)
	}
}

// TestNtOpenAgentSwitchesHostAndClearsStaleFollowed verifies that clicking a
// herdr agent notification switches back to the agent's computer even when
// hds.followed still holds that host from before an Alma host switch.
func TestNtOpenAgentSwitchesHostAndClearsStaleFollowed(t *testing.T) {
	a := ntClickTestApp(t)
	a.rc.loaded = true
	a.rc.sel = "mini"
	a.hds.reg.Select("mini")
	a.hds.followed = herdr.LocalHostID // stale from before switching to mini
	a.current = ""

	path := herdr.PaneRoute(herdr.LocalHostID, "p2")
	a.ntOpenAgent(path)

	if a.cvRoute() != path {
		t.Fatalf("cvRoute=%q, want %q", a.cvRoute(), path)
	}
	if a.rc.sel != "" {
		t.Fatalf("rc.sel=%q, want empty (local)", a.rc.sel)
	}
	if got := a.rcFront(); got != a {
		t.Fatalf("rcFront did not return root App")
	}
	if got := a.hds.reg.State().Selected; got != herdr.LocalHostID {
		t.Fatalf("herdr selected=%q, want %q", got, herdr.LocalHostID)
	}
	if a.hds.followed != "" {
		t.Fatalf("stale hds.followed=%q not cleared", a.hds.followed)
	}

	// With syncSidebarHost disabled, Herdr still switches to the agent's
	// host and rcFront returns root (hdsOn is true), while Alma keeps its
	// remote selection.
	a.settingsTree = map[string]any{"general": map[string]any{"syncSidebarHost": false}}
	a.rc.sel = "mini"
	a.hds.reg.Select("mini")
	a.hds.followed = herdr.LocalHostID
	a.cv.page = ""
	a.ntOpenAgent(path)
	if a.cvRoute() != path {
		t.Fatalf("syncSidebarHost=false: cvRoute=%q, want %q", a.cvRoute(), path)
	}
	if got := a.hds.reg.State().Selected; got != herdr.LocalHostID {
		t.Fatalf("syncSidebarHost=false: herdr selected=%q, want %q", got, herdr.LocalHostID)
	}
	if got := a.rcFront(); got != a {
		t.Fatalf("syncSidebarHost=false: rcFront did not return root App")
	}
	if a.rc.sel != "mini" {
		t.Fatalf("syncSidebarHost=false: rc.sel=%q, want mini", a.rc.sel)
	}
}

// TestRcCommitClearsStaleFollowed verifies switching computers via rcCommit
// clears hds.followed when syncSidebarHost changes the Herdr selection.
func TestRcCommitClearsStaleFollowed(t *testing.T) {
	a := ntClickTestApp(t)
	a.rc.loaded = true
	a.hds.followed = herdr.LocalHostID
	a.hds.reg.Select(herdr.LocalHostID)

	a.rcCommit("mini")

	if got := a.hds.reg.State().Selected; got != "mini" {
		t.Fatalf("selected=%q, want mini", got)
	}
	if a.hds.followed != "" {
		t.Fatalf("hds.followed=%q, want empty", a.hds.followed)
	}
}

// TestNwOpenThreadLeavesFocusMode verifies clicking a thread notification
// exits focus mode when the filled dock would cover the conversation, and
// preserves the fill preference when the destination has no dock.
func TestNwOpenThreadLeavesFocusMode(t *testing.T) {
	a := ntClickTestApp(t)
	a.threads = []api.Thread{{ID: "t1"}, {ID: "t2"}, {ID: "t-pinned"}, {ID: "t-saved"}}

	// Case 1: focus mode is active right now -> exit it even for same thread.
	a.current = "t1"
	a.artS().open = true
	a.bpSetFocus(true)
	if !a.bpFocusActive() {
		t.Fatal("expected focus mode active")
	}
	a.nwOpenThread("t1")
	if a.bpFocusPref() || a.bpFocusActive() {
		t.Fatalf("focus mode stayed on after clicking same-thread notification")
	}

	// Case 2: focus mode pref is on with dock closed; target thread is pinned
	// (so artThreadSwitch would open its dock in focus mode) -> exit it.
	a.artS().open = false
	a.bpSetFocus(true)
	artPrefSet("alma:artifact-sidebar-pinned-threads", []string{"t-pinned"})
	a.nwOpenThread("t-pinned")
	if a.bpFocusPref() {
		t.Fatalf("focus mode pref stayed on for pinned thread notification")
	}

	// Case 3: focus mode pref is on with dock closed; target thread has a
	// saved dock session (so c1ArtResume would open it) -> exit it.
	a.artS().open = false
	a.bpSetFocus(true)
	artPrefSet(c1ArtSessionsKey, map[string]c1ArtDockSession{
		"t-saved": {WorkspaceID: "ws1", ActiveTab: artTabFiles},
	})
	a.nwOpenThread("t-saved")
	if a.bpFocusPref() {
		t.Fatalf("focus mode pref stayed on for saved-dock thread notification")
	}

	// Case 4: focus mode pref is on with dock closed; target thread has no
	// dock -> keep the preference intact.
	a.artS().open = false
	a.bpSetFocus(true)
	a.nwOpenThread("t2")
	if !a.bpFocusPref() {
		t.Fatalf("focus mode pref was cleared for thread without a dock")
	}
}

// TestNtOpenAgentLeavesFocusMode verifies clicking a herdr agent notification
// exits focus mode when focus mode is active or when the target agent pane has
// its dock remembered open, and keeps the preference otherwise.
func TestNtOpenAgentLeavesFocusMode(t *testing.T) {
	a := ntClickTestApp(t)
	openPath := herdr.PaneRoute(herdr.LocalHostID, "p-open")
	closedPath := herdr.PaneRoute(herdr.LocalHostID, "p-closed")
	artPrefSet(artHdDocksPref, map[string]artHdDock{
		"hd:" + herdr.LocalHostID + ":p-open": {Open: true, Tab: artTabTerminal, At: 1},
	})

	// Case 1: focus mode pref is on, current dock closed, target pane's dock is open.
	a.current, a.cv.page = "", closedPath
	a.artS().open = false
	a.bpSetFocus(true)
	a.ntOpenAgent(openPath)
	if a.bpFocusPref() {
		t.Fatalf("focus mode pref stayed on for agent pane with open dock")
	}

	// Case 2: focus mode pref is on, current dock closed, target pane has no dock.
	a.artS().open = false
	a.bpSetFocus(true)
	a.ntOpenAgent(closedPath)
	if !a.bpFocusPref() {
		t.Fatalf("focus mode pref was cleared for agent pane without a dock")
	}

	// Case 3: focus mode is active right now -> exit it.
	a.hds.reg.Refresh()
	a.hds.fresh = herdr.Pane{ID: "p-open", Cwd: "/tmp/p-open"}
	a.hds.freshHost = herdr.LocalHostID
	a.hds.freshUntil = time.Now().Add(time.Minute)
	a.current, a.cv.page = "", openPath
	a.hdsFollowRoute()
	a.artS().open = true
	a.bpSetFocus(true)
	if !a.bpFocusActive() {
		t.Fatal("expected focus mode active on agent pane")
	}
	a.ntOpenAgent(openPath)
	if a.bpFocusPref() || a.bpFocusActive() {
		t.Fatalf("focus mode stayed on after clicking active agent notification")
	}
}
