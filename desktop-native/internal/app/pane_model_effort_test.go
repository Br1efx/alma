package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestParseSnapshotPaneModelAndEffort(t *testing.T) {
	snap := herdr.ParseSnapshotJSON([]byte(`{
		"workspaces":[{"workspace_id":"w1","label":"alma"}],
		"tabs":[{"tab_id":"t1","workspace_id":"w1","number":1,"label":"Tab 1"}],
		"panes":[
			{"pane_id":"hc:t1","workspace_id":"w1","tab_id":"t1","agent":"agy","agent_status":"working","agent_model":"gemini-4-carbon","agent_effort":"high"},
			{"pane_id":"hc:t2","workspace_id":"w1","tab_id":"t1","agent":"agy","agent_status":"idle","agent_model":"gemini-pro-orchestrator-neon"}
		]
	}`))
	p1 := snap.FindPane("hc:t1")
	if p1 == nil || p1.AgentModel != "gemini-4-carbon" || p1.AgentEffort != "high" {
		t.Fatalf("p1 = %+v", p1)
	}
	p2 := snap.FindPane("hc:t2")
	if p2 == nil || p2.AgentModel != "gemini-pro-orchestrator-neon" || p2.AgentEffort != "" {
		t.Fatalf("p2 = %+v", p2)
	}
}

func TestBoardChatRowShowsModelAndEffort(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/herdr/info":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"online":true}`))
		case "/ws/herdr":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"snapshot","snapshot":{
				"workspaces":[{"workspace_id":"w1","label":"alma"}],
				"tabs":[{"tab_id":"t1","workspace_id":"w1","number":1,"label":"Tab 1"}],
				"panes":[{"pane_id":"hc:t1","workspace_id":"w1","tab_id":"t1","agent":"claude","agent_status":"working","agent_model":"claude-opus-5-5","agent_effort":"high"}]
			}}`))
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	a.hds.reg = herdr.NewRegistry(srv.URL, hdmRemote(), hdsPrefs{})
	store := a.hds.reg.Store(herdr.LocalHostID)
	store.Start()
	defer store.Stop()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if pn := store.State().Snapshot.FindPane("hc:t1"); pn != nil && pn.AgentModel != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pn := store.State().Snapshot.FindPane("hc:t1"); pn == nil || pn.AgentModel != "claude-opus-5-5" {
		t.Fatalf("snapshot pane not loaded: %+v", pn)
	}

	cd := &bdCard{
		ID: "c1",
		Chat: &bdChat{
			PaneID:    "hc:t1",
			Workspace: "alma",
			Agent:     "claude",
			Status:    "working",
			Title:     "Fix test",
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(500).Children(func() {
			a.bdChatRow(c, theme.Light(), cd)
		})
	}, 600, 120)
	tt.Frame()
	if !tt.HasText("Working · Opus 5.5 · High") {
		t.Fatalf("bdChatRow missing model & effort: %q", tt.Texts())
	}
}

func TestSidebarRowTooltipShowsModelAndEffort(t *testing.T) {
	if got := hdsPaneModelTip("claude-opus-5-5", "high"); got != "Model: Opus 5.5 · High" {
		t.Fatalf("hdsPaneModelTip(claude) = %q", got)
	}
	if got := hdsPaneModelTip("gemini-pro-orchestrator-neon", ""); got != "Model: gemini-pro-orchestrator-neon" {
		t.Fatalf("hdsPaneModelTip(orch) = %q", got)
	}
	if got := hdsPaneModelTip("", ""); got != "" {
		t.Fatalf("hdsPaneModelTip(empty) = %q", got)
	}

	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.Close()
	cv := herdr.Conversation{
		Tab:   herdr.Tab{ID: "t1", WorkspaceID: "w1", Number: 1, Label: "Tab 1"},
		Pane:  herdr.Pane{ID: "hc:t1", WorkspaceID: "w1", TabID: "t1", Agent: "claude", AgentStatus: herdr.StatusIdle, AgentModel: "claude-opus-5-5", AgentEffort: "xhigh"},
		Title: "Review PR",
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(300).Children(func() {
			a.hdsRowFoldable(c, theme.Light(), hdsSel{}, cv, "alma", false, false, false, time.Now().UnixMilli(), nil, false)
		})
	}, 400, 120)
	tt.Frame()
	// Hover the row so the tooltip is drawn.
	tt.Move(100, 16)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	joined := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(joined, "Model: Opus 5.5 · Extra high") {
		t.Fatalf("sidebar hover tooltip missing model & effort: %q", joined)
	}
}

func TestHdcModelPickersPrefillFromSnapshotBeforeChatLoads(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.Close()
	p := theme.Light()

	pane := herdr.ChatPane{ID: "hc:t1", Agent: "claude", Cwd: "/w", AgentStatus: "idle"}
	ps := &hdcPaneSt{
		sel: &hdcSel{
			HostID:  "local",
			Backend: herdr.NewChatBackend("local", "http://127.0.0.1:1"),
			Pane:    pane,
			Raw: herdr.Pane{
				ID:          "hc:t1",
				Agent:       "claude",
				AgentModel:  "claude-opus-5-5",
				AgentEffort: "high",
			},
		},
	}
	d := &hdcDraft{}
	// Simulate frame 0: /api/herdr/models has not filled CurrentModel and /api/herdr/chat has not returned st yet.
	d.picker.askFor, d.picker.askAt = "local\x00claude\x00/w", time.Now()
	var st *herdr.AgentSettings
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Width(600).Children(func() {
			a.hdcModelPickers(c, p, ps, d, pane, st, func() {}, nil, func(string) {})
		})
	}, 700, 100)
	tt.Frame()
	if !tt.HasText("Opus 5.5") || !tt.HasText("High") || tt.HasText("Model") {
		t.Fatalf("frame-0 prefill flashed Model or missed snapshot values: %q", tt.Texts())
	}

	// Once /api/herdr/chat arrives with authoritative AgentSettings, st overrides the snapshot prefill.
	st = &herdr.AgentSettings{Model: "claude-sonnet-5-5", Effort: "low"}
	tt.Frame()
	if !tt.HasText("Sonnet 5.5") || !tt.HasText("Low") || tt.HasText("Opus 5.5") {
		t.Fatalf("loaded AgentSettings did not override snapshot prefill: %q", tt.Texts())
	}
}
