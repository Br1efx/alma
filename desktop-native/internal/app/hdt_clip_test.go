package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestHdtScreenClipKey(t *testing.T) {
	old := hdtCtrlCopies
	t.Cleanup(func() { hdtCtrlCopies = old })
	key := func(k ui.Key, mods ui.Modifiers) ui.InputEvent {
		return ui.InputEvent{Kind: ui.InputKeyDown, Key: k, Mods: mods}
	}

	hdtCtrlCopies = true
	st := &hdtScreenState{}

	if !st.clipKey(key(ui.KeyInsert, ui.Shift)) || !st.pasteReq {
		t.Fatal("Shift+Insert should paste")
	}
	st = &hdtScreenState{}
	if !st.clipKey(key(ui.KeyInsert, ui.Ctrl)) || st.copyReq {
		t.Fatal("Ctrl+Insert is taken, and copies nothing with no selection")
	}
	st.sel = hdtSel{on: true, a: [2]int{0, 0}, b: [2]int{0, 3}}
	if !st.clipKey(key(ui.KeyInsert, ui.Ctrl)) || !st.copyReq || !st.copyClear {
		t.Fatal("Ctrl+Insert with a selection copies it and lets go")
	}
	if st.clipKey(key(ui.KeyInsert, 0)) {
		t.Fatal("plain Insert stays the program's Insert")
	}
	if st.clipKey(key(ui.KeyV, ui.Ctrl)) {
		t.Fatal("Ctrl+V stays the program's ^V")
	}

	hdtCtrlCopies = false
	st = &hdtScreenState{sel: hdtSel{on: true, a: [2]int{0, 0}, b: [2]int{0, 3}}}
	if st.clipKey(key(ui.KeyInsert, ui.Shift)) || st.clipKey(key(ui.KeyInsert, ui.Ctrl)) {
		t.Fatal("on macOS Insert clipboard keys are not intercepted")
	}
}
