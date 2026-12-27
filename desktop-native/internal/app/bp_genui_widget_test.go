package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestBpgDestroyQueuesNoNil: destroy stops the worker without a nil func on
// its queue (the worker called it: a crash, X: Ethon21088), and calls that
// race it, or come after it, neither panic nor queue a nil.
func TestBpgDestroyQueuesNoNil(t *testing.T) {
	w := &bpgWidget{q: make(chan func(), 64), stop: make(chan struct{})}
	w.destroy()
	w.destroy()
	for range 100 {
		w.do(func() {})
		w.kick()
		w.draining.Store(false)
	}
	time.Sleep(50 * time.Millisecond)
	for len(w.q) > 0 {
		if fn := <-w.q; fn == nil {
			t.Fatal("a nil func was queued")
		}
	}
	select {
	case <-w.stop:
	default:
		t.Fatal("stop is still open after destroy")
	}
}

// Two turns whose widgets share a call id (DeepSeek numbers calls per
// response) keep a widget each, and so do two calls in one message.
func TestBpgPartKeyPerMessage(t *testing.T) {
	msg := func(id string, ids ...string) *api.Message {
		m := &api.Message{ID: id}
		for _, c := range ids {
			m.Message.Parts = append(m.Message.Parts, api.Part{Type: "tool-widgetRenderer", ToolCallID: c})
		}
		return m
	}
	a, b := msg("a", "call_0"), msg("b", "call_0")
	if ka, kb := bpgPartKey(a, &a.Message.Parts[0]), bpgPartKey(b, &b.Message.Parts[0]); ka == kb {
		t.Fatalf("two messages share widget key %q", ka)
	}
	c := msg("c", "call_0", "call_0")
	if k0, k1 := bpgPartKey(c, &c.Message.Parts[0]), bpgPartKey(c, &c.Message.Parts[1]); k0 == k1 {
		t.Fatalf("two parts of one message share widget key %q", k0)
	}
	if k, again := bpgPartKey(a, &a.Message.Parts[0]), bpgPartKey(a, &a.Message.Parts[0]); k != again {
		t.Fatalf("key not stable: %q vs %q", k, again)
	}
}

// TestBpgLoadKeepsPendingBeforeWindow verifies that loading a widget document
// before a window is attached retains w.pending instead of dropping the HTML,
// and that Attach / rcSync keep remote chat Apps pointing at the parent's
// current window.
func TestBpgLoadKeepsPendingBeforeWindow(t *testing.T) {
	parent := New()
	t.Cleanup(parent.Close)
	kid := New()
	t.Cleanup(kid.Close)
	kid.rc.parent = parent
	kid.rc.host = "host-1"
	parent.rc.kids = map[string]*App{"host-1": kid}

	// Simulate post function updated on parent; rcSync must mirror it.
	called := false
	parent.post = func(fn func()) { called = true; fn() }
	kid.rcSync()
	if kid.post == nil {
		t.Fatal("rcSync did not sync parent post to remote kid")
	}
	kid.post(func() {})
	if !called {
		t.Fatal("remote kid post did not invoke parent post")
	}

	// Loading before a window exists must preserve w.pending so the document
	// loads once the web view is created.
	w := &bpgWidget{a: kid, key: "k-pending", html: "<div>hello</div>"}
	w.sync(paletteLight, false)
	if w.pending == "" {
		t.Fatal("expected w.pending to hold full document when window is not yet attached")
	}
	if w.fullHTML != "<div>hello</div>" {
		t.Fatalf("fullHTML = %q, want %q", w.fullHTML, "<div>hello</div>")
	}
}
