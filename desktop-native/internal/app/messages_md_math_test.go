package app

import (
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// mathInkCount counts pixels in rect [x0,x1) × [y0,y1) whose max RGB channel
// is at least 128 (drawn white ink over a black background).
func mathInkCount(img *image.RGBA, x0, y0, x1, y1 int) int {
	b := img.Bounds()
	x0, y0 = max(x0, b.Min.X), max(y0, b.Min.Y)
	x1, y1 = min(x1, b.Max.X), min(y1, b.Max.Y)
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			if px.R >= 128 || px.G >= 128 || px.B >= 128 {
				n++
			}
		}
	}
	return n
}

// TestMathDrawnBracketVisibleAtLowDPI reproduces #572: at Windows 100%/125%
// scaling, a tall bmatrix (4 rows, drawn by drawnDelim instead of KaTeX size
// glyphs) has stem width ~0.755 DIPs and tick height ~0.629 DIPs at 13px body
// size. Painter.Fill snaps edges independently, so subpixel X/Y offsets could
// collapse stems or ticks to 0 device pixels.
func TestMathDrawnBracketVisibleAtLowDPI(t *testing.T) {
	const tex = `\begin{bmatrix}
x_A\\y_A\\z_A\\1
\end{bmatrix}
=
\begin{bmatrix}
R&t\\
0&1
\end{bmatrix}
\begin{bmatrix}
x_B\\y_B\\z_B\\1
\end{bmatrix}`
	box, ok := mathLayout(tex, textBody, true)
	if !ok {
		t.Fatal("formula did not lay out")
	}

	l := &mLayout{base: textBody * mKaTeXScale}
	em := l.em(0)
	h := 4.8 * em // 4-row bmatrix height -> drawnDelim
	for _, r := range []rune{'[', ']', 0x230a, 0x230b, 0x2308, 0x2309} {
		db := l.drawnDelim(r, h, em)
		for _, scale := range []float32{1.0, 1.25, 1.5, 2.0} {
			for step := 0; step < 10; step++ {
				off := float32(step) * 0.1
				tt := ui.NewTester(func(c *ui.Context) {
					ui.Box(c).Size(60, 140).Background(ui.Hex("#000000")).Draw(func(p *ui.Painter, rect ui.Rect) {
						db.paint(p, rect.X+10+off, rect.Y+10+off+db.h, ui.Hex("#ffffff"))
					})
				}, 60, 140)
				tt.SetScale(scale)
				tt.Frame()
				img := tt.Image()

				// Middle third of the bracket (pure vertical stem, no ticks).
				yMid0 := int((10 + off + h*0.35) * scale)
				yMid1 := int((10 + off + h*0.65) * scale)
				x0 := int((10 + off) * scale)
				x1 := int((10+off+db.w)*scale) + 2
				stemInk := mathInkCount(img, x0, yMid0, x1, yMid1)
				if stemInk < (yMid1-yMid0)/2 {
					t.Fatalf("delim %U scale=%.2f off=%.1f: missing vertical stem (ink=%d in %d rows)",
						r, scale, off, stemInk, yMid1-yMid0)
				}

				// Top and bottom ticks where present.
				minTick := int(0.45 * db.w * scale)
				if r != 0x230a && r != 0x230b {
					yTop0 := int((10+off)*scale) - 2
					yTop1 := int((10+off)*scale) + int(3*scale) + 2
					if topInk := mathInkCount(img, x0, yTop0, x1, yTop1); topInk < minTick {
						t.Fatalf("delim %U scale=%.2f off=%.1f: missing top tick (ink=%d, want>=%d)",
							r, scale, off, topInk, minTick)
					}
				}
				if r != 0x2308 && r != 0x2309 {
					yBot0 := int((10+off+h)*scale) - int(3*scale) - 2
					yBot1 := int((10+off+h)*scale) + 2
					if botInk := mathInkCount(img, x0, yBot0, x1, yBot1); botInk < minTick {
						t.Fatalf("delim %U scale=%.2f off=%.1f: missing bottom tick (ink=%d, want>=%d)",
							r, scale, off, botInk, minTick)
					}
				}
			}
		}
	}

	// Render the full #572 equation at Windows 100% and 125% DPI and verify
	// both leftmost and rightmost 4-row column vector brackets have visible
	// vertical stems across every subpixel offset.
	for _, scale := range []float32{1.0, 1.25} {
		for step := 0; step < 10; step++ {
			off := float32(step) * 0.1
			w := int(box.w) + 30
			hpx := int(box.h+box.d) + 30
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Box(c).Size(float32(w), float32(hpx)).Background(ui.Hex("#000000")).Draw(func(p *ui.Painter, rect ui.Rect) {
					box.paint(p, rect.X+10+off, rect.Y+10+off+box.h, ui.Hex("#ffffff"))
				})
			}, w, hpx)
			tt.SetScale(scale)
			tt.Frame()
			img := tt.Image()

			ry0 := int((10 + off + (box.h+box.d)*0.3) * scale)
			ry1 := int((10 + off + (box.h+box.d)*0.7) * scale)
			// Leftmost bracket '[' sits within the first 10 DIPs of box.w.
			lx0 := int((10 + off - 1) * scale)
			lx1 := int((10 + off + 10) * scale)
			if ink := mathInkCount(img, lx0, ry0, lx1, ry1); ink < (ry1-ry0)/2 {
				t.Fatalf("#572 equation scale=%.2f off=%.1f: left bracket stem missing (ink=%d in %d rows)",
					scale, off, ink, ry1-ry0)
			}
			// Rightmost bracket ']' sits within the last 10 DIPs of box.w.
			rx0 := int((10 + off + box.w - 10) * scale)
			rx1 := int((10 + off + box.w + 2) * scale)
			if ink := mathInkCount(img, rx0, ry0, rx1, ry1); ink < (ry1-ry0)/2 {
				t.Fatalf("#572 equation scale=%.2f off=%.1f: right bracket stem missing (ink=%d in %d rows)",
					scale, off, ink, ry1-ry0)
			}
		}
	}
}

// TestMathThinRulesVisibleAtLowDPI reproduces #71: fraction bars, radical
// overbars, boxed frames and arrow shafts have thickness mRule*em ≈ 0.63 DIPs
// at 13px body size, which could round to 0 device pixels at 100%-150% DPI.
func TestMathThinRulesVisibleAtLowDPI(t *testing.T) {
	l := &mLayout{base: textBody * mKaTeXScale}
	em := l.em(0)
	th := mRule * em
	ruleBox := &mBox{
		w:     30,
		h:     2,
		d:     2,
		items: []mItem{mRuleItem(0, 0, 30, th)},
	}
	for _, scale := range []float32{1.0, 1.25, 1.5, 2.0} {
		for step := 0; step < 10; step++ {
			off := float32(step) * 0.1
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Box(c).Size(60, 30).Background(ui.Hex("#000000")).Draw(func(p *ui.Painter, rect ui.Rect) {
					ruleBox.paint(p, rect.X+10+off, rect.Y+10+off, ui.Hex("#ffffff"))
				})
			}, 60, 30)
			tt.SetScale(scale)
			tt.Frame()
			img := tt.Image()
			ink := mathInkCount(img, 0, 0, img.Bounds().Dx(), img.Bounds().Dy())
			minInk := int(25 * scale)
			if ink < minInk {
				t.Fatalf("mRuleItem scale=%.2f off=%.1f: thin rule vanished (ink=%d, want>=%d)", scale, off, ink, minInk)
			}
		}
	}

	// Verify boxed frame renders all 4 sides at 100% DPI across fractional offsets.
	boxed, ok := mathLayout(`\boxed{x}`, textBody, true)
	if !ok {
		t.Fatal(`\boxed{x} did not lay out`)
	}
	for step := 0; step < 10; step++ {
		off := float32(step) * 0.1
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Size(80, 60).Background(ui.Hex("#000000")).Draw(func(p *ui.Painter, rect ui.Rect) {
				boxed.paint(p, rect.X+10+off, rect.Y+10+off+boxed.h, ui.Hex("#ffffff"))
			})
		}, 80, 60)
		tt.SetScale(1.0)
		tt.Frame()
		img := tt.Image()
		x0, x1 := int(10+off)-1, int(10+off+boxed.w)+2
		y0, y1 := int(10+off)-1, int(10+off+boxed.h+boxed.d)+2
		if mathInkCount(img, x0, y0, x1, y0+3) < int(boxed.w)-4 {
			t.Fatalf("boxed top edge missing at off=%.1f", off)
		}
		if mathInkCount(img, x0, y1-3, x1, y1+1) < int(boxed.w)-4 {
			t.Fatalf("boxed bottom edge missing at off=%.1f", off)
		}
		if mathInkCount(img, x0, y0, x0+3, y1) < int(boxed.h+boxed.d)-4 {
			t.Fatalf("boxed left edge missing at off=%.1f", off)
		}
		if mathInkCount(img, x1-3, y0, x1+1, y1) < int(boxed.h+boxed.d)-4 {
			t.Fatalf("boxed right edge missing at off=%.1f", off)
		}
	}
}

func mathTestMarkdownView(src string) func(c *ui.Context) {
	p := paletteDark
	var o markdown.Options
	o.Extensions = parser.Default | parser.ExtDollarMath
	o.Math = func(c *ui.Context, tex string) {
		msgMathBlock(c, p, tex, textBody, p.Foreground, p.MutedForeground, theme.FontMono)
	}
	o.InlineMath = msgInlineMath(p.Foreground)
	return func(c *ui.Context) {
		ui.Column(c).Size(600, 400).Padding(16).Background(p.Background).Children(func() {
			markdown.View(c, src, &o)
		})
	}
}

// TestMathBlockCopyViaHoverAndContextMenu verifies #572's copy-LaTeX entry
// points: hovering a display math block exposes a Copy LaTeX button and
// right-clicking opens a context menu with Copy LaTeX; both preserve matrix
// environments, line breaks, and subscripts/superscripts.
func TestMathBlockCopyViaHoverAndContextMenu(t *testing.T) {
	const wantMatrix = "\\begin{bmatrix}\nx_A\\\\y_A\\\\z_A\\\\1\n\\end{bmatrix}\n=\n\\begin{bmatrix}\nR&t\\\\\n0&1\n\\end{bmatrix}\n\\begin{bmatrix}\nx_B\\\\y_B\\\\z_B\\\\1\n\\end{bmatrix}"
	const wantSecond = `E = mc^2`
	md := "Before.\n\n\\[\n" + wantMatrix + "\n\\]\n\nBetween.\n\n$$\n" + wantSecond + "\n$$\n"

	// Reset cached block state so copiedAt starts zero.
	clear(msgMdBlocks)
	tt := ui.NewTester(mathTestMarkdownView(md), 600, 400)
	tt.Frame()

	copyLabel := i18n.T("streamdown.copyLatex", "Copy LaTeX")
	copiedLabel := i18n.T("codeBlock.copied", "Copied!")

	// 1. Right-click the first formula and choose Copy LaTeX.
	tt.SetClipboard("")
	if err := tt.RightClick(wantMatrix); err != nil {
		t.Fatalf("RightClick matrix formula: %v", err)
	}
	if err := tt.ChooseMenuItem(copyLabel); err != nil {
		t.Fatalf("ChooseMenuItem(%q): %v", copyLabel, err)
	}
	if got := tt.Clipboard(); got != wantMatrix {
		t.Fatalf("right-click copy got:\n%q\nwant:\n%q", got, wantMatrix)
	}
	if !strings.Contains(tt.Clipboard(), `\begin{bmatrix}`) || !strings.Contains(tt.Clipboard(), `x_A\\y_A`) {
		t.Fatalf("copied LaTeX lost matrix structure: %q", tt.Clipboard())
	}

	// 2. Right-click the second formula and verify only that single formula is copied.
	tt.SetClipboard("")
	if err := tt.RightClick(wantSecond); err != nil {
		t.Fatalf("RightClick second formula: %v", err)
	}
	if err := tt.ChooseMenuItem(copyLabel); err != nil {
		t.Fatalf("ChooseMenuItem(%q) on second formula: %v", copyLabel, err)
	}
	if got := tt.Clipboard(); got != wantSecond {
		t.Fatalf("second formula right-click copy got %q, want %q", got, wantSecond)
	}

	// 3. Advance past the 2s copied feedback window, hover the first formula,
	// and click its hover Copy LaTeX button.
	tt.Advance(2500 * time.Millisecond)
	tt.SetClipboard("")
	rect, ok := tt.Find(wantMatrix)
	if !ok {
		t.Fatal("matrix formula element not found")
	}
	tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Advance(200 * time.Millisecond)
	if err := tt.Click(copyLabel); err != nil {
		t.Fatalf("Click(%q) hover button: %v", copyLabel, err)
	}
	if got := tt.Clipboard(); got != wantMatrix {
		t.Fatalf("hover button copy got:\n%q\nwant:\n%q", got, wantMatrix)
	}
	if _, ok := tt.Find(copiedLabel); !ok {
		t.Errorf("expected %q feedback label after copying", copiedLabel)
	}
}

// TestMathBlockCopyFallbackUnparseable verifies that even when a display math
// block falls back to raw TeX, right-clicking still offers Copy LaTeX.
func TestMathBlockCopyFallbackUnparseable(t *testing.T) {
	const rawTex = `\unknownmacro{x_1} + y^2`
	clear(msgMdBlocks)
	tt := ui.NewTester(mathTestMarkdownView("$$\n"+rawTex+"\n$$\n"), 600, 200)
	tt.Frame()
	tt.SetClipboard("")

	copyLabel := i18n.T("streamdown.copyLatex", "Copy LaTeX")
	if err := tt.RightClick(rawTex); err != nil {
		t.Fatalf("RightClick fallback TeX: %v", err)
	}
	if err := tt.ChooseMenuItem(copyLabel); err != nil {
		t.Fatalf("ChooseMenuItem(%q) on fallback TeX: %v", copyLabel, err)
	}
	if got := tt.Clipboard(); got != rawTex {
		t.Fatalf("fallback copy got %q, want %q", got, rawTex)
	}
}
