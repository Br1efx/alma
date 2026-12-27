package ui

import "testing"

func TestEditorCUAClipboardKeys(t *testing.T) {
	old := editorCUAKeys
	t.Cleanup(func() { editorCUAKeys = old })

	editorCUAKeys = true

	t.Run("Shift+Insert pastes into TextInput", func(t *testing.T) {
		value := "hello "
		tt := NewTester(func(c *Context) {
			TextInput(c, &value).Label("field").Width(200)
		}, 400, 300)
		tt.SetClipboard("world")
		tt.Frame()
		if err := tt.Click("field"); err != nil {
			t.Fatal(err)
		}
		tt.Key(Shift, KeyInsert)
		tt.Frame()
		if value != "hello world" {
			t.Fatalf("Shift+Insert left %q, want %q", value, "hello world")
		}
	})

	t.Run("Shift+Insert invokes OnPaste in TextArea", func(t *testing.T) {
		value := "draft"
		var pasted string
		tt := NewTester(func(c *Context) {
			TextArea(c, &value).Label("composer").Width(200).OnPaste(func(s string) bool {
				pasted = s
				return true
			})
		}, 400, 300)
		tt.SetClipboard("from-clip")
		tt.Frame()
		if err := tt.Click("composer"); err != nil {
			t.Fatal(err)
		}
		tt.Key(Shift, KeyInsert)
		tt.Frame()
		if pasted != "from-clip" || value != "draft" {
			t.Fatalf("OnPaste saw %q with value %q, want %q and %q", pasted, value, "from-clip", "draft")
		}
	})

	t.Run("Ctrl+Insert copies selection in TextInput", func(t *testing.T) {
		value := "copy me"
		tt := NewTester(func(c *Context) {
			TextInput(c, &value).Label("field").Width(200)
		}, 400, 300)
		tt.SetClipboard("")
		tt.Frame()
		if err := tt.Click("field"); err != nil {
			t.Fatal(err)
		}
		tt.Key(Cmd, KeyA)
		tt.Key(Ctrl, KeyInsert)
		tt.Frame()
		if got := tt.Clipboard(); got != "copy me" {
			t.Fatalf("Ctrl+Insert copied %q, want %q", got, "copy me")
		}
		if value != "copy me" {
			t.Fatalf("Ctrl+Insert mutated text to %q", value)
		}
	})

	t.Run("Ctrl+Insert copies selection in read-only TextInputBase", func(t *testing.T) {
		value := "readonly"
		tt := NewTester(func(c *Context) {
			TextInputBase(c, &value).Label("ro").Width(200).ReadOnly(true)
		}, 400, 300)
		tt.SetClipboard("before")
		tt.Frame()
		if err := tt.Click("ro"); err != nil {
			t.Fatal(err)
		}
		tt.Key(Cmd, KeyA)
		tt.Key(Ctrl, KeyInsert)
		tt.Frame()
		if got := tt.Clipboard(); got != "readonly" {
			t.Fatalf("Ctrl+Insert on read-only copied %q, want %q", got, "readonly")
		}
		tt.Key(Shift, KeyInsert)
		tt.Frame()
		if value != "readonly" {
			t.Fatalf("Shift+Insert mutated read-only text to %q", value)
		}
	})

	t.Run("Shift+Delete cuts selection and is a no-op without selection", func(t *testing.T) {
		value := "cut me"
		tt := NewTester(func(c *Context) {
			TextInput(c, &value).Label("field").Width(200)
		}, 400, 300)
		tt.SetClipboard("")
		tt.Frame()
		if err := tt.Click("field"); err != nil {
			t.Fatal(err)
		}
		tt.Key(0, KeyHome)
		tt.Key(Shift, KeyDelete)
		tt.Frame()
		if value != "cut me" || tt.Clipboard() != "" {
			t.Fatalf("Shift+Delete without selection: value=%q clip=%q", value, tt.Clipboard())
		}
		tt.Key(Cmd, KeyA)
		tt.Key(Shift, KeyDelete)
		tt.Frame()
		if value != "" || tt.Clipboard() != "cut me" {
			t.Fatalf("Shift+Delete with selection: value=%q clip=%q", value, tt.Clipboard())
		}
	})

	t.Run("unmodified Insert is not swallowed by editor", func(t *testing.T) {
		ed := &editor{}
		if ed.wants(keyEvent{0, KeyInsert}) {
			t.Fatal("editor should not claim unmodified Insert")
		}
		if ed.wants(keyEvent{Alt, KeyInsert}) {
			t.Fatal("editor should not claim Alt+Insert")
		}
		if !ed.wants(keyEvent{Shift, KeyInsert}) || !ed.wants(keyEvent{Ctrl, KeyInsert}) {
			t.Fatal("editor should claim Shift+Insert and Ctrl+Insert outside macOS")
		}
	})

	t.Run("macOS keeps existing behavior", func(t *testing.T) {
		editorCUAKeys = false
		t.Cleanup(func() { editorCUAKeys = true })

		ed := &editor{}
		if ed.wants(keyEvent{Shift, KeyInsert}) || ed.wants(keyEvent{Ctrl, KeyInsert}) {
			t.Fatal("macOS editor should not claim Shift+Insert or Ctrl+Insert")
		}

		value := "keep"
		tt := NewTester(func(c *Context) {
			TextInput(c, &value).Label("field").Width(200)
		}, 400, 300)
		tt.SetClipboard("pasted")
		tt.Frame()
		if err := tt.Click("field"); err != nil {
			t.Fatal(err)
		}
		tt.Key(Shift, KeyInsert)
		tt.Frame()
		if value != "keep" {
			t.Fatalf("macOS Shift+Insert mutated text to %q", value)
		}
		tt.Key(Cmd, KeyA)
		tt.Key(Ctrl, KeyInsert)
		tt.Frame()
		if got := tt.Clipboard(); got != "pasted" {
			t.Fatalf("macOS Ctrl+Insert overwrote clipboard with %q", got)
		}
		tt.Key(Shift, KeyDelete)
		tt.Frame()
		if got := tt.Clipboard(); got != "pasted" {
			t.Fatalf("macOS Shift+Delete overwrote clipboard with %q", got)
		}
		if value != "" {
			t.Fatalf("macOS Shift+Delete with selection should still delete selection, got %q", value)
		}
	})
}
