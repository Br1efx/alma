package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestHdcFormatCodexVisualize(t *testing.T) {
	origLang := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(origLang) })

	i18n.SetLanguage("en")
	issueSample := "\ue200visualize\ue202{\"path\":\"/tmp/alma-demo/demo.html\",\"mode\":\"wide\"}\ue201"
	if got, want := hdcFormatCodexVisualize(issueSample), "[Open demo.html](file:///tmp/alma-demo/demo.html)"; got != want {
		t.Fatalf("en issueSample = %q, want %q", got, want)
	}

	multi := "Before\n" +
		"\ue200visualize\ue202{\"path\":\"/tmp/alma-demo/a.html\",\"mode\":\"wide\"}\ue201\n" +
		"\ue200visualize\ue202{\"path\":\"/tmp/my dir/b [2].html\",\"mode\":\"inline\"}\ue201\n" +
		"After"
	wantMulti := "Before\n[Open a.html](file:///tmp/alma-demo/a.html)\n[Open b \\[2\\].html](file:///tmp/my%20dir/b%20%5B2%5D.html)\nAfter"
	if got := hdcFormatCodexVisualize(multi); got != wantMulti {
		t.Fatalf("multi = %q, want %q", got, wantMulti)
	}

	plain := `Normal text mentioning visualize and {"path":"/tmp/alma-demo/demo.html"} stays unchanged.`
	if got := hdcFormatCodexVisualize(plain); got != plain {
		t.Fatalf("plain changed: %q", got)
	}

	malformed := "\ue200visualize\ue202not-json\ue201"
	if got := hdcFormatCodexVisualize(malformed); got != malformed {
		t.Fatalf("malformed changed: %q", got)
	}

	i18n.SetLanguage("zh")
	if got, want := hdcFormatCodexVisualize(issueSample), "[打开 demo.html](file:///tmp/alma-demo/demo.html)"; got != want {
		t.Fatalf("zh issueSample = %q, want %q", got, want)
	}
}

func TestHdcAssistantCodexVisualizeLinkOpensLocalFile(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	origLang := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(origLang) })
	i18n.SetLanguage("en")

	dir := t.TempDir()
	demo := filepath.Join(dir, "demo.html")
	other := filepath.Join(dir, "other.html")
	missing := filepath.Join(dir, "gone.html")

	oi, od, oa, oc, om, oe := hdcIsFile, edDetect, edOpenAt, openCodeURL, ui.LinkMenu, ui.EditMenu
	oapp := menusApp
	t.Cleanup(func() {
		hdcIsFile, edDetect, edOpenAt, openCodeURL, ui.LinkMenu, ui.EditMenu = oi, od, oa, oc, om, oe
		menusApp, hdcTestSelect = oapp, nil
	})
	hdcIsFile = func(p string) bool { return p == demo || p == other }
	edDetect = func() []edApp { return []edApp{edApps[1]} }
	var externalOpened []string
	openCodeURL = func(u string) { externalOpened = append(externalOpened, u) }
	var editorOpened []string
	edOpenAt = func(id, path string, line, col int) error {
		editorOpened = append(editorOpened, id+" "+path)
		return nil
	}

	sel := &hdcSel{HostID: "local", Pane: herdr.ChatPane{ID: "p1", Cwd: dir}}
	hdcTestSelect = func(*App) *hdcSel { return sel }
	ps := &hdcPaneSt{key: "local:p1", sel: sel}

	a, _ := liveApp()
	menusApp = a
	menusContextMenu()

	rawMarker := func(p string) string {
		b, err := json.Marshal(map[string]string{"path": p, "mode": "wide"})
		if err != nil {
			t.Fatal(err)
		}
		return "\ue200visualize\ue202" + string(b) + "\ue201"
	}
	md := "Preview ready:\n" + rawMarker(demo) + "\nSecond:\n[Open other.html](" + hdcVisualizeLinkDest(other) + ")"
	tt := ui.NewTester(func(c *ui.Context) {
		p := a.palette(c)
		ui.Column(c).Padding(20).Children(func() { a.hdcAssistant(c, p, ps, "", md, false) })
	}, 700, 260)
	for i := 0; i < 3; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, "\ue200") || strings.Contains(joined, `"mode"`) {
		t.Fatalf("raw visualize marker leaked into rendered text: %q", joined)
	}
	r1, ok := tt.Find("Open demo.html")
	if !ok {
		t.Fatalf("expected Open demo.html link in %q", tt.Texts())
	}
	if _, ok := tt.Find("Open other.html"); !ok {
		t.Fatalf("expected Open other.html link in %q", tt.Texts())
	}

	// Clicking the visualize link opens demo.html through the local file preview flow.
	tt.ClickAt(r1.X+r1.W/2, r1.Y+r1.H/2)
	tt.Frame()
	if !a.artS().open || a.artS().files.pending == "" {
		t.Fatalf("clicking Open demo.html did not open dock preview: open=%v pending=%q", a.artS().open, a.artS().files.pending)
	}
	if len(externalOpened) != 0 {
		t.Fatalf("local file link fell through to external URL opener: %q", externalOpened)
	}

	// Clicking a file:// link whose file no longer exists should show a toast
	// instead of falling through to openCodeURL.
	if !a.hdcOpenFileLink(hdcVisualizeLinkDest(missing), 0) {
		t.Fatalf("hdcOpenFileLink returned false for missing file:// link")
	}
	if len(externalOpened) != 0 {
		t.Fatalf("missing file:// link fell through to external URL opener: %q", externalOpened)
	}

	// Right-click menu on demo.html offers editor/default app/reveal/copy.
	tt.RightClickAt(r1.X+r1.W/2, r1.Y+r1.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem("Open in VS Code"); err != nil {
		t.Fatalf("Open in VS Code menu item missing: %v (menu=%q)", err, tt.Menu())
	}
	for i := 0; i < 2; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if len(editorOpened) != 1 || editorOpened[0] != "vscode "+demo {
		t.Fatalf("editorOpened = %q, want [%q]", editorOpened, "vscode "+demo)
	}
}
