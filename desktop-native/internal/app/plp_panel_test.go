package app

import (
	"context"
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const plpTestSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" fill="currentColor"/></svg>`

func plpEvent(typ string, data any) api.Event {
	raw, _ := json.Marshal(data)
	return api.Event{Type: typ, Data: raw}
}

func plpPanels(ps ...api.BrPlPanel) api.Event {
	return plpEvent("plugin_panels_update", map[string]any{"panels": ps})
}

func plpSettle(tt *ui.Tester) {
	for range 4 {
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
	}
	tt.Frame()
}

var plpNotes = api.BrPlPanel{ID: "p:notes", PluginID: "p", Title: "Field notes", Icon: plpTestSVG, HTML: "<p>1</p>", Instance: "i1"}

// A panel opens the dock on a tab of its own, and takes the dock with it
// when it closes, as nothing else was open there.
func TestPlpPanelOpensAndClosesTheDock(t *testing.T) {
	a, tt := dockAnimApp(t)
	s := a.artS()
	a.f2PlHandle(a.ctx, &brPlChannel{shown: map[string]bool{}}, plpPanels(plpNotes))
	plpSettle(tt)
	if tt.HasText("Field notes") || s.open {
		t.Fatal("a panel that was never shown has a tab")
	}
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	if !s.open || s.tab != "plugin:p:notes" || !tt.HasText("Field notes") {
		t.Fatalf("not shown: open %v, tab %q, texts %q", s.open, s.tab, tt.Texts())
	}
	if len(a.plp.webs) != 1 {
		t.Fatalf("%d pages", len(a.plp.webs))
	}
	pw := a.plp.webs["p:notes"]

	// Shown again: it stays. Toggled: it closes, and its tab with it.
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	if !s.open {
		t.Fatal("a second show closed it")
	}
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes", "toggle": true}))
	tt.Frame()
	if s.open || s.tab != "plugin:p:notes" {
		t.Fatalf("open %v, tab %q: the dock should slide away with the panel on it", s.open, s.tab)
	}
	plpSettle(tt)
	if s.tab != artTabOutputs || len(s.pluginTabs) != 0 {
		t.Fatalf("tab %q, plugin tabs %v after it closed", s.tab, s.pluginTabs)
	}
	if a.plp.webs["p:notes"] != pw || pw.w.gone {
		t.Fatal("closing the tab dropped the page")
	}
}

// With the dock open on something else, closing a panel goes back to that.
func TestPlpPanelGoesBackToTheTabBefore(t *testing.T) {
	a, tt := dockAnimApp(t)
	s := a.artS()
	a.artOpen(artTabOutputs)
	plpSettle(tt)
	a.plpHandle(plpPanels(plpNotes))
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	if s.tab != "plugin:p:notes" {
		t.Fatalf("tab %q", s.tab)
	}
	a.plpHandle(plpEvent("plugin_panel_hide", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	if !s.open || s.tab != artTabOutputs || tt.HasText("Field notes") {
		t.Fatalf("open %v, tab %q", s.open, s.tab)
	}

	// A right click, where the tabs are icons.
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	if err := tt.RightClick("Field notes"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Close tab"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	plpSettle(tt)
	if !s.open || s.tab != artTabOutputs {
		t.Fatalf("after the menu: open %v, tab %q", s.open, s.tab)
	}

	// The close button, where the tabs have names.
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	tt.SetSize(2200, 900)
	s.width = 1200
	plpSettle(tt)
	if err := tt.Click("Close tab"); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
	plpSettle(tt)
	if !s.open || s.tab != artTabOutputs {
		t.Fatalf("after the close button: open %v, tab %q", s.open, s.tab)
	}
}

// The new-chat page has no dock: a toast says so, and the panel is there
// once a conversation is.
func TestPlpPanelWithoutAConversation(t *testing.T) {
	a, tt := dockAnimApp(t)
	a.current = ""
	plpSettle(tt)
	a.plpHandle(plpPanels(plpNotes))
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	tt.Frame()
	if a.artS().open {
		t.Fatal("the dock opened with no conversation")
	}
	found := false
	for _, s := range tt.Texts() {
		found = found || strings.Contains(s, "Field notes")
	}
	if !found {
		t.Fatalf("no word of it: %q", tt.Texts())
	}
}

// A hello after the socket dropped brings the same list: the page stays. A
// panel made anew or with another page loads, and one that is gone goes.
func TestPlpPanelReconcile(t *testing.T) {
	a, tt := dockAnimApp(t)
	s := a.artS()
	show := func() {
		a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
		plpSettle(tt)
	}
	a.plpHandle(plpPanels(plpNotes))
	show()
	pw := a.plp.webs["p:notes"]
	if pw.gen != 1 {
		t.Fatalf("loaded %d times", pw.gen)
	}
	a.f2PlClosed(&brPlChannel{})
	a.plpHandle(plpPanels(plpNotes))
	plpSettle(tt)
	if pw.gen != 1 || s.tab != "plugin:p:notes" {
		t.Fatalf("the same panel: gen %d, tab %q", pw.gen, s.tab)
	}
	next := plpNotes
	next.Title = "Renamed"
	a.plpHandle(plpPanels(next))
	plpSettle(tt)
	if pw.gen != 1 || !tt.HasText("Renamed") {
		t.Fatalf("a new title: gen %d, texts %q", pw.gen, tt.Texts())
	}
	next.HTML = "<p>2</p>"
	a.plpHandle(plpPanels(next))
	next.Instance = "i2"
	a.plpHandle(plpPanels(next))
	if pw.gen != 3 || !strings.Contains(pw.w.src, "<p>2</p>") {
		t.Fatalf("a new page and a new panel: gen %d", pw.gen)
	}
	a.plpHandle(plpPanels())
	plpSettle(tt)
	if !pw.w.gone || len(a.plp.webs) != 0 || len(a.plp.tabs) != 0 || s.tab == "plugin:p:notes" || s.open {
		t.Fatalf("gone: page %v, webs %d, tabs %v, tab %q, open %v", pw.w.gone, len(a.plp.webs), a.plp.tabs, s.tab, s.open)
	}
}

// Messages wait for a page to be there and to answer, in order, and those
// for a document replaced since are dropped with it.
func TestPlpPanelMessagesWait(t *testing.T) {
	a, tt := dockAnimApp(t)
	msg := func(v any) {
		a.plpHandle(plpEvent("plugin_panel_message", map[string]any{"id": "p:notes", "message": v}))
	}
	a.plpHandle(plpPanels(plpNotes))
	for i := range plpWaitMax + 5 {
		msg(i)
	}
	msg(nil)
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	pw := a.plp.webs["p:notes"]
	if len(pw.wait) != plpWaitMax || string(pw.wait[0]) != "6" || string(pw.wait[plpWaitMax-1]) != "null" || len(a.plp.wait) != 0 {
		t.Fatalf("%d waiting, first %s, last %s, left %d", len(pw.wait), pw.wait[0], pw.wait[len(pw.wait)-1], len(a.plp.wait))
	}
	if pw.answered(7) || pw.ready {
		t.Fatal("another document answered for this one")
	}
	if !pw.answered(1) || !pw.ready || len(pw.wait) != 0 || len(pw.out) != plpWaitMax {
		t.Fatalf("ready %v, %d waiting, %d on their way", pw.ready, len(pw.wait), len(pw.out))
	}
	msg("x")
	if len(pw.out) != plpWaitMax+1 {
		t.Fatalf("%d on their way", len(pw.out))
	}
	next := plpNotes
	next.HTML = "<p>2</p>"
	a.plpHandle(plpPanels(next))
	msg("y")
	if pw.ready || len(pw.out) != 0 || len(pw.wait) != 1 {
		t.Fatalf("after a new page: ready %v, %d on their way, %d waiting", pw.ready, len(pw.out), len(pw.wait))
	}
}

// A prompt app's window has a channel of its own, and no dock.
func TestPlpPanelNotInAPromptApp(t *testing.T) {
	a, _ := liveApp()
	a.plp.off = true
	a.plpHandle(plpPanels(plpNotes))
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	if len(a.plp.panels) != 0 || a.artS().open {
		t.Fatal("it took the panel")
	}
}

// A dock whose saved tab is a panel that isn't there shows a tab that is.
func TestPlpPanelTabRememberedFromBefore(t *testing.T) {
	a, tt := dockAnimApp(t)
	s := a.artS()
	s.tab = "plugin:p:gone"
	a.artSetOpen(true)
	plpSettle(tt)
	if s.tab != artTabFiles && s.tab != artTabOutputs {
		t.Fatalf("tab %q", s.tab)
	}
}

// The dock's session from before the relaunch comes back once the workspace
// is bound: behind a panel already on screen, not in its place.
func TestPlpPanelStaysThroughTheSessionResume(t *testing.T) {
	a, tt := dockAnimApp(t)
	s := a.artS()
	was := c1ArtReadSessions()
	defer artPrefSet(c1ArtSessionsKey, was)
	artPrefSet(c1ArtSessionsKey, map[string]c1ArtDockSession{a.current: {WorkspaceID: "ws1", ActiveTab: artTabTerminal}})
	delete(a.c1Art().touched, a.current)

	a.plpHandle(plpPanels(plpNotes))
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	a.c1ArtResume(a.current, "ws1")
	plpSettle(tt)
	if !s.open || s.tab != "plugin:p:notes" {
		t.Fatalf("open %v, tab %q: the resume took the panel's place", s.open, s.tab)
	}
	a.plpHandle(plpEvent("plugin_panel_hide", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	if !s.open || s.tab != artTabTerminal {
		t.Fatalf("open %v, tab %q, want the session's terminal", s.open, s.tab)
	}
}

func TestPlpDoc(t *testing.T) {
	for _, tc := range []struct{ name, html, before, after string }{
		{"fragment", "<p>hi</p>", "<body>\n", "\n</body>"},
		{"document", "<!DOCTYPE html><html><head lang=x><script>alma.postMessage(1)</script></head><body></body></html>", "<!DOCTYPE html><html><head lang=x>\n", "<script>alma.postMessage(1)</script></head>"},
		{"no head", "<html dir=rtl><body>x</body></html>", "<html dir=rtl>\n", "<body>x</body></html>"},
		{"doctype", "<!doctype html>\n<p>x", "<!doctype html>\n", "\n<p>x"},
		{"header", "<header>top</header>", "<body>\n", "\n</body>"},
	} {
		doc := plpDoc(tc.html, ":root{}", 3)
		bridge := strings.Index(doc, "window.alma = {")
		if bridge < 0 || strings.Count(doc, "<head") > 1+strings.Count(tc.html, "<header") || !strings.Contains(doc, "gen = 3") {
			t.Errorf("%s: %s", tc.name, doc)
		}
		if !strings.Contains(doc, tc.before) || !strings.Contains(doc, tc.after) {
			t.Errorf("%s: %q or %q not in %s", tc.name, tc.before, tc.after, doc)
		}
		if own := strings.Index(doc, "alma.postMessage(1)"); own >= 0 && own < bridge {
			t.Errorf("%s: the page's script runs before window.alma is there", tc.name)
		}
	}
}

// A toolbar button is its icon in the composer's row, on whatever the
// conversation, and stays when text items hide.
func TestPlpToolbarButton(t *testing.T) {
	a, tt := dockAnimApp(t)
	t.Cleanup(func() { qwPlSetStatusBar(nil) })
	a.brPlHandle(a.ctx, &brPlChannel{shown: map[string]bool{}}, plpEvent("plugin_statusbar_update", map[string]any{"items": []map[string]any{
		{"id": "p:button:open", "pluginId": "p", "text": "", "tooltip": "Open my panel", "command": "open#click", "alignment": "left", "visible": true, "kind": "button", "icon": plpTestSVG},
		{"id": "p:cost", "pluginId": "p", "text": "12 notes", "alignment": "left", "visible": true, "icon": plpTestSVG},
	}}))
	plpSettle(tt)
	r, ok := tt.Find("Open my panel")
	if !ok || r.W < 20 || r.W > 40 {
		t.Fatalf("button %v %v; texts %q", r, ok, tt.Texts())
	}
	tx, ok := tt.Find("12 notes")
	if !ok || tx.X < r.X+r.W {
		t.Fatalf("text item %v after the button %v", tx, r)
	}
	// Both icons are drawn, in the row's colour.
	img := tt.Image()
	if !plpInk(img, r) {
		t.Error("the button has no icon")
	}
	if !plpInk(img, ui.Rect{X: tx.X - 15, Y: tx.Y, W: 11, H: tx.H}) {
		t.Error("the text item has no icon")
	}
}

func plpInk(img *image.RGBA, r ui.Rect) bool {
	bg := img.RGBAAt(int(r.X)+1, int(r.Y)+1)
	n := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if img.RGBAAt(x, y) != bg {
				n++
			}
		}
	}
	return n > 40
}

func TestPlpSVG(t *testing.T) {
	if plpSVG("") != hdciPuzzle || plpSVG("not an svg") != hdciPuzzle {
		t.Error("no fallback")
	}
	if v := plpSVG(plpTestSVG); v == hdciPuzzle || v != plpSVG(plpTestSVG) {
		t.Error("parsed again")
	}
}

func TestPlpThemeCSS(t *testing.T) {
	l, d := theme.Light(), theme.Dark()
	if css := plpThemeCSS(l); !strings.Contains(css, "color-scheme: light;") || strings.Count(css, "--alma-") != 10 {
		t.Error(css)
	}
	if css := plpThemeCSS(d); !strings.Contains(css, "color-scheme: dark;") {
		t.Error(css)
	}
}

// A remote computer's chat connects its own /ws/plugins channel: its composer
// shows that host's status bar items and toolbar buttons (never the local
// computer's), clicking them executes against the remote host, and
// plugin_panel_show opens the remote chat's side dock.
func TestPlpRemoteHostPluginUI(t *testing.T) {
	t.Cleanup(func() { qwPlSetStatusBar(nil) })

	// Local computer has its own status bar item that must not leak into remote chats.
	qwPlSetStatusBar([]qwPlStatusItem{{
		ID: "local:st", PluginID: "local", Text: "Local status", Alignment: "left", Visible: true,
	}})

	var (
		mu      sync.Mutex
		wsConn  *websocket.Conn
		clicked []string
	)
	wsReady := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugins/ui-host":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": 2,
				"socket":  "/ws/plugins",
			})
		case "/ws/plugins":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			mu.Lock()
			wsConn = c
			mu.Unlock()
			writeFrame := func(typ string, data any) {
				b, _ := json.Marshal(map[string]any{"type": typ, "data": data})
				_ = c.Write(r.Context(), websocket.MessageText, b)
			}
			writeFrame("plugin_ui_hello", map[string]any{"version": 2})
			writeFrame("plugin_panels_update", map[string]any{
				"panels": []api.BrPlPanel{{
					ID:       "panel-repro-demo:demo",
					PluginID: "panel-repro-demo",
					Title:    "Demo Panel",
					HTML:     "<h1>Hello from remote plugin panel</h1>",
					Instance: "inst-1",
				}},
			})
			writeFrame("plugin_statusbar_update", map[string]any{
				"items": []map[string]any{
					{
						"id":        "panel-repro-demo:button:demo-btn",
						"pluginId":  "panel-repro-demo",
						"text":      "",
						"tooltip":   "Open Demo Panel",
						"icon":      plpTestSVG,
						"kind":      "button",
						"command":   "panel-repro-demo:button:demo-btn#click",
						"alignment": "left",
						"visible":   true,
					},
					{
						"id":        "panel-repro-demo:st",
						"pluginId":  "panel-repro-demo",
						"text":      "Remote status",
						"alignment": "left",
						"visible":   true,
					},
				},
			})
			select {
			case wsReady <- struct{}{}:
			default:
			}
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
			}
		case "/api/plugins/statusbar/execute":
			var body struct {
				Command string `json:"command"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			clicked = append(clicked, body.Command)
			c := wsConn
			mu.Unlock()
			if c != nil {
				b, _ := json.Marshal(map[string]any{
					"type": "plugin_panel_show",
					"data": map[string]any{"id": "panel-repro-demo:demo", "toggle": true},
				})
				_ = c.Write(context.Background(), websocket.MessageText, b)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case "/api/threads":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "t1", "title": "Remote chat"}})
		case "/api/threads/t1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "t1", "title": "Remote chat", "messages": []any{}, "activePath": []any{},
			})
		case "/ws/threads", "/ws/providers", "/ws/settings":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Pump UI callbacks onto the test goroutine.
	updates := make(chan func(), 256)
	drain := func() {
		for {
			select {
			case fn := <-updates:
				fn()
			default:
				return
			}
		}
	}

	parent := New()
	defer parent.Close()
	k, _ := liveApp()
	k.rc.parent = parent
	k.rc.host = "linux-remote"
	k.post = func(fn func()) { updates <- fn }
	k.sidebarShown = true
	ks := k.artS()
	ks.lastCurrent = "t1"
	ks.wsID, ks.threadID = "ws1", "t1"
	ks.tab = artTabOutputs
	tt := ui.NewTester(k.View, 1280, 900)
	plpSettle(tt)

	k.rcConnect(srv.URL)
	defer k.Close()

	select {
	case <-wsReady:
	case <-time.After(5 * time.Second):
		t.Fatal("remote /ws/plugins never connected")
	}

	waitFor := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			drain()
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s (open=%v tab=%q texts=%q)", desc, ks.open, ks.tab, tt.Texts())
	}

	// Remote composer shows the remote host's items, never the local host's.
	waitFor("remote status bar & button", func() bool {
		return tt.HasText("Remote status") && tt.HasText("Open Demo Panel")
	})
	if tt.HasText("Local status") {
		t.Fatal("local status bar item leaked into remote chat")
	}
	if len(qwPlItems) != 1 || qwPlItems[0].Text != "Local status" {
		t.Fatalf("remote host overwrote local status bar items: %+v", qwPlItems)
	}

	// Clicking the remote toolbar button executes on the remote server and opens the dock panel.
	if err := tt.Click("Open Demo Panel"); err != nil {
		t.Fatalf("click remote toolbar button: %v", err)
	}
	waitFor("remote plugin panel open", func() bool {
		return ks.open && ks.tab == "plugin:panel-repro-demo:demo" && tt.HasText("Demo Panel")
	})
	mu.Lock()
	gotClicks := append([]string(nil), clicked...)
	mu.Unlock()
	if len(gotClicks) != 1 || gotClicks[0] != "panel-repro-demo:button:demo-btn#click" {
		t.Fatalf("remote execute commands = %v", gotClicks)
	}

	// Clicking again toggles the remote dock closed.
	if err := tt.Click("Open Demo Panel"); err != nil {
		t.Fatalf("second click: %v", err)
	}
	waitFor("remote plugin panel toggled closed", func() bool {
		return !ks.open && len(ks.pluginTabs) == 0
	})

	// Closing the remote App cleans up its plugin channel without touching local items.
	k.Close()
	brPlMu.Lock()
	_, leaked := brPlChannels[k]
	brPlMu.Unlock()
	if leaked {
		t.Fatal("brPlChannels entry leaked after remote App close")
	}
	if len(qwPlItems) != 1 || qwPlItems[0].Text != "Local status" {
		t.Fatalf("closing remote App cleared local status bar items: %+v", qwPlItems)
	}
}

// An extra window shares the first window's /ws/plugins client for toolbar
// clicks, and receives plugin_panel_show when the first window has no
// conversation open.
func TestPlpExtraWindowStatusBarAndPanelTarget(t *testing.T) {
	r, _ := dockAnimApp(t)
	r.current = "" // first window on new-chat page (no dock)
	k, tt := dockAnimApp(t)
	k.nw.parent = r
	r.nw.kids = map[*App]bool{k: true}

	c := api.NewClient("http://127.0.0.1:1")
	brPlMu.Lock()
	brPlChannels[r] = &brPlChannel{client: c, shown: map[string]bool{}}
	brPlMu.Unlock()
	t.Cleanup(func() {
		brPlMu.Lock()
		delete(brPlChannels, r)
		brPlMu.Unlock()
	})

	if got := k.brPlClient(); got != c {
		t.Fatalf("extra window brPlClient() = %v, want root's client", got)
	}

	r.plpHandle(plpPanels(plpNotes))
	r.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	ks := k.artS()
	if !ks.open || ks.tab != "plugin:p:notes" || !tt.HasText("Field notes") {
		t.Fatalf("panel did not open in extra window: open=%v tab=%q texts=%q", ks.open, ks.tab, tt.Texts())
	}
}

// A plugin_panel_show arriving right after opening a thread (before the next
// artDock frame settles artThreadSwitch) must keep the dock open instead of
// having artThreadSwitch immediately close it.
func TestPlpPanelShowRightAfterThreadSwitch(t *testing.T) {
	a, tt := dockAnimApp(t)
	a.current = "t2" // switched thread before artDock ran artThreadSwitch
	a.plpHandle(plpPanels(plpNotes))
	a.plpHandle(plpEvent("plugin_panel_show", map[string]any{"id": "p:notes"}))
	plpSettle(tt)
	s := a.artS()
	if !s.open || s.tab != "plugin:p:notes" || !tt.HasText("Field notes") {
		t.Fatalf("dock closed by thread switch: open=%v tab=%q lastCurrent=%q", s.open, s.tab, s.lastCurrent)
	}
}

// A side-chat dock App hosts no status bar items of its own and must not leak
// local computer status bar items into a remote side chat.
func TestPlpDockAppIgnoresLocalStatusBar(t *testing.T) {
	t.Cleanup(func() { qwPlSetStatusBar(nil) })
	qwPlSetStatusBar([]qwPlStatusItem{{
		ID: "local:st", PluginID: "local", Text: "Local status", Alignment: "left", Visible: true,
	}})
	d := New()
	defer d.Close()
	d.rc.parent = New()
	defer d.rc.parent.Close()
	d.rc.dock = true
	if got := d.qwPlStatusItems(); len(got) != 0 {
		t.Fatalf("dock App leaked status items: %+v", got)
	}
}
