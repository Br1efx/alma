package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The Reasoning picker opens only on click or keyboard activation, never
// on hover (GitHub: yetone/alma#554). Clicking toggles it, clicking
// outside or pressing Escape closes it, and Arrow/Enter/Space navigate
// and select options inside the open picker.
func TestCmpReasoningClickAndKeys(t *testing.T) {
	a, tt, trig, run := cmpCardsSeed(t)
	h := &a.cmp.effortP
	x, y := cmpCardsCenter(trig["Reasoning"])

	// Hovering does not open the picker.
	tt.Move(x, y)
	run(300 * time.Millisecond)
	if h.open || h.pres.was {
		t.Fatal("hovering Reasoning opened the picker")
	}

	// Clicking opens it.
	tt.ClickAt(x, y)
	run(40 * time.Millisecond)
	if !h.open {
		t.Fatal("clicking Reasoning did not open the picker")
	}

	// While open, hovering a sibling hover card does not open it over Reasoning.
	tt.Move(cmpCardsCenter(trig["Aspect ratio"]))
	run(300 * time.Millisecond)
	if a.cmp.aspectP.open || !h.open {
		t.Fatalf("hovering Aspect ratio while Reasoning open: aspect %v, reasoning %v", a.cmp.aspectP.open, h.open)
	}

	// Clicking the trigger again closes it.
	tt.ClickAt(x, y)
	run(40 * time.Millisecond)
	if h.open {
		t.Fatal("second click on Reasoning did not close the picker")
	}

	// Clicking opens it again, then clicking outside closes it.
	tt.ClickAt(x, y)
	run(40 * time.Millisecond)
	if !h.open {
		t.Fatal("re-clicking Reasoning did not open the picker")
	}
	tt.ClickAt(10, 10)
	run(40 * time.Millisecond)
	if h.open {
		t.Fatal("clicking outside did not close the Reasoning picker")
	}

	// Opening again and navigating with ArrowDown + Enter selects an effort.
	tt.ClickAt(x, y)
	run(40 * time.Millisecond)
	if !h.open {
		t.Fatal("clicking Reasoning did not open the picker for keyboard test")
	}
	m := a.cmpModel("c:m")
	opts := append([]string{"off"}, cmpAllowedEfforts(m)...)
	if len(opts) < 2 {
		t.Fatalf("expected at least 2 effort options, got %v", opts)
	}
	startIdx := max(0, slices.Index(opts, a.cmpEffort("t1", m)))
	want := opts[(startIdx+1)%len(opts)]
	tt.Key(0, ui.KeyDown)
	run(16 * time.Millisecond)
	tt.Key(0, ui.KeyEnter)
	run(16 * time.Millisecond)
	if got := a.cmpEffort("t1", m); got != want {
		t.Fatalf("after ArrowDown+Enter effort = %q, want %q", got, want)
	}

	// ArrowUp + Space moves back to the starting effort.
	wantBack := opts[startIdx]
	tt.Key(0, ui.KeyUp)
	run(16 * time.Millisecond)
	tt.Key(0, ui.KeySpace)
	run(16 * time.Millisecond)
	if got := a.cmpEffort("t1", m); got != wantBack {
		t.Fatalf("after ArrowUp+Space effort = %q, want %q", got, wantBack)
	}

	// Escape closes it.
	tt.Key(0, ui.KeyEscape)
	run(300 * time.Millisecond)
	if h.open {
		t.Fatal("Escape did not close the Reasoning picker")
	}

	// Hovering over the trigger again after Escape does not reopen it.
	tt.Move(x, y)
	run(300 * time.Millisecond)
	if h.open {
		t.Fatal("hovering Reasoning after Escape reopened the picker")
	}
}
