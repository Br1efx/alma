package app

// Settings → General → Notifications: "Mute Lead child threads" (X:
// @liukaybee). A lead runs many children at once and reports each one's
// stop to its lead, so a desktop notification for every child's finished
// round is noise. The relation is read when a notification is decided
// (the lead hub, a chat's metadata.leadParentId), so children attached
// later are covered with nothing written per thread. The top lead is
// never muted, and only the notification is: the child runs, reports and
// keeps its unread mark (lead_unread.go) as before.
//
// Mirrors server-go/internal/server/lead_mute.go (phone pushes) and
// electron/lead/notifyMute.ts.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

const (
	// leadMutePath is on unless set false.
	leadMutePath = "ui.muteLeadChildNotifications"
	// leadNeedsYouPath is on unless set false: a muted child still
	// notifies when it waits on the user (approval, question, a blocked
	// agent).
	leadNeedsYouPath = "ui.notifyLeadChildNeedsYou"

	hdsManagedCacheTTL     = 5 * time.Second
	hdsManagedProbeTimeout = 400 * time.Millisecond
)

type hdsManagedEntry struct {
	followed bool
	at       time.Time
}

type hdsWatchedHost struct {
	panes map[string]bool
	at    time.Time
}

type hdsManagedCache struct {
	boardFollow map[string]hdsManagedEntry
	watched     map[string]hdsWatchedHost
}

func init() {
	settingsDefaults[leadMutePath] = true
	settingsDefaults[leadNeedsYouPath] = true
}

// leadChildNotifyMuted: a lead child's notification is dropped unless it
// waits on the user and those are kept.
func leadChildNotifyMuted(mute, keepNeedsYou, child, needsYou bool) bool {
	return mute && child && !(needsYou && keepNeedsYou)
}

// leadSettingOn reads a boolean setting that is on unless set false.
func (a *App) leadSettingOn(path string) bool {
	v, ok := a.settingAt(path).(bool)
	return !ok || v
}

// isPersonalBackgroundMeta reports whether t is a personal-agent background
// run or cron/routine thread (metadata.personalRun or metadata.isCron),
// mirroring server-go's personal.Agent.OwnsNotification.
func isPersonalBackgroundMeta(t *api.Thread) bool {
	if t == nil || len(t.Metadata) == 0 {
		return false
	}
	m := sbThreadMeta(t)
	return m.hasPersonalRun || m.isCronTruthy
}

// isPersonalBackgroundThread reports whether thread id is a personal-agent
// background worker or cron/routine thread whose results report back to the
// main conversation instead of notifying or marking unread on its own thread.
func (a *App) isPersonalBackgroundThread(id string) bool {
	if id == "" || a.persThread(id) {
		return false
	}
	return isPersonalBackgroundMeta(a.threadByID(id))
}

// leadMutesThread: the notification for Alma chat id is muted.
func (a *App) leadMutesThread(id string, needsYou bool) bool {
	mute, keep := a.leadSettingOn(leadMutePath), a.leadSettingOn(leadNeedsYouPath)
	if !mute || (needsYou && keep) {
		return false
	}
	return leadChildNotifyMuted(mute, keep, a.isLeadChildThread(id), needsYou)
}

// leadMutesHerdr: the alert for herdr pane on hostID is muted. Covers Lead
// children, cards on a followed board, and panes watched by TaskWatches,
// mirroring server-go/internal/server/lead_mute.go.
func (a *App) leadMutesHerdr(hostID, pane string, needsYou bool) bool {
	mute, keep := a.leadSettingOn(leadMutePath), a.leadSettingOn(leadNeedsYouPath)
	if !mute || (needsYou && keep) || pane == "" {
		return false
	}
	return leadChildNotifyMuted(mute, keep, a.isManagedHerdrPane(hostID, pane), needsYou)
}

func hdsManagedHost(hostID string) string {
	if hostID == "" {
		return herdr.LocalHostID
	}
	return hostID
}

func (a *App) isManagedHerdrPane(hostID, pane string) bool {
	if pane == "" {
		return false
	}
	if a.isLeadChildRef(leadHerdrRef(hostID, hostID != "" && hostID != herdr.LocalHostID, pane)) {
		return true
	}
	return a.isFollowedBoardPane(hostID, pane) || a.isWatchedHerdrPane(hostID, pane)
}

func (a *App) isFollowedBoardPane(hostID, pane string) bool {
	host := hdsManagedHost(hostID)
	if st := a.bd.by[host]; st != nil {
		for i := range st.cards {
			c := &st.cards[i]
			if c.Chat == nil || c.Chat.PaneID != pane {
				continue
			}
			for j := range st.boards {
				if st.boards[j].ID == c.BoardID {
					return st.boards[j].Follow
				}
			}
		}
	}
	hdcStatesMu.Lock()
	hs := hdcStates[a]
	hdcStatesMu.Unlock()
	if hs != nil {
		for _, ps := range hs.panes {
			if ps != nil && ps.sel != nil && hdsManagedHost(ps.sel.HostID) == host && ps.sel.Pane.ID == pane &&
				ps.board.board != nil && ps.board.card != nil && ps.board.card.Chat != nil && ps.board.card.Chat.PaneID == pane {
				return ps.board.board.Follow
			}
		}
	}
	if ent, ok := a.hds.managed.boardFollow[host+"\x00"+pane]; ok && time.Since(ent.at) < hdsManagedCacheTTL {
		return ent.followed
	}
	return false
}

func (a *App) isWatchedHerdrPane(hostID, pane string) bool {
	host := hdsManagedHost(hostID)
	wh, ok := a.hds.managed.watched[host]
	if !ok || time.Since(wh.at) >= hdsManagedCacheTTL {
		return false
	}
	return wh.panes[pane]
}

// hdsProbeManagedAlert checks /api/boards/by-pane/<pane> and
// /api/herdr/workspaces when a non-urgent alert arrives for a pane not yet in
// the local cache, so followed board cards and TaskWatches panes are muted
// even if the Boards page was never opened. Returns true when delivery is
// deferred to the async probe callback.
func (a *App) hdsProbeManagedAlert(al herdr.Alert) bool {
	mute, keep := a.leadSettingOn(leadMutePath), a.leadSettingOn(leadNeedsYouPath)
	if !mute || (al.NeedsYou && keep) || al.PaneID == "" || a.hds.reg == nil {
		return false
	}
	host := hdsManagedHost(al.HostID)
	now := time.Now()
	key := host + "\x00" + al.PaneID
	boardFresh := false
	if ent, ok := a.hds.managed.boardFollow[key]; ok && now.Sub(ent.at) < hdsManagedCacheTTL {
		boardFresh = true
	}
	watchFresh := false
	if wh, ok := a.hds.managed.watched[host]; ok && now.Sub(wh.at) < hdsManagedCacheTTL {
		watchFresh = true
	}
	if boardFresh && watchFresh {
		return false
	}
	be := a.bdBackendFor(host)
	if be == nil {
		return false
	}
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	pane := al.PaneID
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, hdsManagedProbeTimeout)
		defer cancel()
		var gotBoard, boardFollowed bool
		if !boardFresh {
			if r, err := be.Request(ctx, http.MethodGet, bdPath("by-pane", pane), nil, nil); err == nil && r.OK {
				if bp, ok := bdByPaneDecode(r.Raw); ok {
					gotBoard = true
					boardFollowed = bp.Board != nil && bp.Board.Follow
				}
			}
		}
		var gotWatch bool
		var watched map[string]bool
		if !watchFresh {
			if r, err := be.Request(ctx, http.MethodGet, "/api/herdr/workspaces", nil, nil); err == nil && r.OK {
				if m, ok := parseHerdrWatchedPanes(r.Raw); ok {
					gotWatch = true
					watched = m
				}
			}
		}
		a.update(func() {
			ts := time.Now()
			if gotBoard {
				if a.hds.managed.boardFollow == nil {
					a.hds.managed.boardFollow = map[string]hdsManagedEntry{}
				}
				a.hds.managed.boardFollow[key] = hdsManagedEntry{followed: boardFollowed, at: ts}
			}
			if gotWatch {
				if a.hds.managed.watched == nil {
					a.hds.managed.watched = map[string]hdsWatchedHost{}
				}
				a.hds.managed.watched[host] = hdsWatchedHost{panes: watched, at: ts}
			}
			if !a.hdsHerdrOn() || !a.d1HerdrNotificationsEnabled() {
				return
			}
			if a.leadMutesHerdr(al.HostID, al.PaneID, al.NeedsYou) {
				return
			}
			a.hdsDeliverAlert(al)
		})
	}()
	return true
}

func parseHerdrWatchedPanes(raw []byte) (map[string]bool, bool) {
	var body struct {
		Workspaces []struct {
			Chats []struct {
				PaneID   string `json:"pane_id"`
				Followed bool   `json:"followed"`
			} `json:"chats"`
		} `json:"workspaces"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, false
	}
	out := map[string]bool{}
	for _, ws := range body.Workspaces {
		for _, ch := range ws.Chats {
			if ch.Followed && ch.PaneID != "" {
				out[ch.PaneID] = true
			}
		}
	}
	return out, true
}

// isLeadChildRef reports whether ref ("alma:<id>", "herdr:<pane>" or
// "herdr:<host>/<pane>") is a child of any lead but itself, as the lead
// hub last read the leads; a lead under another lead counts.
func (a *App) isLeadChildRef(ref string) bool {
	if id, ok := strings.CutPrefix(ref, "alma:"); ok {
		return a.isLeadChildThread(id)
	}
	h := a.leadHubPeek()
	if h == nil || ref == "" {
		return false
	}
	return leadHubHasChild(h, ref)
}

func leadHubHasChild(h *leadHub, ref string) bool {
	for lr, s := range h.all {
		if lr == ref {
			continue
		}
		for _, cr := range s.Children {
			if cr == ref {
				return true
			}
		}
	}
	for lr, r := range h.refs {
		if lr == ref || r == nil || r.links == nil {
			continue
		}
		for _, ch := range r.links.Children {
			if ch.Ref == ref {
				return true
			}
		}
	}
	return false
}
