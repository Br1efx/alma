package app

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The keys this computer keeps have stand-ins, as on the iPad.
func TestHdtRemoteSubstitutes(t *testing.T) {
	for _, c := range []struct {
		k    herdr.KeyPress
		want string
	}{
		{herdr.KeyPress{Key: "Tab", Code: "Tab", Alt: true}, "cmd+tab"},
		{herdr.KeyPress{Key: "Tab", Code: "Tab", Alt: true, Shift: true}, "cmd+shift+tab"},
		{herdr.KeyPress{Key: " ", Code: "Space", Meta: true, Ctrl: true}, "cmd+space"},
		{herdr.KeyPress{Key: "ArrowLeft", Code: "ArrowLeft", Meta: true}, "cmd+left"},
	} {
		if got := hdtRemoteSubstitute(hdtRemoteKeyName(c.k)); got != c.want {
			t.Errorf("%+v: %q, want %q", c.k, got, c.want)
		}
	}
	if q := hdtRemoteQuality(hdtRemoteQualityID()); q == nil {
		t.Fatal("no default preset")
	}
}

func TestHdtKeyLayouts(t *testing.T) {
	for _, c := range []struct {
		name string
		k    herdr.KeyPress
		want string
	}{
		{"qwerty ctrl+e", herdr.KeyPress{Key: "e", Code: "KeyE", Ctrl: true}, "ctrl+e"},
		{"colemak ctrl+e", herdr.KeyPress{Key: "e", Code: "KeyK", Ctrl: true}, "ctrl+e"},
		{"colemak cmd+e", herdr.KeyPress{Key: "e", Code: "KeyK", Meta: true}, "cmd+e"},
		{"colemak ctrl+shift+e", herdr.KeyPress{Key: "E", Code: "KeyK", Ctrl: true, Shift: true}, "ctrl+shift+e"},
		{"colemak alt+e", herdr.KeyPress{Key: "e", Code: "KeyK", Alt: true}, "opt+e"},
		{"colemak ctrl+o on semicolon", herdr.KeyPress{Key: "o", Code: "Semicolon", Ctrl: true}, "ctrl+o"},
		{"option non-ascii fallback", herdr.KeyPress{Key: "∫", Code: "KeyB", Alt: true}, "opt+b"},
		{"cyrillic fallback", herdr.KeyPress{Key: "с", Code: "KeyC", Ctrl: true}, "ctrl+c"},
		{"shifted digit fallback", herdr.KeyPress{Key: "!", Code: "Digit1", Ctrl: true, Shift: true}, "ctrl+shift+1"},
		{"symbol key", herdr.KeyPress{Key: "[", Code: "BracketLeft", Ctrl: true}, "ctrl+["},
		{"shifted symbol key", herdr.KeyPress{Key: "_", Code: "Minus", Ctrl: true, Shift: true}, "ctrl+shift+-"},
		{"plain typing", herdr.KeyPress{Key: "e", Code: "KeyK"}, ""},
	} {
		if got := hdtRemoteKeyName(c.k); got != c.want {
			t.Errorf("hdtRemoteKeyName %s: got %q, want %q", c.name, got, c.want)
		}
	}

	for _, c := range []struct {
		name string
		k    herdr.KeyPress
		want string
	}{
		{"qwerty ctrl+e", herdr.KeyPress{Key: "e", Code: "KeyE", Ctrl: true}, "ctrl+e"},
		{"colemak ctrl+e", herdr.KeyPress{Key: "e", Code: "KeyK", Ctrl: true}, "ctrl+e"},
		{"colemak cmd+shift+e", herdr.KeyPress{Key: "E", Code: "KeyK", Meta: true, Shift: true}, "cmd+shift+e"},
		{"option non-ascii fallback", herdr.KeyPress{Key: "å", Code: "KeyA", Alt: true}, "alt+a"},
		{"cyrillic fallback", herdr.KeyPress{Key: "", Code: "KeyC", Ctrl: true}, "ctrl+c"},
		{"symbol key", herdr.KeyPress{Key: "+", Code: "Equal", Meta: true}, "cmd++"},
		{"plain typing", herdr.KeyPress{Key: "e", Code: "KeyK"}, ""},
	} {
		if got := hdtBrowserKey(c.k); got != c.want {
			t.Errorf("hdtBrowserKey %s: got %q, want %q", c.name, got, c.want)
		}
	}

	// End-to-end from a native ui.InputEvent as Colemak on Linux delivers it
	// (layout Key=KeyE, physical hardware scancode PhysicalKey=KeyK).
	colemakCtrlE := hdtDOMKey(ui.InputEvent{
		Kind:        ui.InputKeyDown,
		Key:         ui.KeyE,
		PhysicalKey: ui.KeyK,
		Mods:        ui.Ctrl,
	})
	if got := herdr.TerminalKeyInput(colemakCtrlE); !reflect.DeepEqual(got, &herdr.TerminalInput{Keys: []string{"ctrl+e"}}) {
		t.Fatalf("TerminalKeyInput(colemak Ctrl+E) = %+v, want ctrl+e", got)
	}
	if got := hdtRemoteKeyName(colemakCtrlE); got != "ctrl+e" {
		t.Fatalf("hdtRemoteKeyName(colemak Ctrl+E) = %q, want ctrl+e", got)
	}
	if got := hdtBrowserKey(colemakCtrlE); got != "ctrl+e" {
		t.Fatalf("hdtBrowserKey(colemak Ctrl+E) = %q, want ctrl+e", got)
	}

	// Non-Latin layout on Linux delivers Key=KeyUnknown and PhysicalKey=KeyC.
	cyrillicCtrlC := hdtDOMKey(ui.InputEvent{
		Kind:        ui.InputKeyDown,
		Key:         ui.KeyUnknown,
		PhysicalKey: ui.KeyC,
		Mods:        ui.Ctrl,
	})
	if got := herdr.TerminalKeyInput(cyrillicCtrlC); !reflect.DeepEqual(got, &herdr.TerminalInput{Keys: []string{"ctrl+c"}}) {
		t.Fatalf("TerminalKeyInput(cyrillic Ctrl+C) = %+v, want ctrl+c", got)
	}
	if got := hdtRemoteKeyName(cyrillicCtrlC); got != "ctrl+c" {
		t.Fatalf("hdtRemoteKeyName(cyrillic Ctrl+C) = %q, want ctrl+c", got)
	}
}
