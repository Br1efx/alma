package app

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A notification's click shows what it is about in the sidebar too, not
// only in the main area (Discord: Sloan): with the sidebar kept to one
// workspace, a chat or an agent from another one opened on the right
// while the left still listed the old workspace, its row nowhere in sight.

// ntFollowThread lets the chat list show thread id once it is open: a
// workspace (ux72) that leaves it out gives way to the one its project
// is in, else to every project, and the Projects tree scrolls to its row.
func (a *App) ntFollowThread(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	if a.ux39Out(t, a.ux39ScopeKey()) {
		root := sbUncat
		if t.WorkspaceID != nil && *t.WorkspaceID != "" && a.sbWorkspace(*t.WorkspaceID) != nil {
			root = a.ux39Root(*t.WorkspaceID)
		}
		if sp := a.ux72SpaceOf(root); sp != "" {
			a.ux72Select(sp)
		} else {
			a.ux39SetAll(nil)
		}
	}
	a.sbReveal(id, false)
}

// ntFollowAgent moves the herdr side's workspace filter to the workspace
// of the agent path opens, when it keeps to another one.
func (a *App) ntFollowAgent(path string) {
	host, pane, ok := herdr.AgentsRoute(path)
	if !ok {
		return
	}
	a.hdsFollowPane(host, pane)
}

// hdsFollowPane is the same for a pane opened from anywhere, the sidebar's
// rows included (Discord: Sloan): with the filter on workspace A, a chat
// of workspace B opened on the right while the left stayed on A.
func (a *App) hdsFollowPane(host, pane string) {
	if a.hds.reg == nil || host == "" || pane == "" {
		return
	}
	cur := a.hdsProject(host)
	if cur == "" {
		return
	}
	if id, ok := hdsFollowSpace(a.hds.reg.Store(host).State().Snapshot, cur, pane); ok {
		a.hdsSetProject(host, id)
	}
}

// hdsFollowSpace is the space to show for pane when the filter is on cur:
// the space holding the pane's workspace (it may be folded into another),
// and false when cur already shows it or the pane is unknown.
func hdsFollowSpace(snap herdr.Snapshot, cur, pane string) (string, bool) {
	p := snap.FindPane(pane)
	if p == nil || p.WorkspaceID == "" {
		return "", false
	}
	if sp := snap.SpaceOf(cur); sp != nil && sp.Has(p.WorkspaceID) || p.WorkspaceID == cur {
		return "", false
	}
	if sp := snap.SpaceOf(p.WorkspaceID); sp != nil {
		return sp.ID, true
	}
	return p.WorkspaceID, true
}

// ntOpenAgent opens a herdr agent route from a notification click: it
// switches the window back to that agent's computer when needed (clearing
// a stale followed host so hdsFollowRoute will not skip it), follows the
// agent's workspace in the sidebar, and leaves focus mode when a filled
// dock would cover the conversation.
func (a *App) ntOpenAgent(path string) {
	if host, _, ok := herdr.AgentsRoute(path); ok && a.hds.reg != nil {
		if a.hds.reg.State().Selected != host {
			a.hds.followed = ""
			a.hds.reg.Select(host)
		}
		a.rcFollow(host)
	}
	a.navigate(path)
	a.ntFollowAgent(path)
	a.ntLeaveFocusFor(path)
}

// ntLeaveFocusFor leaves dock focus mode when clicking a notification to
// open route would otherwise leave the conversation covered by a filled
// dock — either because focus mode is active right now, or because the
// fill preference is on and route opens its own dock.
func (a *App) ntLeaveFocusFor(route string) {
	if a.bpFocusActive() || (a.bpFocusPref() && a.ntRouteOpensDock(route)) {
		a.bpSetFocus(false)
	}
}

// ntRouteOpensDock reports whether entering route opens a dock on its own.
func (a *App) ntRouteOpensDock(route string) bool {
	if host, pane, ok := herdr.AgentsRoute(route); ok {
		return artHdDocks()["hd:"+host+":"+pane].Open
	}
	if route == "" || strings.HasPrefix(route, "/") {
		return false
	}
	if artThreadPinned(route) {
		return true
	}
	if !a.c1Art().touched[route] {
		if rec, ok := c1ArtReadSessions()[route]; ok && rec.WorkspaceID != "" {
			return true
		}
	}
	return false
}
