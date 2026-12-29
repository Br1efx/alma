package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Non-destructive annotation of composer draft images: opening a draft image
// from the composer (ux25AttOpen) enters lightbox draft mode. Marking it up
// and clicking Done stores the marks on cmpAtt.anno without calling cmpSend
// or mutating the composer text, so the user can annotate several draft images
// in sequence and send them together when ready. On send, annotated drafts
// are flattened, uploaded, and paired with structured alma-image-edit blocks
// that preserve the user's own message text.

// cmpAttAnno holds non-destructive annotation state attached to a composer
// draft image.
type cmpAttAnno struct {
	cw, ch  float32
	regions []gwRegion
	note    string
}

func (d *cmpAttAnno) hasContent() bool {
	return d != nil && (len(d.regions) > 0 || strings.TrimSpace(d.note) != "")
}

func (d *cmpAttAnno) clone() *cmpAttAnno {
	if d == nil {
		return nil
	}
	cp := &cmpAttAnno{cw: d.cw, ch: d.ch, note: d.note}
	if len(d.regions) > 0 {
		cp.regions = make([]gwRegion, len(d.regions))
		for i, r := range d.regions {
			cp.regions[i] = r
			cp.regions[i].pts = append([][2]float32(nil), r.pts...)
		}
	}
	return cp
}

// gwLbDraft identifies the composer draft batch shown in the Lightbox window.
type gwLbDraft struct {
	key    string   // composer key ("" = new-chat home composer)
	attIDs []string // parallel to gwLb.images: cmpAtt.id of each image
}

// gwOpenLightboxDraft opens the Lightbox window in composer-draft mode on
// images (with attIDs parallel to images) starting at index.
func (a *App) gwOpenLightboxDraft(key string, images []api.GwImage, attIDs []string, index int) {
	if len(images) == 0 || len(images) != len(attIDs) {
		return
	}
	a.gwOpenLightboxFull(images, index, len(images), false, false)
	a.gw().lb.draft = &gwLbDraft{
		key:    key,
		attIDs: append([]string(nil), attIDs...),
	}
}

// gwLbDraftAtt returns the composer key and live draft attachment for lb's
// current image, or ("", nil) when lb is not in draft mode or the attachment
// was removed.
func (a *App) gwLbDraftAtt(lb *gwLb) (string, *cmpAtt) {
	if lb == nil || lb.draft == nil || lb.idx < 0 || lb.idx >= len(lb.draft.attIDs) {
		return "", nil
	}
	id := lb.draft.attIDs[lb.idx]
	for _, at := range a.cmp.atts[lb.draft.key] {
		if at.id == id {
			return lb.draft.key, at
		}
	}
	return lb.draft.key, nil
}

// gwStartAnno creates the annotator state for u, restoring saved draft marks
// when the image is an annotated composer draft.
func (a *App) gwStartAnno(lb *gwLb, u string, pic *gwPic) *gwAnno {
	an := gwNewAnno(u, pic)
	if lb != nil && lb.draft != nil {
		an.draft = true
		if _, at := a.gwLbDraftAtt(lb); at != nil && at.anno != nil {
			an.loadDraft(at.anno)
		}
	}
	return an
}

func (an *gwAnno) loadDraft(d *cmpAttAnno) {
	if d == nil {
		return
	}
	an.regions = make([]*gwRegion, len(d.regions))
	for i, r := range d.regions {
		cp := r
		cp.id = i + 1
		cp.index = i + 1
		cp.pts = append([][2]float32(nil), r.pts...)
		an.regions[i] = &cp
	}
	an.nextID = len(an.regions)
	an.note = d.note
	an.sel = 0
	an.redo = nil
}

func (an *gwAnno) toDraft() *cmpAttAnno {
	note := strings.TrimSpace(an.note)
	if len(an.regions) == 0 && note == "" {
		return nil
	}
	regions := make([]gwRegion, len(an.regions))
	for i, r := range an.regions {
		regions[i] = *r
		regions[i].index = i + 1
		regions[i].pts = append([][2]float32(nil), r.pts...)
	}
	return &cmpAttAnno{cw: an.cw, ch: an.ch, regions: regions, note: an.note}
}

// gwAnnoApplyDraft saves marks onto the composer draft attachment without
// sending any message. With multiple draft images in the lightbox it returns
// to preview mode so the user can page to the next image; with a single image
// it closes the lightbox. Returns false when lb is not in draft mode.
func (a *App) gwAnnoApplyDraft(lb *gwLb) bool {
	if lb == nil || lb.draft == nil {
		return false
	}
	an := lb.anno
	if an == nil {
		return true
	}
	if _, at := a.gwLbDraftAtt(lb); at != nil {
		at.anno = an.toDraft()
	}
	lb.annotate = false
	lb.annoDirect = false
	lb.anno = nil
	if a.win != nil {
		a.win.Invalidate()
	}
	if len(lb.images) <= 1 {
		gwLbClose(a)
	}
	return true
}

// gwLbDrawDraftMarks paints saved draft marks on top of the lightbox preview
// image so the user sees them immediately after clicking Done or when paging.
func gwLbDrawDraftMarks(pt *ui.Painter, r ui.Rect, d *cmpAttAnno) {
	if d == nil || len(d.regions) == 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	cw, ch := d.cw, d.ch
	if cw <= 0 {
		cw = r.W
	}
	if ch <= 0 {
		ch = r.H
	}
	an := &gwAnno{cw: cw, ch: ch}
	k := r.W / cw
	for i := range d.regions {
		gwPaintRegion(pt, r, an, &d.regions[i], k, true)
	}
}

// cmpAttAnnoBadge draws a lightweight corner badge on an annotated draft
// image thumbnail in the composer.
func (a *App) cmpAttAnnoBadge(c *ui.Context, p *theme.Palette, at *cmpAtt) {
	if !at.anno.hasContent() {
		return
	}
	tip := i18n.T("chat.imageAnnotate.annotatedBadge", "Annotated")
	if n := len(at.anno.regions); n > 0 {
		tip += " (" + strconv.Itoa(n) + ")"
	}
	const side, ring = 14, 1.5
	b := ui.Box(c.Key("anno-badge")).Absolute().Right(-2.5-ring).Top(-2.5-ring).
		Size(side+2*ring, side+2*ring).Radius(side/2+ring).
		Background(p.Background).Padding(ring).Tooltip(tip).Label(tip).PassThrough()
	b.Children(func() {
		ui.Box(c).Size(side, side).Radius(side/2).Background(p.Primary).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, gwiPencil).Size(8.5, 8.5).TextColor(p.PrimaryForeground)
		})
	})
}

func cmpHasAnnotatedAtts(atts []*cmpAtt) bool {
	for _, at := range atts {
		if at.anno.hasContent() {
			return true
		}
	}
	return false
}

func cmpAnnotatedFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "annotated-image.png"
	}
	ext := filepath.Ext(name)
	if strings.EqualFold(ext, ".png") {
		return name
	}
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		return "annotated-image.png"
	}
	return base + ".png"
}

func cmpDraftAnnoImageLabel(imgIdx, totalImgs int, name string) string {
	name = strings.TrimSpace(name)
	if totalImgs <= 1 {
		return name
	}
	if name != "" {
		return fmt.Sprintf("#%d %s", imgIdx, name)
	}
	return fmt.Sprintf("#%d", imgIdx)
}

// cmpDraftAnnoBlock formats one annotated draft image's structured
// <system-reminder> block. Returns "" when the image has no region labels and
// no overall note (the flattened marks on the image itself still go out).
func cmpDraftAnnoBlock(label string, anno *cmpAttAnno) string {
	if anno == nil {
		return ""
	}
	type item struct {
		I int    `json:"i"`
		C string `json:"c"`
		L string `json:"l"`
	}
	var lines []string
	items := []item{}
	for _, r := range anno.regions {
		if l := strings.TrimSpace(r.label); l != "" {
			lines = append(lines, gwCircled(r.index)+" "+l)
			items = append(items, item{r.index, r.color, l})
		}
	}
	note := strings.TrimSpace(anno.note)
	if len(items) == 0 && note == "" {
		return ""
	}
	cd := struct {
		R []item `json:"r"`
		N string `json:"n,omitempty"`
		F string `json:"f,omitempty"`
		D bool   `json:"d"`
	}{R: items, N: note, F: label, D: true}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(cd)
	rem := []string{"alma-image-edit:" + strings.TrimSpace(buf.String())}
	if label != "" {
		rem = append(rem, i18n.T("chat.imageAnnotate.prompt.draftHeader", "Annotations on {{name}} (numbers match the marks on the attached image):", "name", label))
	} else {
		rem = append(rem, i18n.T("chat.imageAnnotate.prompt.draftHeaderUnnamed", "Image annotations (numbers match the marks on the attached image):"))
	}
	rem = append(rem, lines...)
	if note != "" {
		rem = append(rem, i18n.T("chat.imageAnnotate.prompt.overallLabel", "Overall: ")+note)
	}
	return "<system-reminder>\n" + strings.Join(rem, "\n") + "\n</system-reminder>"
}

// cmpDraftAnnotationsText builds the grouped <system-reminder> blocks for all
// annotated draft images in atts, preserving attachment order.
func cmpDraftAnnotationsText(atts []*cmpAtt) string {
	totalImgs := 0
	for _, at := range atts {
		if cmpBitmap(at.mediaType) {
			totalImgs++
		}
	}
	var blocks []string
	imgIdx := 0
	for _, at := range atts {
		if cmpBitmap(at.mediaType) {
			imgIdx++
		}
		if !at.anno.hasContent() {
			continue
		}
		label := cmpDraftAnnoImageLabel(imgIdx, totalImgs, cmpAnnotatedFilename(at.name))
		if blk := cmpDraftAnnoBlock(label, at.anno); blk != "" {
			blocks = append(blocks, blk)
		}
	}
	return strings.Join(blocks, "\n\n")
}

// cmpAppendDraftAnnotations appends structured draft annotation blocks to the
// user's own message text without altering or overwriting the user's text.
func cmpAppendDraftAnnotations(userText string, atts []*cmpAtt) string {
	ann := cmpDraftAnnotationsText(atts)
	if ann == "" {
		return userText
	}
	if strings.TrimSpace(userText) == "" {
		return ann
	}
	return strings.TrimRight(userText, "\r\n") + "\n\n" + ann
}

// cmpCaptureAnnoCache snapshots any already-decoded image bytes from gwFull on
// the UI thread before flattening runs in a background goroutine.
func (a *App) cmpCaptureAnnoCache(atts []*cmpAtt) map[string][]byte {
	full := a.gw().full
	out := map[string][]byte{}
	for _, at := range atts {
		if !at.anno.hasContent() || at.dataURL == "" {
			continue
		}
		if pic := full[at.dataURL]; pic != nil && len(pic.data) > 0 {
			out[at.id] = pic.data
		}
	}
	return out
}

// cmpPrepareAnnotatedAtts flattens and uploads every annotated draft image in
// atts, returning a send-ready copy of atts while leaving the originals intact.
func (a *App) cmpPrepareAnnotatedAtts(ctx context.Context, cl *api.Client, atts []*cmpAtt, cached map[string][]byte) ([]*cmpAtt, error) {
	out := make([]*cmpAtt, len(atts))
	for i, at := range atts {
		if !at.anno.hasContent() {
			out[i] = at
			continue
		}
		data := cached[at.id]
		if len(data) == 0 {
			var err error
			data, err = gwFetchBytes(a, cl, at.dataURL)
			if err != nil {
				return nil, err
			}
		}
		cw, ch := at.anno.cw, at.anno.ch
		if cw <= 0 || ch <= 0 {
			if src, _, err := ui.DecodeUpright(data); err == nil {
				b := src.Bounds()
				cw, ch = float32(b.Dx()), float32(b.Dy())
				if s := float32(gwAnnoCanvasCap) / max(cw, ch, 1); s < 1 {
					cw, ch = float32(int(cw*s+.5)), float32(int(ch*s+.5))
				}
			}
		}
		snap := &gwAnno{cw: max(cw, 1), ch: max(ch, 1)}
		flat, err := gwFlatten(data, snap, at.anno.regions)
		if err != nil {
			return nil, err
		}
		up, err := cl.GwUploadImage(ctx, flat, "image/png")
		if err != nil {
			return nil, err
		}
		mt := up.MediaType
		if mt == "" {
			mt = "image/png"
		}
		cp := *at
		cp.name = cmpAnnotatedFilename(at.name)
		cp.mediaType = mt
		cp.size = int64(len(flat))
		cp.dataURL = up.URL
		cp.slices = nil
		cp.anno = nil
		if img, _, derr := ui.DecodeUpright(flat); derr == nil {
			b := img.Bounds()
			side := min(b.Dx(), b.Dy())
			if side > 0 {
				x0, y0 := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
				var sq image.Image = img
				if si, ok := img.(interface {
					SubImage(image.Rectangle) image.Image
				}); ok {
					sq = si.SubImage(image.Rect(x0, y0, x0+side, y0+side))
				}
				cp.thumb = ui.NewBitmap(cmpScale(sq, min(80, side), min(80, side)))
			}
		}
		out[i] = &cp
	}
	return out, nil
}

// cmpSubmitWithAnnotatedAtts flattens and uploads annotated draft images off
// the UI thread, then dispatches the combined message through the normal send
// path. On failure it restores the draft text and original annotated drafts.
func (a *App) cmpSubmitWithAnnotatedAtts(key, text, rawDraft string, atts []*cmpAtt, steer, bg bool) {
	cl := a.client
	cached := a.cmpCaptureAnnoCache(atts)
	a.cmp.submitting = true
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
		defer cancel()
		sentAtts, err := a.cmpPrepareAnnotatedAtts(ctx, cl, atts, cached)
		a.update(func() {
			a.cmp.submitting = false
			if err != nil {
				a.showError(err.Error())
				if strings.TrimSpace(a.draft[key]) == "" && rawDraft != "" {
					if a.draft == nil {
						a.draft = map[string]string{}
					}
					a.draft[key] = rawDraft
				}
				if a.cmp.atts == nil {
					a.cmp.atts = map[string][]*cmpAtt{}
				}
				a.cmp.atts[key] = append(atts, a.cmp.atts[key]...)
				return
			}
			finalText := cmpAppendDraftAnnotations(text, atts)
			a.n3aReplyTake(key)
			a.cmpDispatchSend(key, finalText, sentAtts, steer, bg)
		})
	}()
}
