package web

import (
	"math"
	"testing"
)

func TestBackingSizeFractionalZoomAndDPI(t *testing.T) {
	dpis := []float64{1.0, 1.25, 1.5, 1.75, 2.0}
	zooms := []float64{0.67, 0.75, 0.8, 0.9, 1.0, 1.1, 1.25, 1.5, 1.75}
	sizes := [][2]int{
		{1920, 919},
		{1920, 1080},
		{1440, 900},
		{1366, 768},
		{2560, 1440},
	}
	for _, dpi := range dpis {
		for _, zoom := range zooms {
			// Chrome exposes devicePixelRatio from a float32 zoom factor.
			dpr := float64(float32(dpi * zoom))
			for _, sz := range sizes {
				physW, physH := sz[0], sz[1]
				cases := [][2]float64{
					// Exact float64 division.
					{float64(physW) / dpr, float64(physH) / dpr},
					// Blink LayoutUnit (1/64 CSS px) quantized getBoundingClientRect.
					{math.Round((float64(physW)/dpr)*64) / 64, math.Round((float64(physH)/dpr)*64) / 64},
					// Float32 quantized getBoundingClientRect.
					{float64(float32(float64(physW) / dpr)), float64(float32(float64(physH) / dpr))},
				}
				for _, css := range cases {
					w, h, pw, ph := backingSize(css[0], css[1], dpr, 0, 0)
					if pw != physW || ph != physH {
						t.Fatalf("dpi=%g zoom=%g dpr=%g css=(%g,%g): got %dx%d, want %dx%d",
							dpi, zoom, dpr, css[0], css[1], pw, ph, physW, physH)
					}
					// Package ui converts (w, h, scale) to float32 before rounding to
					// scene dimensions: both sides must agree on the exact pixel size.
					uiW := int(math.Round(float64(float32(w)) * float64(float32(dpr))))
					uiH := int(math.Round(float64(float32(h)) * float64(float32(dpr))))
					if uiW != physW || uiH != physH {
						t.Fatalf("dpi=%g zoom=%g dpr=%g: ui round-trip got %dx%d, want %dx%d",
							dpi, zoom, dpr, uiW, uiH, physW, physH)
					}
				}
			}
		}
	}
}

func TestBackingSizeDevicePixelContentBox(t *testing.T) {
	// Subpixel-positioned container snapped to 101x51 device pixels despite
	// 100.4x50.4 CSS rect.
	w, h, pw, ph := backingSize(100.4, 50.4, 1.0, 101, 51)
	if pw != 101 || ph != 51 || w != 101 || h != 51 {
		t.Fatalf("devicePixelContentBoxSize: got dips=(%g,%g) px=%dx%d, want (101,51) 101x51", w, h, pw, ph)
	}

	// Stale ResizeObserver values from before a window resize must be ignored.
	w, h, pw, ph = backingSize(1200, 700, 1.0, 1920, 919)
	if pw != 1200 || ph != 700 || w != 1200 || h != 700 {
		t.Fatalf("stale dev size: got dips=(%g,%g) px=%dx%d, want (1200,700) 1200x700", w, h, pw, ph)
	}
}

func TestBackingSizeDegenerate(t *testing.T) {
	for _, c := range []struct {
		cssW, cssH, scale float64
		wantW, wantH      int
	}{
		{0, 100, 1, 0, 0},
		{100, 0, 1, 0, 0},
		{-10, 100, 1, 0, 0},
		{math.NaN(), 100, 1, 0, 0},
		{100, math.Inf(1), 1, 0, 0},
		{100, 50, 0, 100, 50},
		{100, 50, math.NaN(), 100, 50},
		{0.2, 0.2, 1, 1, 1},
	} {
		_, _, pw, ph := backingSize(c.cssW, c.cssH, c.scale, 0, 0)
		if pw != c.wantW || ph != c.wantH {
			t.Errorf("backingSize(%g, %g, %g) = %dx%d, want %dx%d",
				c.cssW, c.cssH, c.scale, pw, ph, c.wantW, c.wantH)
		}
	}
}
