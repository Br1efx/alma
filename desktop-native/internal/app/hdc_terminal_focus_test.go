package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type hdcTermFocusRecorder struct {
	mu    sync.Mutex
	texts []string
	keys  []string
}

func (r *hdcTermFocusRecorder) textJoined() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.texts, "")
}

func newHdcTermFocusServer(t *testing.T) (*httptest.Server, *hdcTermFocusRecorder) {
	t.Helper()
	rec := &hdcTermFocusRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/api/herdr/rpc"):
			var body struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body.Method {
			case "pane.send_text":
				if txt, _ := body.Params["text"].(string); txt != "" {
					rec.mu.Lock()
					rec.texts = append(rec.texts, txt)
					rec.mu.Unlock()
				}
				_, _ = w.Write([]byte(`{"result":{"ok":true}}`))
			case "pane.send_keys":
				if ks, ok := body.Params["keys"].([]any); ok {
					rec.mu.Lock()
					for _, k := range ks {
						if s, _ := k.(string); s != "" {
							rec.keys = append(rec.keys, s)
						}
					}
					rec.mu.Unlock()
				}
				_, _ = w.Write([]byte(`{"result":{"ok":true}}`))
			case "pane.read":
				_, _ = w.Write([]byte(`{"result":{"text":"agent prompt > ","cols":100,"rows":30,"cursor":{"x":15,"y":0,"visible":true}}}`))
			default:
				_, _ = w.Write([]byte(`{"result":{}}`))
			}
		case strings.HasSuffix(r.URL.Path, "/screen"):
			_, _ = w.Write([]byte(`{"text":"agent prompt > ","cols":100,"rows":30,"cursor":{"x":15,"y":0,"visible":true}}`))
		case strings.HasSuffix(r.URL.Path, "/chat"):
			_, _ = w.Write([]byte(`{"items":[{"id":"u1","kind":"user","text":"hello"},{"id":"a1","kind":"assistant","text":"world"}],"end":10,"has_more":false}`))
		case strings.HasSuffix(r.URL.Path, "/commands"):
			_, _ = w.Write([]byte(`{"commands":[]}`))
		case strings.HasSuffix(r.URL.Path, "/models"):
			_, _ = w.Write([]byte(`{"models":[],"efforts":[]}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func waitTermText(t *testing.T, rec *hdcTermFocusRecorder, wantSub string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.textJoined(), wantSub) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for terminal text containing %q; got %q", wantSub, rec.textJoined())
}

// Regression test for #1297: switching from Alma to Herdr (via shortcut or
// route change), switching between Herdr panes, or unmounting/remounting the
// main pane (e.g. filled dock) must put keyboard focus directly on the Herdr
// Terminal view without requiring a mouse click first.
func TestHdcTerminalFocusOnSidebarSwitchReturn(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	hdcViewModeSet("terminal")
	srv, rec := newHdcTermFocusServer(t)

	a := New()
	defer a.Close()
	a.post = func(fn func()) { fn() }
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	a.settingsTree = map[string]any{"keybindings": map[string]any{"switchSidebar": "Ctrl+Shift+H"}}

	backend := herdr.NewChatBackend("local", srv.URL)
	p1 := herdr.ChatPane{ID: "p1", Agent: "claude", SessionAgent: "claude", SessionKind: "id", SessionID: "s1", Cwd: "/tmp/proj", AgentStatus: "idle"}
	p2 := herdr.ChatPane{ID: "p2", Agent: "codex", SessionAgent: "codex", SessionKind: "id", SessionID: "s2", Cwd: "/tmp/proj", AgentStatus: "idle"}
	sel1 := &hdcSel{HostID: "local", Backend: backend, Pane: p1}
	sel2 := &hdcSel{HostID: "local", Backend: backend, Pane: p2}
	curSel := sel1
	hdcTestSelect = func(app *App) *hdcSel {
		if !herdr.IsAgentsPath(app.cvRoute()) {
			return nil
		}
		return curSel
	}
	t.Cleanup(func() { hdcTestSelect = nil })

	a.current, a.cv.page = "", herdr.PaneRoute("local", "p1")
	p := theme.Light()
	almaDraft := ""
	hideMain := false
	tt := ui.NewTester(func(c *ui.Context) {
		a.hdsShortcuts(c)
		if !herdr.IsAgentsPath(a.cvRoute()) {
			a.hdcLeave()
			ui.Column(c).Fill().Children(func() {
				ui.TextAreaBase(c.Key("alma-cmp"), &almaDraft).AutoFocus().FillWidth().Height(80)
			})
			return
		}
		if hideMain {
			ui.Column(c).Fill().Children(func() {
				ui.ButtonBase(c.Key("dock-btn")).Label("Dock button").Size(100, 30)
			})
			return
		}
		a.hdcPane(c, p)
	}, 960, 640)

	// 1. Initial visit to Herdr Terminal view focuses Terminal input immediately.
	tt.Frame()
	tt.Frame()
	if !tt.Focused("Terminal input") {
		t.Fatal("initial Herdr Terminal view did not focus Terminal input")
	}
	st1 := a.hdt().screens["local|p1"]
	if st1 == nil || !st1.focused {
		t.Fatalf("expected p1 screen focused on initial visit (st1=%v)", st1)
	}

	// 2. Switch to Alma via rebound switchSidebar shortcut (Ctrl+Shift+H).
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyH)
	tt.Frame()
	if herdr.IsAgentsPath(a.cvRoute()) {
		t.Fatalf("expected switchSidebar to leave Herdr, route=%q", a.cvRoute())
	}
	if tt.Focused("Terminal input") {
		t.Fatal("Terminal input still focused after switching to Alma")
	}
	if ps := a.hdcSt().panes["local:p1"]; ps == nil || ps.screenFocused != "" {
		t.Fatalf("hdcLeave did not clear ps.screenFocused (ps=%+v)", ps)
	}

	// 3. Switch back to Herdr via Ctrl+Shift+H: focus must land on Terminal input
	// right away without clicking, and typing must reach the terminal backend.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyH)
	tt.Frame()
	if !herdr.IsAgentsPath(a.cvRoute()) {
		t.Fatalf("expected switchSidebar to return to Herdr, route=%q", a.cvRoute())
	}
	if !tt.Focused("Terminal input") || !st1.focused {
		t.Fatalf("returning to Herdr Terminal view via shortcut did not focus Terminal input (focused=%v, st1.focused=%v)",
			tt.Focused("Terminal input"), st1.focused)
	}
	tt.Type("hello-after-switch")
	waitTermText(t, rec, "hello-after-switch")

	// 4. Switch to another Herdr pane p2, then back to p1: both must auto-focus.
	curSel = sel2
	a.navigate(herdr.PaneRoute("local", "p2"))
	tt.Frame()
	tt.Frame()
	st2 := a.hdt().screens["local|p2"]
	if !tt.Focused("Terminal input") || st2 == nil || !st2.focused {
		t.Fatalf("switching to pane p2 Terminal view did not focus it (st2=%v)", st2)
	}

	curSel = sel1
	a.navigate(herdr.PaneRoute("local", "p1"))
	tt.Frame()
	tt.Frame()
	if !tt.Focused("Terminal input") || !st1.focused {
		t.Fatalf("returning to pane p1 Terminal view did not focus it (st1.focused=%v)", st1.focused)
	}
	tt.Type("back-on-p1")
	waitTermText(t, rec, "back-on-p1")

	// 5. Unmount/remount main pane without hdcLeave (e.g. filled dock or fullscreen
	// remote screen): remounting must still restore focus to Terminal input.
	hideMain = true
	tt.Frame()
	if tt.Focused("Terminal input") {
		t.Fatal("Terminal input unexpectedly stayed focused while hidden")
	}
	hideMain = false
	tt.Frame()
	tt.Frame()
	if !tt.Focused("Terminal input") || !st1.focused {
		t.Fatalf("remounting Herdr Terminal view after hide did not refocus it (st1.focused=%v)", st1.focused)
	}
}

func TestHdcTerminalFocusAfterWindowBlurAndRefocus(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	hdcViewModeSet("terminal")
	srv, rec := newHdcTermFocusServer(t)

	a := New()
	defer a.Close()
	a.post = func(fn func()) { fn() }
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})

	backend := herdr.NewChatBackend("local", srv.URL)
	p1 := herdr.ChatPane{ID: "p1", Agent: "claude", SessionAgent: "claude", SessionKind: "id", SessionID: "s1", Cwd: "/tmp/proj", AgentStatus: "idle"}
	sel1 := &hdcSel{HostID: "local", Backend: backend, Pane: p1}
	hdcTestSelect = func(app *App) *hdcSel {
		if !herdr.IsAgentsPath(app.cvRoute()) {
			return nil
		}
		return sel1
	}
	t.Cleanup(func() { hdcTestSelect = nil })

	a.current, a.cv.page = "", herdr.PaneRoute("local", "p1")
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		if !herdr.IsAgentsPath(a.cvRoute()) {
			a.hdcLeave()
			ui.Box(c).Fill()
			return
		}
		a.hdcPane(c, p)
	}, 960, 640)

	tt.Frame()
	tt.Frame()
	st1 := a.hdt().screens["local|p1"]
	if st1 == nil || !st1.focused {
		t.Fatalf("expected p1 focused initially (st1=%v)", st1)
	}

	// Window blurs (e.g. Wayland focus-out) then regains focus (focus-in):
	// terminal must regain keyboard focus without needing a mouse click.
	tt.SetFocused(false)
	tt.Frame()
	if st1.focused {
		t.Fatal("st1.focused should be false while window is blurred")
	}
	tt.SetFocused(true)
	tt.Frame()
	if !tt.Focused("Terminal input") || !st1.focused {
		t.Fatalf("window refocus did not restore terminal focus (focused=%v, st1.focused=%v)",
			tt.Focused("Terminal input"), st1.focused)
	}
	tt.Type("after-blur-refocus")
	waitTermText(t, rec, "after-blur-refocus")

	// Switching from Alma to Herdr while window is inactive (Wayland focus-order
	// edge case) and then activating the window must still land focus on terminal.
	a.navigate("")
	tt.Frame()
	tt.SetFocused(false)
	tt.Frame()
	a.navigate(herdr.PaneRoute("local", "p1"))
	tt.Frame()
	tt.SetFocused(true)
	tt.Frame()
	if !tt.Focused("Terminal input") || !st1.focused {
		t.Fatalf("switch while blurred + refocus did not focus terminal (focused=%v, st1.focused=%v)",
			tt.Focused("Terminal input"), st1.focused)
	}
	tt.Type("after-inactive-switch")
	waitTermText(t, rec, "after-inactive-switch")
}

func TestHdcTerminalFocusHeldSidebarAndChatUnchanged(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	hdcViewModeSet("terminal")
	srv, _ := newHdcTermFocusServer(t)

	a := New()
	defer a.Close()
	a.post = func(fn func()) { fn() }
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	a.settingsTree = map[string]any{
		"ui":          map[string]any{"sidebarMergeAgents": true},
		"keybindings": map[string]any{"switchSidebar": "Ctrl+Shift+H"},
	}

	backend := herdr.NewChatBackend("local", srv.URL)
	p1 := herdr.ChatPane{ID: "p1", Agent: "claude", SessionAgent: "claude", SessionKind: "id", SessionID: "s1", Cwd: "/tmp/proj", AgentStatus: "idle"}
	sel1 := &hdcSel{HostID: "local", Backend: backend, Pane: p1}
	hdcTestSelect = func(*App) *hdcSel { return sel1 }
	t.Cleanup(func() { hdcTestSelect = nil })

	a.current, a.cv.page = "", herdr.PaneRoute("local", "p1")
	a.hds.mergeStay = true

	p := theme.Light()
	otherText := ""
	tt := ui.NewTester(func(c *ui.Context) {
		a.hdsShortcuts(c)
		ui.Row(c).Fill().Children(func() {
			ui.TextInputBase(c.Key("side-search"), &otherText).Label("Side search").Width(160).Height(28)
			a.hdcPane(c, p)
		})
	}, 960, 640)

	tt.Frame()
	tt.Frame()
	st1 := a.hdt().screens["local|p1"]
	if st1 == nil || !st1.focused {
		t.Fatalf("expected terminal focused initially (st1=%v)", st1)
	}

	// Clicking another focusable control while staying on the same Terminal view
	// must NOT be overridden on subsequent frames.
	if err := tt.Click("Side search"); err != nil {
		t.Fatalf("click Side search: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.Focused("Side search") || st1.focused {
		t.Fatalf("terminal stole focus back from Side search (side=%v, term=%v)",
			tt.Focused("Side search"), st1.focused)
	}

	// Releasing held Alma sidebar via switchSidebar while Terminal is mounted
	// focuses the shown Terminal view.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyH)
	tt.Frame()
	tt.Frame()
	if a.hds.mergeStay {
		t.Fatal("expected switchSidebar to clear mergeStay")
	}
	if !tt.Focused("Terminal input") || !st1.focused {
		t.Fatalf("releasing held Alma sidebar did not focus shown terminal (focused=%v, st1.focused=%v)",
			tt.Focused("Terminal input"), st1.focused)
	}

	// chatComposerFocus (F6 / focusInput) in Terminal view focuses Terminal input.
	if err := tt.Click("Side search"); err != nil {
		t.Fatalf("click Side search again: %v", err)
	}
	tt.Frame()
	a.chatComposerFocus()
	tt.Frame()
	if !tt.Focused("Terminal input") || !st1.focused {
		t.Fatalf("chatComposerFocus in Terminal view did not focus terminal (focused=%v, st1.focused=%v)",
			tt.Focused("Terminal input"), st1.focused)
	}

	// Switching to Chat view clears screenFocused/screenFrame and focuses the Chat
	// composer; chatComposerFocus in Chat view focuses the Chat draft, not terminal.
	ps := a.hdcSt().panes["local:p1"]
	a.hdcSetPaneMode(sel1, ps, "chat", true)
	for range 5 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	if ps.shown != "chat" || ps.screenFocused != "" || ps.screenFrame != 0 {
		t.Fatalf("Chat view did not clear screen focus tracking: ps=%+v", ps)
	}
	if st1.focusReq {
		t.Fatal("terminal focusReq should not be set in Chat view")
	}
	a.chatComposerFocus()
	d := a.hdcSt().draft("local:p1")
	if !d.focus {
		t.Fatal("chatComposerFocus in Chat view did not request composer focus")
	}
	if st1.focusReq {
		t.Fatal("chatComposerFocus in Chat view unexpectedly requested terminal focus")
	}
}
