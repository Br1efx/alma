package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestQwNtWindowClear: a card's window is as tall as a full stack, and
// clear everywhere but the card, in both appearances. The theme's
// background once filled all of it behind the card.
func TestQwNtWindowClear(t *testing.T) {
	chime, speak, use, bottom := qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	hdnUseSystem = func() bool { return false } // the card window, not Linux's system daemon
	qwNtAtBottom = false                        // the top-right stack's tall window
	qwNt = qwNtManager{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom = chime, speak, use, bottom
		qwNt = qwNtManager{}
	})
	a := New()
	a.qwNtNotify(qwNtNotification{Title: "Inbox", Message: "2 new emails", CTA: "View"})
	it := qwNtTop()
	w, h := qwNtWindowSize(mygo.Rectangle{}) // no work area: the full stack
	tt := ui.NewTester(func(c *ui.Context) { a.qwNtItemView(c, it) }, w, h)
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		tt.Frame()
		tt.Advance(time.Second)
		img := tt.Image()
		b := img.Bounds()
		if _, ok := tt.Find("Inbox"); !ok {
			t.Fatalf("dark=%v: no card: %v", dark, tt.Texts())
		}
		for _, pt := range [][2]int{{b.Dx() / 2, b.Dy() * 3 / 4}, {4, b.Dy() - 4}, {b.Dx() / 2, b.Dy() / 2}} {
			if _, _, _, al := img.At(pt[0], pt[1]).RGBA(); al != 0 {
				t.Errorf("dark=%v: window not clear at %v below the card (alpha %d)", dark, pt, al>>8)
			}
		}
	}
}

// TestQwNtBottomCard: where notifications show at the bottom right
// (Windows), the window is one card tall and the card's bottom sits
// qwNtPadTop above the window's, whatever the card's height.
func TestQwNtBottomCard(t *testing.T) {
	chime, speak, use, bottom := qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	hdnUseSystem = func() bool { return false }
	qwNtAtBottom = true
	qwNt = qwNtManager{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom = chime, speak, use, bottom
		qwNt = qwNtManager{}
	})
	a := New()
	a.qwNtNotify(qwNtNotification{Title: "Inbox", Message: "2 new emails"})
	it := qwNtTop()
	w, h := qwNtWindowSize(mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040})
	if want := int(qwNtPadTop*2 + qwNtCardMaxH); h != want {
		t.Fatalf("window height %d, want %d", h, want)
	}
	tt := ui.NewTester(func(c *ui.Context) { a.qwNtItemView(c, it) }, w, h)
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Frame()
	img := tt.Image()
	// The lowest opaque row in the card's column.
	x, low := w/2, -1
	for y := 0; y < h; y++ {
		if _, _, _, al := img.At(x, y).RGBA(); al > 0x8000 {
			low = y
		}
	}
	if low < 0 {
		t.Fatal("no card drawn")
	}
	if gap := h - 1 - low; gap < int(qwNtPadTop)-4 || gap > int(qwNtPadTop)+4 {
		t.Errorf("card bottom %dpx above the window's, want about %v (card height %v)", gap, qwNtPadTop, it.cardH)
	}
}

// TestQwNtWindowReuse: a card's window is hidden when the card leaves and
// shown again for the next card, not closed and made anew. Each window
// cost a GPU device, swap chain and shaders on the UI thread, which on
// Windows froze the app as a notification came in. Cards on screen
// together (the macOS stack) still get a window each.
func TestQwNtWindowReuse(t *testing.T) {
	chime, speak, use, bottom, maxV := qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom, qwNtMaxVisible
	newWin, wins, onMain, area := qwNtNewWindow, qwNtWindows, qwNtOnMain, qwNtWorkArea
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	hdnUseSystem = func() bool { return false }
	qwNtAtBottom, qwNtMaxVisible = false, 5
	made := 0
	qwNtNewWindow = func(mygo.WindowOptions) *mygo.Window { made++; return nil }
	qwNtWindows = func(*App) bool { return true }
	qwNtOnMain = func(_ *App, fn func()) { fn() }
	qwNtWorkArea = func() mygo.Rectangle { return mygo.Rectangle{Width: 1920, Height: 1040} }
	qwNt = qwNtManager{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom, qwNtMaxVisible = chime, speak, use, bottom, maxV
		qwNtNewWindow, qwNtWindows, qwNtOnMain, qwNtWorkArea = newWin, wins, onMain, area
		qwNt = qwNtManager{}
	})
	a := New()
	leave := func(it *qwNtItem) {
		t.Helper()
		a.qwNtDismiss(it, 0)
		a.qwNtFinish(it)
		if it.card != nil || it.win != nil {
			t.Fatal("a card that left keeps its window")
		}
	}

	a.qwNtNotify(qwNtNotification{Title: "First", Message: "one"})
	first := qwNtTop()
	cw := first.card
	if made != 1 || cw == nil || cw.it != first {
		t.Fatalf("first card: %d windows made, card %+v", made, cw)
	}
	pw, ph := qwNtWindowSize(qwNtWorkArea())
	tt := ui.NewTester(func(c *ui.Context) { a.qwNtCardView(c, cw) }, pw, ph)
	tt.Frame()
	tt.Advance(time.Second)
	if _, ok := tt.Find("First"); !ok {
		t.Fatalf("first card not drawn: %v", tt.Texts())
	}
	leave(first)
	if len(qwNt.idle) != 1 || qwNt.idle[0] != cw || cw.it != nil {
		t.Fatalf("the window is not waiting for the next card: idle %v", qwNt.idle)
	}
	tt.Frame()
	if _, ok := tt.Find("First"); ok {
		t.Fatal("the idle window still draws the old card")
	}

	a.qwNtNotify(qwNtNotification{Title: "Second", Message: "two"})
	second := qwNtTop()
	if made != 1 {
		t.Fatalf("second card made a window of its own: %d made", made)
	}
	if second.card != cw || cw.it != second || len(qwNt.idle) != 0 {
		t.Fatal("second card is not in the first card's window")
	}
	tt.Frame()
	tt.Advance(time.Second)
	if _, ok := tt.Find("Second"); !ok {
		t.Fatalf("the reused window does not draw the second card: %v", tt.Texts())
	}

	// Two on screen at once need two windows; both are kept after.
	a.qwNtNotify(qwNtNotification{Title: "Third", Message: "three"})
	if made != 2 {
		t.Fatalf("a second card on screen: %d windows made, want 2", made)
	}
	third := qwNt.visible[1]
	leave(second)
	leave(third)
	if len(qwNt.idle) != 2 {
		t.Fatalf("idle windows %d, want 2", len(qwNt.idle))
	}
	a.qwNtNotify(qwNtNotification{Title: "Fourth", Message: "four"})
	a.qwNtNotify(qwNtNotification{Title: "Fifth", Message: "five"})
	if made != 2 {
		t.Fatalf("cards after a pause made %d windows, want 2 reused", made)
	}
}

// TestQwNtPollClickThroughTransitions locks down the Windows click-through
// state machine across pooled window reuse, unmeasured hit boxes, real OS
// style drift, dismissal, and stale ticks from an earlier card.
func TestQwNtPollClickThroughTransitions(t *testing.T) {
	chime, speak, use, bottom, maxV := qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom, qwNtMaxVisible
	newWin, wins, onMain, area := qwNtNewWindow, qwNtWindows, qwNtOnMain, qwNtWorkArea
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	hdnUseSystem = func() bool { return false }
	qwNtAtBottom, qwNtMaxVisible = true, 1
	made := 0
	qwNtNewWindow = func(mygo.WindowOptions) *mygo.Window { made++; return nil }
	qwNtWindows = func(*App) bool { return true }
	qwNtOnMain = func(_ *App, fn func()) { fn() }
	qwNtWorkArea = func() mygo.Rectangle { return mygo.Rectangle{Width: 2560, Height: 1392} }
	qwNt = qwNtManager{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom, qwNtMaxVisible = chime, speak, use, bottom, maxV
		qwNtNewWindow, qwNtWindows, qwNtOnMain, qwNtWorkArea = newWin, wins, onMain, area
		qwNt = qwNtManager{}
	})

	a := New()
	// Card 1 opens a window, then leaves so the pooled window returns to idle.
	a.qwNtNotify(qwNtNotification{Title: "Approval 1", Message: "Run tool", Sticky: true})
	first := qwNtTop()
	cw := first.card
	if made != 1 || cw == nil {
		t.Fatalf("first card: made=%d cw=%v", made, cw)
	}
	a.qwNtDismiss(first, 0)
	a.qwNtFinish(first)

	// Card 2 reuses the pooled window; before any frame renders, it.hit is empty
	// while it.fallbackHit covers the card slot so the pointer can enter clicks.
	a.qwNtNotify(qwNtNotification{Title: "Approval 2", Message: "Run tool again", Sticky: true})
	second := qwNtTop()
	if made != 1 || second.card != cw || cw.it != second {
		t.Fatalf("second card did not reuse pooled window: made=%d card=%v", made, second.card)
	}
	second.hitMu.Lock()
	gotHit, gotFallback, gotThrough := second.hit, second.fallbackHit, second.through
	second.hitMu.Unlock()
	if gotHit.W != 0 || gotFallback.W <= 0 || !gotThrough {
		t.Fatalf("reused initial state: hit=%+v fallback=%+v through=%v", gotHit, gotFallback, gotThrough)
	}

	// Pointer over the card while hit is still empty must turn click-through off
	// and request a frame to measure the real bounds.
	cx, cy := gotFallback.X+gotFallback.W/2, gotFallback.Y+gotFallback.H/2
	wantThrough, apply, needFrame := qwNtPollStep(second, cx, cy, true, true)
	if wantThrough || !apply || !needFrame {
		t.Fatalf("unmeasured pointer inside card: wantThrough=%v apply=%v needFrame=%v, want false,true,true", wantThrough, apply, needFrame)
	}

	// Real OS style drift (cached through=false while HWND still has
	// WS_EX_TRANSPARENT) must still request an apply to heal the window.
	wantThrough, apply, needFrame = qwNtPollStep(second, cx, cy, true, true)
	if wantThrough || !apply || !needFrame {
		t.Fatalf("OS drift recovery: wantThrough=%v apply=%v needFrame=%v, want false,true,true", wantThrough, apply, needFrame)
	}

	// Steady state when OS matches cached state: no redundant apply.
	wantThrough, apply, needFrame = qwNtPollStep(second, cx, cy, false, true)
	if wantThrough || apply || !needFrame {
		t.Fatalf("steady clickable before hit measured: wantThrough=%v apply=%v needFrame=%v, want false,false,true", wantThrough, apply, needFrame)
	}

	// Once qwNtFrame fills exact it.hit (shorter than max height), poll uses it
	// exclusively and stops requesting frames.
	measured := ui.Rect{X: gotFallback.X, Y: gotFallback.Y + 30, W: gotFallback.W, H: gotFallback.H - 30}
	second.hitMu.Lock()
	second.hit = measured
	second.hitMu.Unlock()

	// Point in the transparent strip above the measured card becomes click-through.
	wantThrough, apply, needFrame = qwNtPollStep(second, cx, gotFallback.Y+5, false, true)
	if !wantThrough || !apply || needFrame {
		t.Fatalf("above measured card: wantThrough=%v apply=%v needFrame=%v, want true,true,false", wantThrough, apply, needFrame)
	}
	// Point inside the measured card becomes clickable again.
	wantThrough, apply, needFrame = qwNtPollStep(second, cx, measured.Y+measured.H/2, true, true)
	if wantThrough || !apply || needFrame {
		t.Fatalf("inside measured card: wantThrough=%v apply=%v needFrame=%v, want false,true,false", wantThrough, apply, needFrame)
	}

	// Stale poll tick from card 1 must never touch the reused window now owned by card 2.
	var ignores []bool
	invalidates := 0
	if qwNtApplyPoll(cw, first, true, true, false, func(v bool) { ignores = append(ignores, v) }, func() { invalidates++ }) {
		t.Fatal("stale poll tick from previous card modified reused window")
	}
	if len(ignores) != 0 || invalidates != 0 {
		t.Fatalf("stale poll side effects: ignores=%v invalidates=%d", ignores, invalidates)
	}
	// Active tick for card 2 applies normally.
	if !qwNtApplyPoll(cw, second, false, true, false, func(v bool) { ignores = append(ignores, v) }, func() { invalidates++ }) {
		t.Fatal("active poll tick did not apply")
	}
	if len(ignores) != 1 || ignores[0] || invalidates != 1 {
		t.Fatalf("active poll side effects: ignores=%v invalidates=%d", ignores, invalidates)
	}

	// Dismissing the card disables hit-testing so the exiting card stays click-through.
	a.qwNtDismiss(second, 0)
	wantThrough, apply, needFrame = qwNtPollStep(second, cx, measured.Y+measured.H/2, true, true)
	if !wantThrough || apply || needFrame {
		t.Fatalf("exiting card: wantThrough=%v apply=%v needFrame=%v, want true,false,false", wantThrough, apply, needFrame)
	}
	if qwNtApplyPoll(cw, second, false, true, false, func(v bool) { ignores = append(ignores, v) }, func() { invalidates++ }) {
		t.Fatal("exiting card poll tick should be ignored")
	}
}

// TestQwNtStickyReducedMotionMeasuresHit verifies that a sticky approval card
// with reduced motion enabled (no running enter spring and no auto-dismiss
// timer) still schedules a second frame to populate it.hit and answers Allow
// and Deny across pooled window reuse.
func TestQwNtStickyReducedMotionMeasuresHit(t *testing.T) {
	chime, speak, use, bottom, maxV := qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom, qwNtMaxVisible
	newWin, wins, onMain, area := qwNtNewWindow, qwNtWindows, qwNtOnMain, qwNtWorkArea
	qwNtChime, qwNtSpeak = func() {}, func(*App, string) {}
	hdnUseSystem = func() bool { return false }
	qwNtAtBottom, qwNtMaxVisible = true, 1
	qwNtNewWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	qwNtWindows = func(*App) bool { return true }
	qwNtOnMain = func(_ *App, fn func()) { fn() }
	qwNtWorkArea = func() mygo.Rectangle { return mygo.Rectangle{Width: 2560, Height: 1392} }
	qwNt = qwNtManager{}
	t.Cleanup(func() {
		qwNtChime, qwNtSpeak, hdnUseSystem, qwNtAtBottom, qwNtMaxVisible = chime, speak, use, bottom, maxV
		qwNtNewWindow, qwNtWindows, qwNtOnMain, qwNtWorkArea = newWin, wins, onMain, area
		qwNt = qwNtManager{}
	})

	a := New()
	var got []string
	raise := func(title string) {
		a.qwNtNotify(qwNtNotification{
			Title:   title,
			Message: "Run command",
			Sticky:  true,
			Actions: []qwNtAction{
				{ID: "allow", Label: "Allow"},
				{ID: "deny", Label: "Deny", Destructive: true},
			},
			OnAction: func(id string) { got = append(got, title+":"+id) },
		})
	}
	// Set ReduceMotion before any card mounts (as on Windows with Animation
	// Effects disabled): SetPreferences runs an initial settle pass.
	pw, ph := qwNtWindowSize(qwNtWorkArea())
	var cw *qwNtCard
	tt := ui.NewTester(func(c *ui.Context) {
		if cw != nil {
			a.qwNtCardView(c, cw)
		}
	}, pw, ph)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})

	raise("Card 1")
	raise("Card 2")

	first := qwNtTop()
	cw = first.card

	// Frame 1 has empty frame.Bounds() and must schedule a follow-up frame even
	// with ReduceMotion + Sticky so t.settle() reaches frame 2 and fills it.hit
	// without needing another Advance, then stops requesting frames.
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("sticky card with ReduceMotion kept requesting frames after measuring it.hit")
	}
	first.hitMu.Lock()
	h1 := first.hit
	first.hitMu.Unlock()
	if h1.W <= 0 || h1.H <= 0 {
		t.Fatalf("card 1 hit rect not measured after settle: %+v", h1)
	}
	rAllow, ok := tt.Find("Allow")
	if !ok {
		t.Fatalf("Allow button missing: %v", tt.Texts())
	}
	ax, ay := rAllow.X+rAllow.W/2, rAllow.Y+rAllow.H/2
	if wantThrough, _, _ := qwNtPollStep(first, ax, ay, true, true); wantThrough {
		t.Fatalf("Allow button (%v,%v) fell outside measured hit %+v", ax, ay, h1)
	}
	tt.ClickAt(ax, ay)
	tt.Advance(time.Second)

	// Card 2 should now occupy the reused pooled window and likewise measure hit
	// in its settle pass and answer Deny.
	second := qwNtTop()
	if second == nil || second.n.Title != "Card 2" || second.card != cw {
		t.Fatalf("card 2 did not promote into reused window: %+v", second)
	}
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("card 2 on reused window kept requesting frames after measuring it.hit")
	}
	second.hitMu.Lock()
	h2 := second.hit
	second.hitMu.Unlock()
	if h2.W <= 0 || h2.H <= 0 {
		t.Fatalf("card 2 hit rect not measured on reused window: %+v", h2)
	}
	rDeny, ok := tt.Find("Deny")
	if !ok {
		t.Fatalf("Deny button missing on card 2: %v", tt.Texts())
	}
	dx, dy := rDeny.X+rDeny.W/2, rDeny.Y+rDeny.H/2
	if wantThrough, _, _ := qwNtPollStep(second, dx, dy, true, true); wantThrough {
		t.Fatalf("Deny button (%v,%v) fell outside measured hit %+v", dx, dy, h2)
	}
	tt.ClickAt(dx, dy)
	tt.Advance(time.Second)

	if len(got) != 2 || got[0] != "Card 1:allow" || got[1] != "Card 2:deny" {
		t.Fatalf("actions = %v, want [Card 1:allow Card 2:deny]", got)
	}
}
