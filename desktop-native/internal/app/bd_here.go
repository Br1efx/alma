package app

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// bdHereAt is where the person is: the herdr workspace (by name) and the
// folder of the conversation last shown on that computer, else the open
// chat's project folder on this one. A board follows the project it is
// opened from, so New board starts there and the Boards entry shows that
// project's board (Discord: Sloan).
type bdHereAt struct {
	ws, cwd string
	// dir: that workspace's own folder, when it has one.
	dir string
	// host: the other computer a herdr chat in the dock is on ("" for this
	// one), so the dock keeps its board apart (bdDockScope).
	host string
}

func (a *App) bdHere(st *bdState) bdHereAt {
	var h bdHereAt
	if pn := a.hds.held; pn != nil && a.hds.heldHost == st.host {
		h.cwd = pn.Cwd
		if a.hds.reg != nil {
			if s := a.hds.reg.Store(st.host); s != nil {
				for _, w := range s.State().Snapshot.Workspaces {
					if w.ID == pn.WorkspaceID || slices.Contains(w.Also, pn.WorkspaceID) {
						h.ws, h.dir = w.Label, w.Folder
						break
					}
				}
			}
		}
	}
	if h.ws == "" && h.cwd == "" && st.host == herdr.LocalHostID {
		if id, _ := a.palWorkspace(); id != "" {
			if w := a.sbWorkspace(id); w != nil {
				h.cwd = w.Path
			}
		}
	}
	return h
}

// place is New board's place: the workspace's name, else the folder.
func (h bdHereAt) place() string {
	if h.ws != "" {
		return bdSpacePlace(h.ws, h.dir)
	}
	return h.cwd
}

// bdBoardHere is the board whose place is h: by its workspace's folder, by
// the workspace's name, else by folder. When several boards belong to h,
// an active board (with To do, In progress, or Review cards) wins over an
// inactive one, then stronger place match, then most recently updated/created.
// "" when none matches.
func bdBoardHere(boards []bdBoard, h bdHereAt) string {
	bestIdx, bestTier := -1, 0
	for i, bd := range boards {
		tier := bdBoardMatchTier(bd, h)
		if tier == 0 {
			continue
		}
		if bestIdx < 0 || bdBoardBetter(bd, boards[bestIdx], tier, bestTier) {
			bestIdx, bestTier = i, tier
		}
	}
	if bestIdx < 0 {
		return ""
	}
	return boards[bestIdx].ID
}

// bdBoardHerePrefer is bdBoardHere, keeping preferred when it already
// belongs to h so returning to Boards stays on the board last viewed in
// this workspace instead of jumping to another board.
func bdBoardHerePrefer(boards []bdBoard, h bdHereAt, preferred string) string {
	if preferred != "" {
		for _, bd := range boards {
			if bd.ID == preferred && bdBoardMatchTier(bd, h) > 0 {
				return preferred
			}
		}
	}
	return bdBoardHere(boards, h)
}

// bdBestBoard picks the most active/recent board in boards, falling back to
// the first entry on ties.
func bdBestBoard(boards []bdBoard) string {
	bestIdx := -1
	for i, bd := range boards {
		if bestIdx < 0 || bdBoardBetter(bd, boards[bestIdx], 0, 0) {
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return ""
	}
	return boards[bestIdx].ID
}

// bdBoardMatchTier scores how closely bd's place matches h:
// 3 = workspace folder match, 2 = workspace name match (not another project),
// 1 = folder (cwd) match, 0 = no match.
func bdBoardMatchTier(bd bdBoard, h bdHereAt) int {
	dir := bdCleanDir(h.dir)
	if dir == "" && h.ws == "" {
		dir = bdCleanDir(h.cwd)
	}
	if dir != "" && bd.Workspace != "" && bdCleanDir(bd.SpaceDir) == dir {
		return 3
	}
	if h.ws != "" && bd.Workspace == h.ws && !bdOther(bd, h) {
		return 2
	}
	if cwd := bdCleanDir(h.cwd); cwd != "" && bd.Workspace == "" && bdCleanDir(bd.Cwd) == cwd {
		return 1
	}
	return 0
}

func bdBoardActive(bd bdBoard) bool {
	return bd.Counts.Todo+bd.Counts.Doing+bd.Counts.Review > 0
}

func bdBoardBetter(cand, best bdBoard, candTier, bestTier int) bool {
	ca, ba := bdBoardActive(cand), bdBoardActive(best)
	if ca != ba {
		return ca
	}
	if candTier != bestTier {
		return candTier > bestTier
	}
	return bdRecencyAfter(cand, best)
}

func bdParseTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func bdBoardTime(bd bdBoard) (time.Time, string) {
	tUp, okUp := bdParseTime(bd.UpdatedAt)
	tCr, okCr := bdParseTime(bd.CreatedAt)
	switch {
	case okUp && okCr:
		if tCr.After(tUp) {
			return tCr, bd.CreatedAt
		}
		return tUp, bd.UpdatedAt
	case okUp:
		return tUp, bd.UpdatedAt
	case okCr:
		return tCr, bd.CreatedAt
	default:
		if bd.CreatedAt > bd.UpdatedAt {
			return time.Time{}, bd.CreatedAt
		}
		return time.Time{}, bd.UpdatedAt
	}
}

func bdRecencyAfter(a, b bdBoard) bool {
	ta, sa := bdBoardTime(a)
	tb, sb := bdBoardTime(b)
	if !ta.IsZero() && !tb.IsZero() {
		return ta.After(tb)
	}
	if !ta.IsZero() != !tb.IsZero() {
		return !ta.IsZero()
	}
	return sa > sb
}

// bdOther: bd is of another project that only shares h's name: both folders
// are known and neither holds the other.
func bdOther(bd bdBoard, h bdHereAt) bool {
	at, dir := bdCleanDir(bd.SpaceDir), bdCleanDir(h.dir)
	return bd.Workspace == h.ws && at != "" && dir != "" && !lgUnder(at, dir) && !lgUnder(dir, at)
}

func bdCleanDir(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

// bdProjectDirs is the Alma projects' folders, for the place list.
func (a *App) bdProjectDirs() []string {
	var out []string
	for _, w := range a.sb.workspaces {
		if w.Path == "" || w.IsTemporary || w.IsWorktree || w.RemoteHostID != nil {
			continue
		}
		out = append(out, w.Path)
	}
	return out
}
