package web

import "math"

// backingSize computes the canvas backing store dimensions in device pixels
// and the matching DIP size for getBoundingClientRect width/height,
// devicePixelRatio, and optional ResizeObserver devicePixelContentBoxSize.
//
// Rounding instead of ceiling keeps the WebGL backing store 1:1 with the
// canvas's physical CSS box at fractional browser zooms and OS scales (such
// as 90%, 110%, or 125%): a +1px mismatch forces the browser compositor to
// bilinearly resample the canvas, leaving the left edge sharp while blurring
// centered content by ~0.5px.
func backingSize(cssW, cssH, scale float64, devW, devH int) (w, h float64, pw, ph int) {
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		scale = 1
	}
	if cssW <= 0 || cssH <= 0 || math.IsNaN(cssW) || math.IsNaN(cssH) || math.IsInf(cssW, 0) || math.IsInf(cssH, 0) {
		return 0, 0, 0, 0
	}
	pw = max(int(math.Round(cssW*scale)), 1)
	ph = max(int(math.Round(cssH*scale)), 1)
	// Trust ResizeObserver's devicePixelContentBoxSize when it agrees with
	// the current CSS rect * DPR, rejecting stale values from before a resize.
	if devW > 0 && devH > 0 &&
		math.Abs(float64(devW)-cssW*scale) <= 1.5 &&
		math.Abs(float64(devH)-cssH*scale) <= 1.5 {
		pw, ph = devW, devH
	}
	return float64(pw) / scale, float64(ph) / scale, pw, ph
}
