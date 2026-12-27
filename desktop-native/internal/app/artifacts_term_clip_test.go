package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The Terminal tab's clipboard keys on Windows and Linux (Discord: tangcuyu).
func TestArtTermClipKey(t *testing.T) {
	old := hdtCtrlCopies
	t.Cleanup(func() { hdtCtrlCopies = old })
	key := func(k ui.Key, mods ui.Modifiers) ui.InputEvent {
		return ui.InputEvent{Kind: ui.InputKeyDown, Key: k, Mods: mods}
	}
	hdtCtrlCopies = true
	st, ss := &artTermState{}, &artTermSession{}

	if !artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl|ui.Shift)) || !st.pasteReq {
		t.Fatal("Ctrl+Shift+V should paste")
	}
	if artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl)) {
		t.Fatal("Ctrl+C with no selection is ^C, the program's")
	}
	if !artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl|ui.Shift)) || st.copyReq {
		t.Fatal("Ctrl+Shift+C is taken, and copies nothing with no selection")
	}
	ss.sel = artTermSel{on: true, a: [2]int{0, 0}, b: [2]int{0, 3}}
	if !artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl)) || !st.copyReq || !st.copyClear {
		t.Fatal("Ctrl+C with a selection copies it and lets go")
	}
	st.copyReq, st.copyClear = false, false
	if !artTermClipKey(st, ss, ui.InputEvent{Kind: ui.InputKeyDown, PhysicalKey: ui.KeyC, Mods: ui.Ctrl | ui.Shift}) || !st.copyReq {
		t.Fatal("a non-Latin layout copies by the key where C is")
	}
	if artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl)) {
		t.Fatal("Ctrl+V stays the program's ^V")
	}

	st = &artTermState{}
	ss.sel = artTermSel{}
	if !artTermClipKey(st, ss, key(ui.KeyInsert, ui.Shift)) || !st.pasteReq {
		t.Fatal("Shift+Insert should paste")
	}
	if !artTermClipKey(st, ss, key(ui.KeyInsert, ui.Ctrl)) || st.copyReq {
		t.Fatal("Ctrl+Insert is taken, and copies nothing with no selection")
	}
	ss.sel = artTermSel{on: true, a: [2]int{0, 0}, b: [2]int{0, 3}}
	if !artTermClipKey(st, ss, key(ui.KeyInsert, ui.Ctrl)) || !st.copyReq || !st.copyClear {
		t.Fatal("Ctrl+Insert with a selection copies it and lets go")
	}
	if artTermClipKey(st, ss, key(ui.KeyInsert, 0)) {
		t.Fatal("plain Insert stays the program's Insert")
	}

	// Shift+Insert must not fall through to artTermKey as a raw Insert sequence.
	a := &App{}
	st = &artTermState{}
	ss = &artTermSession{vt: newVT(80, 24), sel: artTermSel{on: true, a: [2]int{0, 0}, b: [2]int{0, 2}}}
	if !a.artTermInput(st, ss, &artTermMetrics{}, key(ui.KeyInsert, ui.Shift)) {
		t.Fatal("artTermInput should consume Shift+Insert")
	}
	if !st.pasteReq {
		t.Fatal("artTermInput Shift+Insert should set pasteReq")
	}
	if ss.sel.empty() {
		t.Fatal("artTermInput Shift+Insert should not clear selection as raw PTY input")
	}

	hdtCtrlCopies = false
	st = &artTermState{}
	ss.sel = artTermSel{on: true, a: [2]int{0, 0}, b: [2]int{0, 3}}
	if artTermClipKey(st, ss, key(ui.KeyC, ui.Ctrl)) ||
		artTermClipKey(st, ss, key(ui.KeyV, ui.Ctrl|ui.Shift)) ||
		artTermClipKey(st, ss, key(ui.KeyInsert, ui.Shift)) ||
		artTermClipKey(st, ss, key(ui.KeyInsert, ui.Ctrl)) {
		t.Fatal("on macOS Ctrl/Insert clipboard keys are not intercepted; Command+C/V come from the Edit menu")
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
