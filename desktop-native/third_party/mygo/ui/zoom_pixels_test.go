package ui

import (
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

func TestFramePixelsExactAtFractionalScaleAndZoom(t *testing.T) {
	scales := []float32{0.8, 0.9, 1.0, 1.1, 1.125, 1.25, 1.375, 1.5, 1.75}
	zooms := []float32{1, 16.0 / 13.0}
	viewports := [][2]int{
		{1920, 919},
		{1920, 1080},
		{2560, 1440},
	}
	for _, vp := range viewports {
		physW, physH := vp[0], vp[1]
		for _, scale := range scales {
			winW := float32(float64(physW) / float64(scale))
			winH := float32(float64(physH) / float64(scale))
			for _, zoom := range zooms {
				tester := NewTester(func(c *Context) {
					if zoom != 1 {
						c.SetZoom(zoom)
					}
					Box(c).Fill().Background(RGB(244, 244, 246)).Children(func() {
						Column(c).Fill().Children(func() {
							Column(c).WidthPercent(100).MaxWidth(880).AlignSelf(Center).Children(func() {
								Box(c).Height(48).Background(RGB(255, 255, 255)).Border(1, RGB(228, 228, 230))
							})
						})
						// Full-bleed 1px window border, matching SettingsView on Windows/Web.
						Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Border(1, RGB(228, 228, 230))
					})
				}, physW, physH)
				tester.SetRendering(false)
				tester.h.w, tester.h.h = winW, winH
				tester.SetScale(scale)

				s := tester.h.last
				if s == nil {
					t.Fatalf("vp=%dx%d scale=%g zoom=%g: no scene painted", physW, physH, scale, zoom)
				}
				if s.Width != physW || s.Height != physH {
					t.Fatalf("vp=%dx%d scale=%g zoom=%g: scene size = %dx%d, want %dx%d",
						physW, physH, scale, zoom, s.Width, s.Height, physW, physH)
				}
				// Verify the full-bleed window border spans 0..physW and 0..physH
				// with no 1px gap on the right or bottom edge.
				var foundBorder bool
				for _, op := range s.Ops {
					if op.Kind == scene.OpFill && scene.HasBorder(op.Border) &&
						op.Rect.X == 0 && op.Rect.Y == 0 &&
						op.Rect.W == float32(physW) && op.Rect.H == float32(physH) {
						foundBorder = true
						break
					}
				}
				if !foundBorder {
					t.Fatalf("vp=%dx%d scale=%g zoom=%g: full-bleed border did not align to %dx%d",
						physW, physH, scale, zoom, physW, physH)
				}
			}
		}
	}
}

func TestPixelExtentEdgeCases(t *testing.T) {
	if got := pixelExtent(0, 1.25); got != 0 {
		t.Fatalf("zero dips: got %d, want 0", got)
	}
	if got := pixelExtent(100, 0); got != 0 {
		t.Fatalf("zero scale: got %d, want 0", got)
	}
	if got := pixelExtent(0.2, 1); got != 1 {
		t.Fatalf("tiny positive dips: got %d, want 1", got)
	}
}
