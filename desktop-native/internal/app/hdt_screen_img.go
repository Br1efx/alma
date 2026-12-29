package app

// Kitty graphics Unicode placeholder (U+10EEEE) rendering for Herdr terminal
// screens (hdtScreen). Programs running inside herdr-core (e.g. Claude Code
// with TERM_PROGRAM=ghostty) emit Kitty virtual placements (a=t / a=p,U=1)
// and print U+10EEEE cells colored with the image ID plus row/column combining
// diacritics. Without this, hdtScreen shapes U+10EEEE as missing-glyph tofu
// boxes in the ID color (often green) with stray diacritics overflowing the
// cell borders (#897).

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdtImgRun is a horizontal run of Kitty placeholder cells on one hdtRow that
// belong to the same virtual placement row.
type hdtImgRun struct {
	x, w, cellW float32
	imageID     uint32
	placementID uint32
	imgRow      int
	imgCol      int
	n           int
}

// hdtPlace tracks the previous placeholder cell on a row for Kitty's implicit
// continuation rules (omitted row/column/high-byte diacritics).
type hdtPlace struct {
	at        int // cell column on the row
	fg        uint32
	placement uint32
	row, col  int
	hi        int
}

func (p hdtPlace) imageID() uint32 {
	return uint32(p.hi)<<24 | (p.fg & 0xffffff)
}

// hdtExtractPlaceholders scans spanText (whose cell column starts at startCol)
// for Kitty U+10EEEE placeholder graphemes. It returns the display text with
// every placeholder grapheme replaced by a single ASCII space (so no tofu box
// or combining diacritic is ever drawn), updates imgRuns, advances cellCol,
// and updates before/hasBefore for continuation across adjacent spans.
func hdtExtractPlaceholders(spanText string, style herdr.AnsiStyle, startX, cellW float32, startCol int, before *hdtPlace, hasBefore *bool, imgRuns []hdtImgRun) (display string, endCol int, outRuns []hdtImgRun) {
	if !strings.ContainsRune(spanText, vtPlaceholder) {
		return spanText, startCol + herdr.TextWidth(spanText), imgRuns
	}
	var b strings.Builder
	b.Grow(len(spanText))
	col := startCol
	outRuns = imgRuns
	for _, gs := range herdr.Graphemes(spanText) {
		first, n := utf8.DecodeRuneInString(gs)
		if first != vtPlaceholder {
			b.WriteString(gs)
			col += herdr.CellWidth(gs)
			continue
		}
		// Replace the placeholder grapheme with a plain space so text layout,
		// cell alignment, and copy/selection stay clean even if no image exists.
		b.WriteByte(' ')

		var marks [3]int
		k := 0
		for _, r := range gs[n:] {
			m := vtPlaceMark(r)
			if m < 0 || k == len(marks) {
				break
			}
			marks[k] = m
			k++
		}
		p := hdtPlace{at: col, fg: style.FgKitty, placement: style.UlKitty}
		next := *hasBefore && before.at == col-1 && before.fg == style.FgKitty && before.placement == style.UlKitty
		switch {
		case k == 0 && next:
			p.row, p.col, p.hi = before.row, before.col+1, before.hi
		case k == 1 && next && before.row == marks[0]:
			p.row, p.col, p.hi = marks[0], before.col+1, before.hi
		case k == 2 && next && before.row == marks[0] && before.col+1 == marks[1]:
			p.row, p.col, p.hi = marks[0], marks[1], before.hi
		default:
			p.row, p.col, p.hi = marks[0], marks[1], marks[2]
		}
		*before = p
		*hasBefore = true

		if id := p.imageID(); id != 0 {
			cellX := startX + float32(col-startCol)*cellW
			if last := len(outRuns) - 1; last >= 0 {
				r := &outRuns[last]
				if r.imageID == id && r.placementID == p.placement && r.imgRow == p.row &&
					r.imgCol+r.n == p.col && r.cellW == cellW &&
					math.Abs(float64(r.x+r.w-cellX)) < float64(cellW)*0.25 {
					r.n++
					r.w += cellW
					col++
					continue
				}
			}
			outRuns = append(outRuns, hdtImgRun{
				x:           cellX,
				w:           cellW,
				cellW:       cellW,
				imageID:     id,
				placementID: p.placement,
				imgRow:      p.row,
				imgCol:      p.col,
				n:           1,
			})
		}
		col++
	}
	return b.String(), col, outRuns
}

// hdtBitmapEntry caches one downloaded Kitty placement bitmap by URL.
type hdtBitmapEntry struct {
	bmp        *ui.Bitmap
	imgW, imgH int
	loading    bool
	failed     bool
}

// hdtScreenImages holds the pane's active Kitty virtual placements and their
// decoded bitmaps for painting in hdtPaintOn.
type hdtScreenImages struct {
	mu         sync.Mutex
	placements []herdr.ScreenImage
	bitmaps    map[string]*hdtBitmapEntry
}

// sync updates active placements from fs.Images and kicks off asynchronous
// fetches for any URL not yet cached.
func (s *hdtScreenImages) sync(imgs []herdr.ScreenImage, backend *herdr.Backend, redraw func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.placements = imgs
	if s.bitmaps == nil && len(imgs) > 0 {
		s.bitmaps = map[string]*hdtBitmapEntry{}
	}
	var toFetch []string
	activeURLs := map[string]bool{}
	for _, im := range imgs {
		if im.URL == "" {
			continue
		}
		activeURLs[im.URL] = true
		e := s.bitmaps[im.URL]
		if e == nil && backend != nil {
			s.bitmaps[im.URL] = &hdtBitmapEntry{loading: true}
			toFetch = append(toFetch, im.URL)
		}
	}
	if len(s.bitmaps) > 32 {
		for u, e := range s.bitmaps {
			if !activeURLs[u] && !e.loading {
				delete(s.bitmaps, u)
			}
		}
	}
	s.mu.Unlock()

	for _, url := range toFetch {
		go s.fetch(url, backend, redraw)
	}
}

func (s *hdtScreenImages) fetch(url string, backend *herdr.Backend, redraw func()) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	res, err := backend.Get(ctx, url)
	cancel()

	var bmp *ui.Bitmap
	var w, h int
	if err == nil && res.OK && len(res.Raw) > 0 {
		if img, _, derr := image.Decode(bytes.NewReader(res.Raw)); derr == nil {
			b := img.Bounds()
			if b.Dx() > 0 && b.Dy() > 0 {
				bmp = ui.NewBitmap(img)
				w, h = b.Dx(), b.Dy()
			}
		}
	}

	s.mu.Lock()
	if s.bitmaps == nil {
		s.bitmaps = map[string]*hdtBitmapEntry{}
	}
	if bmp != nil {
		s.bitmaps[url] = &hdtBitmapEntry{bmp: bmp, imgW: w, imgH: h}
	} else {
		s.bitmaps[url] = &hdtBitmapEntry{failed: true}
	}
	s.mu.Unlock()

	if bmp != nil && redraw != nil {
		redraw()
	}
}

// lookup returns the placement and loaded bitmap for (imageID, placementID).
// When placementID is 0, picks the image's lowest placement ID per Kitty spec.
func (s *hdtScreenImages) lookup(imageID, placementID uint32) (herdr.ScreenImage, *hdtBitmapEntry, bool) {
	if s == nil {
		return herdr.ScreenImage{}, nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var best herdr.ScreenImage
	found := false
	for _, p := range s.placements {
		if p.ID != imageID {
			continue
		}
		if placementID != 0 {
			if p.Placement == placementID {
				best, found = p, true
				break
			}
			continue
		}
		if !found || p.Placement < best.Placement {
			best, found = p, true
		}
	}
	if !found {
		return herdr.ScreenImage{}, nil, false
	}
	e := s.bitmaps[best.URL]
	if e == nil || e.bmp == nil {
		return herdr.ScreenImage{}, nil, false
	}
	return best, e, true
}

// drawRow paints all Kitty virtual-placement image slices on rw at (x, top).
func (s *hdtScreenImages) drawRow(pt *ui.Painter, rw *hdtRow, x, top float32, m hdtMetrics) {
	if s == nil || len(rw.imgs) == 0 || m.lh <= 0 {
		return
	}
	scale := pt.Scale()
	if scale <= 0 {
		scale = 1
	}
	for _, ir := range rw.imgs {
		if ir.cellW <= 0 || ir.n <= 0 {
			continue
		}
		pl, ent, ok := s.lookup(ir.imageID, ir.placementID)
		if !ok {
			continue
		}
		src, dst, ok := hdtImgSlice(ir, pl, ent.imgW, ent.imgH, m.lh, scale)
		if !ok {
			continue
		}
		dst.X += x + ir.x
		dst.Y += top
		pt.ImageRegion(ent.bmp, src, dst, ui.ImageOptions{})
	}
}

// hdtImgSlice computes the source rect (in image pixels) and destination rect
// (relative to the run's top-left in DIPs) for one placeholder run, fitting
// the image centered inside its virtual placement's cell box while preserving
// aspect ratio.
func hdtImgSlice(ir hdtImgRun, pl herdr.ScreenImage, imgW, imgH int, cellH, dpr float32) (src, dst ui.Rect, ok bool) {
	if imgW <= 0 || imgH <= 0 || ir.cellW <= 0 || cellH <= 0 {
		return src, dst, false
	}
	iw, ih := float32(imgW), float32(imgH)
	cw, ch := ir.cellW, cellH
	cols, rows := pl.Cols, pl.Rows
	if cols <= 0 && rows <= 0 {
		if dpr <= 0 {
			dpr = 1
		}
		cols = max(1, int(ceilDiv(iw, cw*dpr)))
		rows = max(1, int(ceilDiv(ih, ch*dpr)))
	} else if cols <= 0 {
		boxH := float32(rows) * ch
		cols = max(1, int(ceilDiv(iw*boxH/ih, cw)))
	} else if rows <= 0 {
		boxW := float32(cols) * cw
		rows = max(1, int(ceilDiv(ih*boxW/iw, ch)))
	}
	pw, ph := float32(cols)*cw, float32(rows)*ch
	fit := min(pw/iw, ph/ih)
	picX, picY := (pw-iw*fit)/2, (ph-ih*fit)/2
	picW, picH := iw*fit, ih*fit

	runX, runY := float32(ir.imgCol)*cw, float32(ir.imgRow)*ch
	runW, runH := float32(ir.n)*cw, ch

	x0, y0 := max(picX, runX), max(picY, runY)
	x1, y1 := min(picX+picW, runX+runW), min(picY+picH, runY+runH)
	if x1 <= x0 || y1 <= y0 {
		return src, dst, false
	}
	src = ui.Rect{
		X: (x0 - picX) / fit,
		Y: (y0 - picY) / fit,
		W: (x1 - x0) / fit,
		H: (y1 - y0) / fit,
	}
	dst = ui.Rect{
		X: x0 - runX,
		Y: y0 - runY,
		W: x1 - x0,
		H: y1 - y0,
	}
	return src, dst, true
}
