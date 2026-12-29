package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Terminal tab's clipboard keys on Windows and Linux (Discord: tangcuyu;
// GitHub: jopbrown, #1226).
func TestArtTermClipKey(t *testing.T) {
	oldCopies, oldVPastes := hdtCtrlCopies, hdtCtrlVPastes
	t.Cleanup(func() { hdtCtrlCopies, hdtCtrlVPastes = oldCopies, oldVPastes })
	key := func(k ui.Key, mods ui.Modifiers) ui.InputEvent {
		return ui.InputEvent{Kind: ui.InputKeyDown, Key: k, Mods: mods}
	}
	clip := "hello"
	readClip := func() string { return clip }

	// Linux: Ctrl+Shift+C/V and Ctrl+C with selection; Ctrl+V stays ^V.
	hdtCtrlCopies, hdtCtrlVPastes = true, false
	st, ss := &artTermState{}, &artTermSession{}

	if !artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl|ui.Shift), readClip) || !st.pasteReq {
		t.Fatal("Ctrl+Shift+V should paste")
	}
	if artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl), readClip) {
		t.Fatal("Ctrl+C with no selection is ^C, the program's")
	}
	if !artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl|ui.Shift), readClip) || st.copyReq {
		t.Fatal("Ctrl+Shift+C is taken, and copies nothing with no selection")
	}
	ss.sel = artTermSel{on: true, a: [2]int{0, 0}, b: [2]int{0, 3}}
	if !artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl), readClip) || !st.copyReq || !st.copyClear {
		t.Fatal("Ctrl+C with a selection copies it and lets go")
	}
	st.copyReq, st.copyClear = false, false
	if !artTermClipKey(st, ss, ui.InputEvent{Kind: ui.InputKeyDown, PhysicalKey: ui.KeyC, Mods: ui.Ctrl | ui.Shift}, readClip) || !st.copyReq {
		t.Fatal("a non-Latin layout copies by the key where C is")
	}
	if artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl), readClip) {
		t.Fatal("on Linux Ctrl+V stays the program's ^V even with clipboard text")
	}

	// Windows: Ctrl+V pastes when clipboard has text, falls back to ^V when empty.
	hdtCtrlCopies, hdtCtrlVPastes = true, true
	st = &artTermState{}
	clip = "hello"
	if !artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl), readClip) || st.pasteText != "hello" || st.pasteReq {
		t.Fatalf("Windows Ctrl+V with text: pasteText=%q pasteReq=%v", st.pasteText, st.pasteReq)
	}
	st.pasteText = ""
	if !artTermClipKey(st, ss, ui.InputEvent{Kind: ui.InputKeyDown, PhysicalKey: ui.KeyV, Mods: ui.Ctrl}, readClip) || st.pasteText != "hello" {
		t.Fatalf("Windows Ctrl+V on non-Latin layout: pasteText=%q", st.pasteText)
	}
	st.pasteText = ""
	if artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl|ui.Alt), readClip) {
		t.Fatal("Ctrl+Alt+V must not paste")
	}
	clip = ""
	if artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl), readClip) || st.pasteText != "" || st.pasteReq {
		t.Fatal("Windows Ctrl+V with empty/non-text clipboard must fall back to ^V")
	}
	if !artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl|ui.Shift), readClip) || !st.pasteReq {
		t.Fatal("Windows Ctrl+Shift+V behavior must stay unchanged")
	}

	// macOS: Ctrl keys belong to the program regardless of hdtCtrlVPastes.
	for _, vp := range []bool{false, true} {
		hdtCtrlCopies, hdtCtrlVPastes = false, vp
		clip = "hello"
		st = &artTermState{}
		if artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl), readClip) ||
			artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl|ui.Shift), readClip) ||
			artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl), readClip) {
			t.Fatalf("on macOS (hdtCtrlVPastes=%v) Ctrl keys are the program's", vp)
		}
	}
}

// Herdr screen clipboard keys across Windows, Linux, and macOS (GitHub: jopbrown, #1226).
func TestHdtScreenClipKey(t *testing.T) {
	oldCopies, oldVPastes := hdtCtrlCopies, hdtCtrlVPastes
	t.Cleanup(func() { hdtCtrlCopies, hdtCtrlVPastes = oldCopies, oldVPastes })
	key := func(k ui.Key, mods ui.Modifiers) ui.InputEvent {
		return ui.InputEvent{Kind: ui.InputKeyDown, Key: k, Mods: mods}
	}
	clip := "hello"
	readClip := func() string { return clip }

	// Windows: Ctrl+V pastes text, falls back to ^V when empty (or image-only).
	hdtCtrlCopies, hdtCtrlVPastes = true, true
	st := &hdtScreenState{}
	if !st.clipKey(key(ui.KeyV, ui.Ctrl), readClip) || st.pasteText != "hello" || st.pasteReq {
		t.Fatalf("Windows Ctrl+V with text: pasteText=%q pasteReq=%v", st.pasteText, st.pasteReq)
	}
	st.pasteText = ""
	if !st.clipKey(ui.InputEvent{Kind: ui.InputKeyDown, PhysicalKey: ui.KeyV, Mods: ui.Ctrl}, readClip) || st.pasteText != "hello" {
		t.Fatalf("Windows Ctrl+V on non-Latin layout: pasteText=%q", st.pasteText)
	}
	st.pasteText = ""
	clip = ""
	if st.clipKey(key(ui.KeyV, ui.Ctrl), readClip) || st.pasteText != "" || st.pasteReq {
		t.Fatal("Windows Ctrl+V with no clipboard text must fall back to ^V")
	}
	if !st.clipKey(key(ui.KeyV, ui.Ctrl|ui.Shift), readClip) || !st.pasteReq || st.pasteText != "" {
		t.Fatal("Windows Ctrl+Shift+V must keep using pasteReq")
	}

	// Linux: Ctrl+V stays ^V; Ctrl+Shift+V pastes.
	hdtCtrlCopies, hdtCtrlVPastes = true, false
	clip = "hello"
	st = &hdtScreenState{}
	if st.clipKey(key(ui.KeyV, ui.Ctrl), readClip) {
		t.Fatal("Linux Ctrl+V must stay ^V")
	}
	if !st.clipKey(key(ui.KeyV, ui.Ctrl|ui.Shift), readClip) || !st.pasteReq {
		t.Fatal("Linux Ctrl+Shift+V must paste")
	}

	// macOS: Ctrl keys stay the program's.
	for _, vp := range []bool{false, true} {
		hdtCtrlCopies, hdtCtrlVPastes = false, vp
		clip = "hello"
		st = &hdtScreenState{}
		if st.clipKey(key(ui.KeyV, ui.Ctrl), readClip) || st.clipKey(key(ui.KeyV, ui.Ctrl|ui.Shift), readClip) {
			t.Fatalf("macOS (hdtCtrlVPastes=%v) Ctrl+V/Ctrl+Shift+V must stay the program's", vp)
		}
	}
}

// Workspace panel terminal: Windows Ctrl+V pastes text / falls back to ^V on
// empty or image-only clipboard, non-Windows is unchanged, and focused terminal
// paste takes priority over toggleWhisper on the same chord.
func TestArtTermCtrlVAndVoiceShortcut(t *testing.T) {
	oldCopies, oldVPastes := hdtCtrlCopies, hdtCtrlVPastes
	oldWhisper := palHooks["toggle-whisper"]
	t.Cleanup(func() {
		hdtCtrlCopies, hdtCtrlVPastes = oldCopies, oldVPastes
		palHooks["toggle-whisper"] = oldWhisper
	})
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())

	voiceCount := 0
	palHooks["toggle-whisper"] = func(*App) { voiceCount++ }

	var mu sync.Mutex
	var inputs []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/terminal/create", func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sessionId": "s1"})
	})
	mux.HandleFunc("/api/terminal", func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	})
	mux.HandleFunc("/ws/terminal/", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var msg struct {
				Type string `json:"type"`
				Data string `json:"data"`
			}
			if json.Unmarshal(data, &msg) == nil && msg.Type == "input" {
				mu.Lock()
				inputs = append(inputs, msg.Data)
				mu.Unlock()
			}
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{
		"whisper":     map[string]any{"enabled": true},
		"keybindings": map[string]any{"toggleWhisper": "Ctrl+Shift+V"},
	}
	tt := ui.NewTester(a.View, 1300, 800)
	frames := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); frames(1) {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	gotInputs := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), inputs...)
	}
	clearInputs := func() {
		mu.Lock()
		defer mu.Unlock()
		inputs = nil
	}
	waitInput := func(what, want string) {
		t.Helper()
		until(what, func() bool { return slices.Contains(gotInputs(), want) })
		if got := gotInputs(); len(got) != 1 || got[0] != want {
			t.Fatalf("%s: sent %q, want [%q]", what, got, want)
		}
		clearInputs()
	}

	hdtCtrlCopies, hdtCtrlVPastes = true, true
	frames(3)
	s := a.artS()
	s.wsID, s.threadID = "w1", a.current
	a.artOpen(artTabTerminal)
	until("connected terminal", func() bool {
		ss := s.term.activeSession()
		if ss != nil && ss.status == artTermConnected && ss.vt != nil {
			return true
		}
		if s.wsID == "" {
			s.wsID, s.threadID = "w1", a.current
			a.artTermCreate(s)
		}
		return false
	})
	s.term.focusReq = true
	until("terminal focus", func() bool { return s.term.gridFocused })
	frames(2)

	// Windows: Ctrl+V pastes text.
	tt.SetClipboard("hello\nworld")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	waitInput("Windows Ctrl+V with text", "hello\rworld")

	// Windows: Ctrl+V with empty clipboard sends ^V.
	tt.SetClipboard("")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	waitInput("Windows Ctrl+V with empty clipboard", "\x16")

	// Windows: Ctrl+V with image-only clipboard (no text) sends ^V.
	tt.SetClipboard("")
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("fake-png")))))
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	waitInput("Windows Ctrl+V with image-only clipboard", "\x16")

	// Windows: Ctrl+Shift+V pastes and beats toggleWhisper (Ctrl+Shift+V).
	tt.SetClipboard("from shift")
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyV)
	frames(2)
	waitInput("Windows Ctrl+Shift+V over toggleWhisper", "from shift")
	if voiceCount != 0 {
		t.Fatalf("focused terminal Ctrl+Shift+V triggered voice input %d times", voiceCount)
	}

	// Windows: Ctrl+V also beats toggleWhisper if rebound to Ctrl+V.
	a.settingsTree["keybindings"] = map[string]any{"toggleWhisper": "Ctrl+V"}
	frames(2)
	tt.SetClipboard("rebound")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	waitInput("Windows Ctrl+V over rebound toggleWhisper", "rebound")
	tt.SetClipboard("")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	waitInput("Windows empty Ctrl+V over rebound toggleWhisper", "\x16")
	if voiceCount != 0 {
		t.Fatalf("focused terminal Ctrl+V triggered voice input %d times", voiceCount)
	}

	// Linux: Ctrl+V always sends ^V; Ctrl+Shift+V still pastes and beats toggleWhisper.
	a.settingsTree["keybindings"] = map[string]any{"toggleWhisper": "Ctrl+Shift+V"}
	hdtCtrlCopies, hdtCtrlVPastes = true, false
	frames(2)
	tt.SetClipboard("linux text")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	waitInput("Linux Ctrl+V stays ^V", "\x16")
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyV)
	frames(2)
	waitInput("Linux Ctrl+Shift+V pastes over toggleWhisper", "linux text")
	if voiceCount != 0 {
		t.Fatalf("Linux focused terminal triggered voice input %d times", voiceCount)
	}

	// macOS: Ctrl+V always sends ^V.
	hdtCtrlCopies, hdtCtrlVPastes = false, false
	frames(2)
	tt.SetClipboard("mac text")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	waitInput("macOS Ctrl+V stays ^V", "\x16")

	// Outside the terminal, toggleWhisper still works on Ctrl+Shift+V.
	hdtCtrlCopies, hdtCtrlVPastes = true, true
	a.chatComposerFocus()
	until("composer focus", func() bool { return !s.term.gridFocused })
	frames(2)
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyV)
	frames(2)
	if voiceCount != 1 {
		t.Fatalf("unfocused terminal Ctrl+Shift+V: voiceCount = %d, want 1", voiceCount)
	}
}

// Herdr screen: Windows Ctrl+V pastes text / falls back to ^V on empty or
// image-only clipboard (without triggering file/image upload), non-Windows is
// unchanged, and terminal paste takes priority over toggleWhisper.
func TestHdtScreenCtrlVAndVoiceShortcut(t *testing.T) {
	oldCopies, oldVPastes := hdtCtrlCopies, hdtCtrlVPastes
	oldWhisper := palHooks["toggle-whisper"]
	t.Cleanup(func() {
		hdtCtrlCopies, hdtCtrlVPastes = oldCopies, oldVPastes
		palHooks["toggle-whisper"] = oldWhisper
	})

	voiceCount := 0
	palHooks["toggle-whisper"] = func(*App) { voiceCount++ }

	var mu sync.Mutex
	var keys, texts []string
	uploads := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/rpc", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		switch body.Method {
		case "pane.send_keys":
			for _, k := range body.Params["keys"].([]any) {
				keys = append(keys, k.(string))
			}
		case "pane.send_text":
			texts = append(texts, body.Params["text"].(string))
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch body.Method {
		case "pane.layout":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"layout": map[string]any{"panes": []any{map[string]any{"pane_id": "p1", "rect": map[string]any{"width": 80, "height": 24}}}}}})
		case "pane.read":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"read": map[string]any{"text": "$ prompt\n"}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{}})
		}
	})
	mux.HandleFunc("/api/herdr/upload", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		uploads++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": "/tmp/image.png"})
	})
	mux.HandleFunc("/ws/herdr/screen", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		b, _ := json.Marshal(map[string]any{"type": "screen", "seq": 1, "cols": 80, "rows": 24, "read": map[string]any{"text": "$ prompt\n"}})
		if c.Write(ctx, websocket.MessageText, b) != nil {
			return
		}
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	a, _ := liveApp()
	a.settingsTree = map[string]any{
		"whisper":     map[string]any{"enabled": true},
		"keybindings": map[string]any{"toggleWhisper": "Ctrl+Shift+V"},
	}
	pane := &hdtPane{
		HostID:      herdr.LocalHostID,
		HostName:    "Local",
		ID:          "p1",
		AgentStatus: "idle",
		Backend:     &herdr.Backend{HostID: herdr.LocalHostID, Base: srv.URL},
	}
	pal := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		a.palShortcuts(c)
		ui.Column(c).Grow(1).FillHeight().Children(func() {
			a.hdtScreen(c, pal, pane)
		})
	}, 800, 600)
	frames := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); frames(1) {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	sent := func() ([]string, []string, int) {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), keys...), append([]string(nil), texts...), uploads
	}
	reset := func() {
		mu.Lock()
		defer mu.Unlock()
		keys, texts, uploads = nil, nil, 0
	}

	hdtCtrlCopies, hdtCtrlVPastes = true, true
	until("screen arrived", func() bool {
		st := a.hdt().screens[pane.HostID+"|"+pane.ID]
		return st != nil && strings.Contains(st.feed.State().Text, "$ prompt")
	})
	st := a.hdt().screens[pane.HostID+"|"+pane.ID]
	st.focusReq = true
	until("screen focus", func() bool { return st.focused })
	frames(2)

	// Windows: Ctrl+V with text pastes it (bracketed for multiline).
	tt.SetClipboard("one\ntwo")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	until("Windows Ctrl+V text", func() bool {
		_, x, _ := sent()
		return slices.Contains(x, "\x1b[200~one\rtwo\x1b[201~")
	})
	if k, _, u := sent(); len(k) != 0 || u != 0 {
		t.Fatalf("Windows Ctrl+V with text sent keys=%v uploads=%d", k, u)
	}
	reset()

	// Windows: Ctrl+V with empty clipboard falls back to ^V.
	tt.SetClipboard("")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	until("Windows Ctrl+V empty fallback", func() bool {
		k, _, _ := sent()
		return slices.Contains(k, "ctrl+v")
	})
	if _, x, u := sent(); len(x) != 0 || u != 0 {
		t.Fatalf("Windows Ctrl+V empty sent texts=%v uploads=%d", x, u)
	}
	reset()

	// Windows: Ctrl+V with image-only clipboard falls back to ^V without uploading.
	tt.SetClipboard("")
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("fake-png")))))
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	until("Windows Ctrl+V image-only fallback", func() bool {
		k, _, _ := sent()
		return slices.Contains(k, "ctrl+v")
	})
	if _, x, u := sent(); len(x) != 0 || u != 0 {
		t.Fatalf("Windows Ctrl+V image-only sent texts=%v uploads=%d", x, u)
	}
	reset()

	// Windows: Ctrl+Shift+V pastes and beats toggleWhisper (Ctrl+Shift+V).
	tt.SetClipboard("shift-paste")
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyV)
	frames(2)
	until("Windows Ctrl+Shift+V paste", func() bool {
		_, x, _ := sent()
		return slices.Contains(x, "shift-paste")
	})
	if voiceCount != 0 {
		t.Fatalf("focused Herdr screen Ctrl+Shift+V triggered voice input %d times", voiceCount)
	}
	reset()

	// Windows: Ctrl+V beats toggleWhisper when rebound to Ctrl+V.
	a.settingsTree["keybindings"] = map[string]any{"toggleWhisper": "Ctrl+V"}
	frames(2)
	tt.SetClipboard("win-rebound")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	until("Windows Ctrl+V over rebound toggleWhisper", func() bool {
		_, x, _ := sent()
		return slices.Contains(x, "win-rebound")
	})
	if voiceCount != 0 {
		t.Fatalf("focused Herdr screen Ctrl+V triggered voice input %d times", voiceCount)
	}
	reset()

	// Linux: Ctrl+V with text still sends ^V; Ctrl+Shift+V pastes over toggleWhisper.
	a.settingsTree["keybindings"] = map[string]any{"toggleWhisper": "Ctrl+Shift+V"}
	hdtCtrlCopies, hdtCtrlVPastes = true, false
	frames(2)
	tt.SetClipboard("linux")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	until("Linux Ctrl+V stays ^V", func() bool {
		k, _, _ := sent()
		return slices.Contains(k, "ctrl+v")
	})
	if _, x, _ := sent(); len(x) != 0 {
		t.Fatalf("Linux Ctrl+V pasted %v", x)
	}
	reset()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyV)
	frames(2)
	until("Linux Ctrl+Shift+V paste", func() bool {
		_, x, _ := sent()
		return slices.Contains(x, "linux")
	})
	if voiceCount != 0 {
		t.Fatalf("Linux focused Herdr screen triggered voice input %d times", voiceCount)
	}
	reset()

	// macOS: Ctrl+V with text sends ^V.
	hdtCtrlCopies, hdtCtrlVPastes = false, false
	frames(2)
	tt.SetClipboard("macos")
	tt.Key(ui.Ctrl, ui.KeyV)
	frames(2)
	until("macOS Ctrl+V stays ^V", func() bool {
		k, _, _ := sent()
		return slices.Contains(k, "ctrl+v")
	})
	if _, x, _ := sent(); len(x) != 0 {
		t.Fatalf("macOS Ctrl+V pasted %v", x)
	}
}

// A selection is always seen on the app's background.
func TestTermSelOn(t *testing.T) {
	fg := ui.Hex("#dcdfe4")
	if got := termSelOn(ui.Hex("#3e4451"), ui.Hex("#282c34"), fg); got != ui.Hex("#3e4451") {
		t.Fatalf("a scheme selection that shows is kept, got %v", got)
	}
	for _, bg := range []ui.Color{ui.Hex("#3e4451"), ui.Hex("#40465a"), ui.Hex("#ffffff")} {
		f := fg
		if bg == ui.Hex("#ffffff") {
			f = ui.Hex("#1a1a1a")
		}
		if sel := termSelOn(ui.Hex("#3e4451"), bg, f); termRatio(sel, bg) < 1.2 {
			t.Fatalf("selection on %v does not show: %v", bg, sel)
		}
	}
}
