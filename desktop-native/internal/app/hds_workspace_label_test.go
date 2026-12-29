package app

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// TestHdsWorkspaceLabelByStatus verifies that Herdr conversation rows show
// their workspace label when viewing All workspaces sorted by status, and omit
// it when filtered to one workspace, grouped by workspace, or on a host with
// only one workspace (#817).
func TestHdsWorkspaceLabelByStatus(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	now := time.Now()
	nowMs := now.UnixMilli()

	makeSnap := func(twoSpaces bool) herdr.Snapshot {
		ws := []herdr.Workspace{
			{ID: "w1", Label: "alpha-proj", Folder: "/src/alpha"},
		}
		if twoSpaces {
			ws = append(ws, herdr.Workspace{ID: "w2", Label: "beta-proj", Folder: "/src/beta"})
		}
		w2 := "w1"
		if twoSpaces {
			w2 = "w2"
		}
		tabs := []herdr.Tab{
			{ID: "t1", WorkspaceID: "w1", Number: 1, Label: "Ask approval", AgentStatus: herdr.StatusBlocked},
			{ID: "t2", WorkspaceID: w2, Number: 2, Label: "Build release", AgentStatus: herdr.StatusWorking},
			{ID: "t3", WorkspaceID: w2, Number: 3, Label: "Fix typo", AgentStatus: herdr.StatusIdle},
			{ID: "t4", WorkspaceID: "w1", Number: 4, Label: "Snoozed job", AgentStatus: herdr.StatusBlocked},
		}
		panes := []herdr.Pane{
			{ID: "p1", TabID: "t1", WorkspaceID: "w1", Agent: "claude", AgentStatus: herdr.StatusBlocked, Title: "Ask approval", LastActive: nowMs - 2*60*1000},
			{ID: "p2", TabID: "t2", WorkspaceID: w2, Agent: "codex", AgentStatus: herdr.StatusWorking, Title: "Build release", LastActive: nowMs - 3*60*1000},
			{ID: "p3", TabID: "t3", WorkspaceID: w2, Agent: "claude", AgentStatus: herdr.StatusIdle, Title: "Fix typo", LastActive: nowMs - 10*60*1000},
			{
				ID: "p4", TabID: "t4", WorkspaceID: "w1", Agent: "claude", AgentStatus: herdr.StatusBlocked, Title: "Snoozed job",
				LastActive:      nowMs - 20*60*1000,
				ScheduledResume: &herdr.PaneScheduledResume{SendAt: nowMs + 30*60*1000, Reason: "manual"},
			},
		}
		return herdr.Snapshot{Workspaces: ws, Tabs: tabs, Panes: panes}
	}

	buildList := func(snap herdr.Snapshot, byWorkspace bool, pickWS string) *ui.Tester {
		t.Helper()
		store := herdr.NewStore(&herdr.Backend{HostID: herdr.LocalHostID})
		a, _ := tlApp(4, 0)
		a.hds.foldedRead = true
		a.hds.byWorkspace = byWorkspace
		if pickWS != "" {
			a.hds.projects = map[string]string{herdr.LocalHostID: pickWS}
		}
		p := theme.Light()
		sel := hdsSel{
			Host:     &herdr.Host{ID: herdr.LocalHostID},
			Store:    store,
			Activity: herdr.NewActivity(store, nil),
			State: herdr.State{
				Connected:   true,
				Live:        true,
				HerdrOnline: true,
				Available:   herdr.AvailYes,
				Snapshot:    snap,
				Seq:         1,
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			a.ux3Begin()
			ui.Column(c).Size(280, 700).Background(p.Sidebar).Children(func() { a.hdsNav(c, p, sel) })
		}, 280, 700)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		return tt
	}

	hasTagOnSameLine := func(tt *ui.Tester, title, wsLabel string) bool {
		t.Helper()
		titleRects := tt.FindAll(title)
		wsRects := tt.FindAll(wsLabel)
		for _, tr := range titleRects {
			for _, wr := range wsRects {
				if wr.X >= tr.X+tr.W-1 && math.Abs(float64(wr.Y-tr.Y)) < 10 {
					return true
				}
			}
		}
		return false
	}

	// 1. All view + sorted by status: Needs you, Working, Today, and Snoozed rows all show their workspace label.
	tt := buildList(makeSnap(true), false, "")
	for _, tc := range []struct {
		title string
		ws    string
	}{
		{"Ask approval", "alpha-proj"},
		{"Build release", "beta-proj"},
		{"Fix typo", "beta-proj"},
		{"Snoozed job", "alpha-proj"},
	} {
		if !hasTagOnSameLine(tt, tc.title, tc.ws) {
			t.Errorf("All + status view: expected workspace label %q beside %q; texts=%q", tc.ws, tc.title, tt.Texts())
		}
	}

	// 2. Filtered to a single workspace: rows omit the redundant workspace label.
	ttFiltered := buildList(makeSnap(true), false, "w2")
	for _, title := range []string{"Build release", "Fix typo"} {
		if hasTagOnSameLine(ttFiltered, title, "beta-proj") {
			t.Errorf("filtered workspace view: unexpected workspace label beside %q", title)
		}
	}

	// 3. Grouped by workspace: rows under workspace headers omit the redundant workspace label.
	ttByWS := buildList(makeSnap(true), true, "")
	for _, tc := range []struct {
		title string
		ws    string
	}{
		{"Build release", "beta-proj"},
		{"Fix typo", "beta-proj"},
	} {
		if hasTagOnSameLine(ttByWS, tc.title, tc.ws) {
			t.Errorf("group-by-workspace view: unexpected duplicate workspace label %q beside %q", tc.ws, tc.title)
		}
	}
	// Needs you sits above workspace headers, so in All view it still names its workspace.
	if !hasTagOnSameLine(ttByWS, "Ask approval", "alpha-proj") {
		t.Errorf("group-by-workspace view: Needs you row should still name its workspace")
	}

	// 4. Single-workspace host: rows omit the redundant lone workspace label.
	ttSingle := buildList(makeSnap(false), false, "")
	for _, title := range []string{"Ask approval", "Build release", "Fix typo", "Snoozed job"} {
		if hasTagOnSameLine(ttSingle, title, "alpha-proj") {
			t.Errorf("single-workspace host: unexpected workspace label beside %q", title)
		}
	}
}

// TestHdsRowWorkspaceLabelLayout verifies the inline workspace tag keeps single-line
// row height, stays inside the row at narrow sidebar widths, and does not push
// trailing status or hover action buttons past the row's right edge.
func TestHdsRowWorkspaceLabelLayout(t *testing.T) {
	p := theme.Light()
	now := time.Now().UnixMilli()
	tab := herdr.Tab{ID: "t1", WorkspaceID: "w1", Number: 1, Label: "Investigate long conversation title truncation"}
	pane := herdr.Pane{ID: "p1", TabID: "t1", WorkspaceID: "w1", Agent: "claude", SessionID: "s1", AgentStatus: herdr.StatusIdle}
	cv := herdr.Conversation{Tab: tab, Pane: pane, Title: tab.Label, Key: "t1", Time: now - 5*60*1000}
	sel := hdsSel{
		Host: &herdr.Host{ID: "h"},
		State: herdr.State{
			CanArchive: true,
			Snapshot: herdr.Snapshot{
				Workspaces: []herdr.Workspace{
					{ID: "w1", Label: "very-long-workspace-name-for-testing"},
					{ID: "w2", Label: "other"},
				},
				Tabs:  []herdr.Tab{tab},
				Panes: []herdr.Pane{pane},
			},
		},
	}

	measure := func(width int, showProject, hover bool) (rowH, rowRight, tagRight, endRight float32, hasTag bool) {
		a := &App{ctx: context.Background()}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).FillWidth().FillHeight().Padding(8, 8).Background(p.Background).Children(func() {
				a.hdsRow(c, p, sel, cv, "very-long-workspace-name-for-testing", showProject, false, false, now)
			})
		}, width, 60)
		tt.Frame()
		if hover {
			tt.Move(float32(width)/2, 24)
			for range 20 {
				tt.Frame()
				tt.Advance(16 * time.Millisecond)
			}
		}
		var row ui.Rect
		for _, r := range tt.FindAll(cv.Title) {
			if r.W > row.W {
				row = r
			}
		}
		tag, ok := tt.Find("very-long-workspace-name-for-testing")
		endLabel := hdsShortTime(cv.Time, now)
		if hover {
			endLabel = "Delete"
		}
		end, okEnd := tt.Find(endLabel)
		if !okEnd {
			t.Fatalf("width=%d showProject=%v hover=%v: missing trailing %q in %q", width, showProject, hover, endLabel, tt.Texts())
		}
		return row.H, row.X + row.W, tag.X + tag.W, end.X + end.W, ok
	}

	baseH, _, _, _, hasTag := measure(260, false, false)
	if hasTag {
		t.Fatal("expected no workspace tag when showProject is false")
	}
	for _, w := range []int{220, 256, 280} {
		for _, hover := range []bool{false, true} {
			h, rowRight, tagRight, endRight, ok := measure(w, true, hover)
			if !ok {
				t.Fatalf("width=%d hover=%v: missing workspace tag", w, hover)
			}
			if math.Abs(float64(h-baseH)) > 0.5 {
				t.Errorf("width=%d hover=%v: row height %.1f changed from single-line %.1f", w, hover, h, baseH)
			}
			if endRight > rowRight+0.5 {
				t.Errorf("width=%d hover=%v: trailing element right %.1f exceeds row right %.1f", w, hover, endRight, rowRight)
			}
			if tagRight > endRight {
				t.Errorf("width=%d hover=%v: workspace tag right %.1f overlaps trailing right %.1f", w, hover, tagRight, endRight)
			}
		}
	}

	// Muted row with workspace tag keeps both the mute icon and the workspace tag on one line.
	a := &App{ctx: context.Background()}
	ttMuted := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().FillHeight().Padding(8, 8).Background(p.Background).Children(func() {
			a.hdsRow(c, p, sel, cv, "alpha-proj", true, false, true, now)
		})
	}, 260, 60)
	ttMuted.Frame()
	if _, ok := ttMuted.Find("alpha-proj"); !ok {
		t.Fatalf("muted row missing workspace tag: %q", ttMuted.Texts())
	}
	if _, ok := ttMuted.Find("Muted"); !ok {
		t.Fatalf("muted row missing mute icon: %q", ttMuted.Texts())
	}
}

// TestHdsUnitChildWorkspaceLabel verifies same-workspace nested children omit a
// duplicate workspace tag while a cross-workspace child shows its own workspace.
func TestHdsUnitChildWorkspaceLabel(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	p := theme.Light()
	now := time.Now().UnixMilli()
	lead := herdr.Conversation{
		Tab:   herdr.Tab{ID: "t1", WorkspaceID: "w1", Label: "Lead task"},
		Pane:  herdr.Pane{ID: "p1", TabID: "t1", WorkspaceID: "w1", Agent: "claude", AgentStatus: herdr.StatusWorking, Title: "Lead task"},
		Title: "Lead task",
		Key:   "t1",
		Time:  now,
	}
	sameKid := herdr.Conversation{
		Tab:   herdr.Tab{ID: "t1", WorkspaceID: "w1", Label: "Same workspace worker"},
		Pane:  herdr.Pane{ID: "p2", TabID: "t1", WorkspaceID: "w1", Parent: "p1", Agent: "codex", AgentStatus: herdr.StatusWorking, Title: "Same workspace worker"},
		Title: "Same workspace worker",
		Key:   "t1/p2",
		Time:  now,
	}
	otherKid := herdr.Conversation{
		Tab:   herdr.Tab{ID: "t2", WorkspaceID: "w2", Label: "Other workspace worker"},
		Pane:  herdr.Pane{ID: "p3", TabID: "t2", WorkspaceID: "w2", Agent: "codex", AgentStatus: herdr.StatusWorking, Title: "Other workspace worker"},
		Title: "Other workspace worker",
		Key:   "t2",
		Under: "t1",
		Time:  now,
	}
	sel := hdsSel{
		Host: &herdr.Host{ID: herdr.LocalHostID},
		State: herdr.State{
			Snapshot: herdr.Snapshot{
				Workspaces: []herdr.Workspace{
					{ID: "w1", Label: "alpha-proj"},
					{ID: "w2", Label: "beta-proj"},
				},
				Tabs:  []herdr.Tab{lead.Tab, otherKid.Tab},
				Panes: []herdr.Pane{lead.Pane, sameKid.Pane, otherKid.Pane},
			},
		},
	}
	a := &App{ctx: context.Background()}
	u := hdsUnit{Lead: lead, Kids: []herdr.Conversation{sameKid, otherKid}}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Size(280, 200).Padding(8, 8).Background(p.Background).Children(func() {
			a.hdsUnitRows(c, p, sel, u, "alpha-proj", true, "", now, false)
		})
	}, 280, 200)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()

	if n := len(tt.FindAll("alpha-proj")); n != 1 {
		t.Fatalf("expected alpha-proj once (lead only, not repeated on same-workspace child), got %d in %q", n, tt.Texts())
	}
	if n := len(tt.FindAll("beta-proj")); n != 1 {
		t.Fatalf("expected beta-proj once (on cross-workspace child), got %d in %q", n, tt.Texts())
	}
}
