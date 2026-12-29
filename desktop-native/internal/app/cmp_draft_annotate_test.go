package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func cmpDraftTestPNG(t *testing.T, r, g, b uint8) ([]byte, ui.ImageSource) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 120, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 120; x++ {
			img.Set(x, y, color.RGBA{r, g, b, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	src, err := ui.DecodeImage(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), src
}

func cmpDraftTestApp(t *testing.T) (*App, *threadState, chan func()) {
	t.Helper()
	a, ts := liveApp()
	t.Cleanup(a.Close)
	posts := make(chan func(), 64)
	a.post = func(fn func()) {
		posts <- fn
	}
	a.cmpInit()
	a.defaultModel = "p:m"
	a.socket = &api.Socket{}
	return a, ts, posts
}

func cmpDraftWaitPost(t *testing.T, posts chan func()) {
	t.Helper()
	select {
	case fn := <-posts:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for UI thread update")
	}
}

// Draft image annotation saves marks non-destructively onto cmpAtt without
// triggering cmpSend or polluting the composer input text. Reopening restores
// the marks for further edits, and clearing them removes the annotation state.
func TestCmpDraftAnnotateSavesWithoutSending(t *testing.T) {
	a, ts, _ := cmpDraftTestApp(t)
	key := a.current
	a.draft[key] = "Please check this layout"

	pngBytes, src := cmpDraftTestPNG(t, 40, 120, 200)
	origURL := "http://127.0.0.1:1/uploads/login.png"
	at := &cmpAtt{id: "att-1", name: "login.png", mediaType: "image/png", size: int64(len(pngBytes)), dataURL: origURL, thumb: src}
	a.cmp.atts[key] = []*cmpAtt{at}

	w, h := ui.ImageSize(src)
	a.gw().full[origURL] = &gwPic{src: src, data: pngBytes, w: w, h: h}

	closed := 0
	prevClose := gwLbClose
	gwLbClose = func(*App) { closed++ }
	defer func() { gwLbClose = prevClose }()

	imgs, attIDs, idx := a.ux25DraftSet(key, at)
	if len(imgs) != 1 || idx != 0 || attIDs[0] != "att-1" {
		t.Fatalf("unexpected draft set: imgs=%d idx=%d ids=%v", len(imgs), idx, attIDs)
	}
	a.gwOpenLightboxDraft(key, imgs, attIDs, idx)
	lb := &a.gw().lb
	lb.annotate = true

	tt := ui.NewTester(a.gwLightboxView, 1000, 700)
	tt.Frame()
	if lb.anno == nil || !lb.anno.draft {
		t.Fatalf("expected draft annotator, got %+v", lb.anno)
	}

	// Confirm button reads "Done" (not "Apply edit").
	doneLabel := i18n.T("chat.imageAnnotate.done", "Done")
	if _, ok := tt.Find(doneLabel); !ok {
		t.Fatalf("expected %q button in draft mode, texts=%v", doneLabel, tt.Texts())
	}
	if _, ok := tt.Find(i18n.T("chat.imageAnnotate.apply", "Apply edit")); ok {
		t.Fatalf("did not expect Apply edit button in draft mode")
	}

	// Add a region and overall note, then apply in draft mode.
	lb.anno.regions = []*gwRegion{{
		id: 1, index: 1, tool: "rect", color: "#ef4444",
		pts: [][2]float32{{0.1, 0.2}, {0.5, 0.6}}, label: "Button misaligned",
	}}
	lb.anno.note = "Keep spacing consistent"
	tt.Frame()

	prevMsgs := len(ts.data.Messages)
	a.gwAnnoApply(lb, &lb.images[lb.idx], a.gw().full[origURL])

	// Must NOT call cmpSend or touch the composer draft text.
	if len(ts.data.Messages) != prevMsgs {
		t.Fatalf("draft Done sent a message (messages %d -> %d)", prevMsgs, len(ts.data.Messages))
	}
	if a.draft[key] != "Please check this layout" {
		t.Fatalf("draft text mutated to %q", a.draft[key])
	}
	if at.dataURL != origURL {
		t.Fatalf("original image URL overwritten: got %q want %q", at.dataURL, origURL)
	}
	if !at.anno.hasContent() || len(at.anno.regions) != 1 || at.anno.regions[0].label != "Button misaligned" || at.anno.note != "Keep spacing consistent" {
		t.Fatalf("draft annotation not saved on cmpAtt: %+v", at.anno)
	}
	if closed != 1 {
		t.Fatalf("single draft image Done should close lightbox once, closed=%d", closed)
	}

	// Composer chip renders the lightweight annotated badge.
	viewTT := ui.NewTester(a.View, 1100, 760)
	viewTT.Frame()
	viewTT.Frame()
	if _, ok := viewTT.Find(i18n.T("chat.imageAnnotate.annotatedBadge", "Annotated") + " (1)"); !ok {
		t.Fatalf("expected annotated badge on composer chip; texts=%v", viewTT.Texts())
	}

	// Reopening annotate mode restores the previous regions and note for editing.
	a.gwOpenLightboxDraft(key, imgs, attIDs, 0)
	lb.annotate = true
	tt.Frame()
	if lb.anno == nil || len(lb.anno.regions) != 1 || lb.anno.regions[0].label != "Button misaligned" || lb.anno.note != "Keep spacing consistent" {
		t.Fatalf("reopening draft did not restore marks: %+v", lb.anno)
	}

	// Clearing all marks and clicking Done clears at.anno.
	lb.anno.clear()
	lb.anno.note = ""
	a.gwAnnoApply(lb, &lb.images[lb.idx], a.gw().full[origURL])
	if at.anno != nil {
		t.Fatalf("expected cleared draft annotation to be nil, got %+v", at.anno)
	}
}

// With multiple draft images in the composer, Done saves the current image's
// marks and returns to the lightbox preview so the user can page to the next
// image and continue annotating without closing or sending.
func TestCmpDraftAnnotateMultiImageSequential(t *testing.T) {
	a, ts, _ := cmpDraftTestApp(t)
	// Also verify new-chat composer (key == "") allows draft annotation.
	key := ""

	b1, src1 := cmpDraftTestPNG(t, 30, 80, 160)
	b2, src2 := cmpDraftTestPNG(t, 160, 80, 30)
	u1, u2 := "http://127.0.0.1:1/uploads/a.png", "http://127.0.0.1:1/uploads/b.png"
	at1 := &cmpAtt{id: "att-1", name: "a.png", mediaType: "image/png", dataURL: u1, thumb: src1}
	at2 := &cmpAtt{id: "att-2", name: "b.png", mediaType: "image/png", dataURL: u2, thumb: src2}
	a.cmp.atts[key] = []*cmpAtt{at1, at2}
	w1, h1 := ui.ImageSize(src1)
	w2, h2 := ui.ImageSize(src2)
	a.gw().full[u1] = &gwPic{src: src1, data: b1, w: w1, h: h1}
	a.gw().full[u2] = &gwPic{src: src2, data: b2, w: w2, h: h2}

	closed := 0
	prevClose := gwLbClose
	gwLbClose = func(*App) { closed++ }
	defer func() { gwLbClose = prevClose }()

	imgs, attIDs, idx := a.ux25DraftSet(key, at1)
	if len(imgs) != 2 || idx != 0 {
		t.Fatalf("expected 2 draft images at idx 0, got len=%d idx=%d", len(imgs), idx)
	}
	a.gwOpenLightboxDraft(key, imgs, attIDs, idx)
	lb := &a.gw().lb
	tt := ui.NewTester(a.gwLightboxView, 1000, 700)
	tt.Frame()

	// New-chat draft (empty ThreadID) still shows the Annotate button.
	if _, ok := tt.Find(i18n.T("herdr.annotate.action", "Annotate")); !ok {
		t.Fatalf("expected Annotate button on new-chat draft image, texts=%v", tt.Texts())
	}

	prevMsgs := len(ts.data.Messages)

	// Annotate image 1 and finish -> stays in lightbox preview (not closed).
	lb.annotate = true
	tt.Frame()
	lb.anno.regions = []*gwRegion{{id: 1, index: 1, tool: "ellipse", color: "#ef4444", pts: [][2]float32{{0.2, 0.2}, {0.4, 0.4}}, label: "First issue"}}
	a.gwAnnoApply(lb, &lb.images[lb.idx], a.gw().full[u1])
	if closed != 0 || lb.annotate {
		t.Fatalf("multi-image Done should return to preview without closing: closed=%d annotate=%v", closed, lb.annotate)
	}

	// Page to image 2, annotate it, and finish.
	a.gwLbNext()
	if lb.idx != 1 {
		t.Fatalf("expected lb.idx=1 after gwLbNext, got %d", lb.idx)
	}
	lb.annotate = true
	tt.Frame()
	lb.anno.regions = []*gwRegion{{id: 1, index: 1, tool: "arrow", color: "#06b6d4", pts: [][2]float32{{0.1, 0.1}, {0.6, 0.6}}, label: "Second issue"}}
	a.gwAnnoApply(lb, &lb.images[lb.idx], a.gw().full[u2])

	if len(ts.data.Messages) != prevMsgs {
		t.Fatalf("annotating 2 draft images sent a message")
	}
	if !at1.anno.hasContent() || at1.anno.regions[0].label != "First issue" {
		t.Fatalf("first image annotation lost: %+v", at1.anno)
	}
	if !at2.anno.hasContent() || at2.anno.regions[0].label != "Second issue" {
		t.Fatalf("second image annotation lost: %+v", at2.anno)
	}
}

// Sending a composer message with multiple annotated draft images flattens and
// uploads only the annotated images on send, preserves the user's own text,
// avoids forcing image-editing redraw instructions, and groups annotations per
// image without overwriting each other.
func TestCmpSubmitFlattensAnnotatedDraftsAndPreservesUserText(t *testing.T) {
	a, ts, posts := cmpDraftTestApp(t)
	key := a.current

	b1, src1 := cmpDraftTestPNG(t, 20, 40, 120)
	b2, src2 := cmpDraftTestPNG(t, 120, 40, 20)
	_, src3 := cmpDraftTestPNG(t, 40, 120, 40)

	var mu sync.Mutex
	uploads := 0
	var uploadedPNGs [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/orig/a.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(b1)
		case r.Method == http.MethodGet && r.URL.Path == "/orig/b.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(b2)
		case r.Method == http.MethodPost && r.URL.Path == "/api/attachments/image":
			data, _ := io.ReadAll(r.Body)
			mu.Lock()
			uploads++
			n := uploads
			uploadedPNGs = append(uploadedPNGs, data)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url":       "/uploads/flat-" + strconv.Itoa(n) + ".png",
				"mediaType": "image/png",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a.client = api.NewClient(srv.URL)

	at1 := &cmpAtt{
		id: "att-1", name: "login.jpg", mediaType: "image/jpeg", dataURL: srv.URL + "/orig/a.png", thumb: src1,
		anno: &cmpAttAnno{
			cw: 120, ch: 90,
			regions: []gwRegion{{id: 1, index: 1, tool: "rect", color: "#ef4444", pts: [][2]float32{{0.1, 0.1}, {0.5, 0.5}}, label: "Button clipped"}},
			note:    "Check mobile width",
		},
	}
	at2 := &cmpAtt{
		id: "att-2", name: "plain.png", mediaType: "image/png", dataURL: srv.URL + "/orig/plain.png", thumb: src3,
	}
	at3 := &cmpAtt{
		id: "att-3", name: "settings.png", mediaType: "image/png", dataURL: srv.URL + "/orig/b.png", thumb: src2,
		anno: &cmpAttAnno{
			cw: 120, ch: 90,
			regions: []gwRegion{
				{id: 1, index: 1, tool: "ellipse", color: "#f59e0b", pts: [][2]float32{{0.2, 0.2}, {0.6, 0.6}}, label: "Wrong icon"},
				{id: 2, index: 2, tool: "arrow", color: "#06b6d4", pts: [][2]float32{{0.3, 0.7}, {0.8, 0.8}}, label: "Align right"},
			},
		},
	}
	a.cmp.atts[key] = []*cmpAtt{at1, at2, at3}

	prevMsgs := len(ts.data.Messages)
	if !a.cmpSubmit(key, "Please diagnose these UI bugs") {
		t.Fatal("cmpSubmit returned false")
	}

	// Wait for the flatten+upload goroutine to hand the prepared message back to the UI thread.
	cmpDraftWaitPost(t, posts)

	if len(ts.data.Messages) != prevMsgs+1 {
		t.Fatalf("expected 1 new optimistic message, got %d -> %d", prevMsgs, len(ts.data.Messages))
	}

	mu.Lock()
	gotUploads := uploads
	gotPNGs := append([][]byte(nil), uploadedPNGs...)
	mu.Unlock()
	if gotUploads != 2 {
		t.Fatalf("expected 2 flattened uploads (skipping unannotated plain.png), got %d", gotUploads)
	}
	for i, data := range gotPNGs {
		if !bytes.HasPrefix(data, []byte("\x89PNG")) {
			t.Fatalf("upload %d is not a PNG", i)
		}
	}

	sent := ts.data.Messages[len(ts.data.Messages)-1]
	parts := sent.Message.Parts
	if len(parts) != 4 {
		t.Fatalf("expected 1 text + 3 file parts, got %d: %+v", len(parts), parts)
	}
	sentText := parts[0].Text

	// User text is preserved and NOT replaced by forced image-edit redraw template.
	if !strings.HasPrefix(sentText, "Please diagnose these UI bugs") {
		t.Fatalf("user text not preserved at start: %q", sentText)
	}
	if strings.Contains(sentText, "do NOT generate a new image") {
		t.Fatalf("sent text must not include forced image-edit redraw directive: %q", sentText)
	}

	// Both annotated images have separate structured alma-image-edit blocks grouped per image.
	segs := msgSplitReminders(sentText)
	if msgLegacySingleImageEdit(segs) != nil {
		t.Fatal("draft multi-image annotations must not trigger legacy replace-whole-bubble path")
	}
	var edits []*msgImageEditMeta
	for _, sg := range segs {
		if sg.reminder {
			if ed := msgParseImageEdit(sg.text); ed != nil {
				edits = append(edits, ed)
			}
		}
	}
	if len(edits) != 2 {
		t.Fatalf("expected 2 structured alma-image-edit blocks, got %d in %q", len(edits), sentText)
	}
	if !edits[0].D || edits[0].F != "#1 login.png" || len(edits[0].R) != 1 || edits[0].R[0].L != "Button clipped" || edits[0].N != "Check mobile width" {
		t.Fatalf("first image edit metadata mismatch: %+v", edits[0])
	}
	if !edits[1].D || edits[1].F != "#3 settings.png" || len(edits[1].R) != 2 || edits[1].R[0].L != "Wrong icon" || edits[1].R[1].L != "Align right" {
		t.Fatalf("second image edit metadata mismatch: %+v", edits[1])
	}

	// Attached file URLs: annotated #1 and #3 point to flattened uploads; #2 stays original.
	if parts[1].URL != "/uploads/flat-1.png" || parts[1].Filename != "login.png" {
		t.Fatalf("first file part mismatch: %+v", parts[1])
	}
	if parts[2].URL != srv.URL+"/orig/plain.png" || parts[2].Filename != "plain.png" {
		t.Fatalf("unannotated file part mismatch: %+v", parts[2])
	}
	if parts[3].URL != "/uploads/flat-2.png" || parts[3].Filename != "settings.png" {
		t.Fatalf("third file part mismatch: %+v", parts[3])
	}

	// Rendering the sent user bubble preserves the user's text AND shows both cards.
	viewTT := ui.NewTester(a.View, 1100, 760)
	viewTT.Frame()
	viewTT.Frame()
	for _, want := range []string{"Please diagnose these UI bugs", "#1 login.png", "Button clipped", "#3 settings.png", "Wrong icon"} {
		if !viewTT.HasText(want) {
			t.Errorf("sent user bubble missing %q; texts=%v", want, viewTT.Texts())
		}
	}
}

// Single annotated draft image produces clean single-image metadata without a
// forced redraw directive, and preserves user text alongside the card.
func TestCmpDraftSingleImageFormat(t *testing.T) {
	at := &cmpAtt{
		id: "att-1", name: "shot.png", mediaType: "image/png",
		anno: &cmpAttAnno{
			cw: 120, ch: 90,
			regions: []gwRegion{{id: 1, index: 1, tool: "rect", color: "#ef4444", pts: [][2]float32{{0.1, 0.1}, {0.4, 0.4}}, label: "Fix typo"}},
		},
	}
	out := cmpAppendDraftAnnotations("Look at this screen", []*cmpAtt{at})
	if !strings.HasPrefix(out, "Look at this screen\n\n<system-reminder>\n") {
		t.Fatalf("unexpected formatted output: %q", out)
	}
	segs := msgSplitReminders(out)
	if msgLegacySingleImageEdit(segs) != nil {
		t.Fatal("draft single-image edit must keep user text instead of legacy whole-bubble replacement")
	}
	var ed *msgImageEditMeta
	for _, sg := range segs {
		if sg.reminder {
			ed = msgParseImageEdit(sg.text)
		}
	}
	if ed == nil || !ed.D || ed.F != "shot.png" || len(ed.R) != 1 || ed.R[0].L != "Fix typo" {
		t.Fatalf("unexpected parsed metadata: %+v", ed)
	}

	// Duplicate clipboard filenames ("image.png") stay cleanly separated by image index.
	d1 := &cmpAtt{
		id: "att-1", name: "image.png", mediaType: "image/png",
		anno: &cmpAttAnno{cw: 120, ch: 90, regions: []gwRegion{{id: 1, index: 1, tool: "rect", color: "#ef4444", pts: [][2]float32{{0.1, 0.1}, {0.3, 0.3}}, label: "Top bar"}}},
	}
	d2 := &cmpAtt{
		id: "att-2", name: "image.png", mediaType: "image/png",
		anno: &cmpAttAnno{cw: 120, ch: 90, regions: []gwRegion{{id: 1, index: 1, tool: "rect", color: "#06b6d4", pts: [][2]float32{{0.2, 0.2}, {0.5, 0.5}}, label: "Footer"}}},
	}
	dupOut := cmpAppendDraftAnnotations("Compare both screenshots", []*cmpAtt{d1, d2})
	var dupEdits []*msgImageEditMeta
	for _, sg := range msgSplitReminders(dupOut) {
		if sg.reminder {
			if m := msgParseImageEdit(sg.text); m != nil {
				dupEdits = append(dupEdits, m)
			}
		}
	}
	if len(dupEdits) != 2 || dupEdits[0].F != "#1 image.png" || dupEdits[1].F != "#2 image.png" {
		t.Fatalf("duplicate filenames not cleanly grouped: %+v", dupEdits)
	}

	// Shape-only mark (no region label and no overall note) keeps user text clean without an empty card.
	shapeOnly := &cmpAtt{
		id: "att-3", name: "circle.png", mediaType: "image/png",
		anno: &cmpAttAnno{cw: 120, ch: 90, regions: []gwRegion{{id: 1, index: 1, tool: "ellipse", color: "#ef4444", pts: [][2]float32{{0.1, 0.1}, {0.4, 0.4}}}}},
	}
	if got := cmpAppendDraftAnnotations("See the circled spot", []*cmpAtt{shapeOnly}); got != "See the circled spot" {
		t.Fatalf("shape-only mark should not emit an empty reminder card: %q", got)
	}
}

// Legacy history-image direct-send continues to upload and call cmpSend
// immediately with the original image-editing directive.
func TestGwAnnoHistoryDirectSendUnchanged(t *testing.T) {
	a, ts, posts := cmpDraftTestApp(t)
	tid := a.current

	pngBytes, src := cmpDraftTestPNG(t, 90, 90, 180)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/attachments/image" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url":       "/uploads/edited.png",
				"filePath":  "/tmp/edited.png",
				"mediaType": "image/png",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a.client = api.NewClient(srv.URL)

	u := "https://example.invalid/history.png"
	w, h := ui.ImageSize(src)
	a.gw().full[u] = &gwPic{src: src, data: pngBytes, w: w, h: h}
	lb := &a.gw().lb
	lb.draft = nil // history image, NOT draft mode
	lb.images = []api.GwImage{{ID: "h1", ThreadID: tid, URL: u, MediaType: "image/png"}}
	lb.idx = 0
	lb.annotate = true

	tt := ui.NewTester(a.gwLightboxView, 1000, 700)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("chat.imageAnnotate.apply", "Apply edit")); !ok {
		t.Fatalf("expected Apply edit button for history image, texts=%v", tt.Texts())
	}

	prevMsgs := len(ts.data.Messages)
	lb.anno.regions = []*gwRegion{{
		id: 1, index: 1, tool: "rect", color: "#ef4444",
		pts: [][2]float32{{0.1, 0.1}, {0.4, 0.4}}, label: "Remove watermark",
	}}
	a.gwAnnoApply(lb, &lb.images[0], a.gw().full[u])

	cmpDraftWaitPost(t, posts)

	if len(ts.data.Messages) != prevMsgs+1 {
		t.Fatalf("history image Apply edit expected 1 immediate send, got %d -> %d", prevMsgs, len(ts.data.Messages))
	}
	sent := ts.data.Messages[len(ts.data.Messages)-1]
	sentText := sent.Message.Parts[0].Text
	if !strings.Contains(sentText, "alma-image-edit:") || !strings.Contains(sentText, "Remove watermark") {
		t.Fatalf("history edit text missing expected marker/label: %q", sentText)
	}
	if msgLegacySingleImageEdit(msgSplitReminders(sentText)) == nil {
		t.Fatalf("history direct edit should still match legacy single-card rendering: %q", sentText)
	}
}

// Failed flatten/upload on send restores the draft text and original annotated
// attachment so the user does not lose their marks.
func TestCmpSubmitAnnotatedUploadFailureRestoresDraft(t *testing.T) {
	a, ts, posts := cmpDraftTestApp(t)
	key := a.current

	b1, src1 := cmpDraftTestPNG(t, 50, 50, 50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	a.client = api.NewClient(srv.URL)

	u := srv.URL + "/orig/a.png"
	w, h := ui.ImageSize(src1)
	a.gw().full[u] = &gwPic{src: src1, data: b1, w: w, h: h}
	at := &cmpAtt{
		id: "att-1", name: "a.png", mediaType: "image/png", dataURL: u, thumb: src1,
		anno: &cmpAttAnno{
			cw: 120, ch: 90,
			regions: []gwRegion{{id: 1, index: 1, tool: "rect", color: "#ef4444", pts: [][2]float32{{0.1, 0.1}, {0.4, 0.4}}, label: "Keep me"}},
		},
	}
	a.cmp.atts[key] = []*cmpAtt{at}

	prevMsgs := len(ts.data.Messages)
	if !a.cmpSubmit(key, "Don't lose this") {
		t.Fatal("cmpSubmit returned false")
	}

	cmpDraftWaitPost(t, posts)

	if len(ts.data.Messages) != prevMsgs {
		t.Fatalf("failed upload must not send a message")
	}
	if a.cmp.submitting {
		t.Fatal("submitting flag stayed true after failed upload")
	}
	if a.draft[key] != "Don't lose this" {
		t.Fatalf("draft text not restored: %q", a.draft[key])
	}
	if len(a.cmp.atts[key]) != 1 || !a.cmp.atts[key][0].anno.hasContent() {
		t.Fatalf("annotated attachment not restored: %+v", a.cmp.atts[key])
	}
}
