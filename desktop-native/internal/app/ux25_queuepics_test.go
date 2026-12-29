package app

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A queued message's image shows as a thumbnail that opens the lightbox,
// and so does the composer's own image chip.
func TestUx25QueuePics(t *testing.T) {
	a, _ := liveApp()
	a.defaultModel = "p:m"
	id := a.current
	a.handleEvent(ev("message_added", mustMsg("m1", "user", "hello", 0)))
	tt := ui.NewTester(a.View, 1100, 760)
	thumb := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8)))
	pic := &cmpAtt{id: "i1", name: "shot.png", mediaType: "image/png", dataURL: "http://127.0.0.1:1/u/shot.png", thumb: thumb}
	a.cmp.queue[id] = []*cmpQueued{{id: "q1", content: "look", atts: []*cmpAtt{pic}}}
	for i := 0; i < 3; i++ {
		tt.Frame()
	}
	lb := &a.msgState().media.lb
	if err := tt.Click("shot.png"); err != nil {
		t.Fatalf("no thumbnail: %v %q", err, tt.Texts())
	}
	tt.Frame()
	if !lb.img.lb.open || len(lb.img.lb.imgs) != 1 || lb.img.lb.imgs[0].url != pic.dataURL {
		t.Fatalf("the thumbnail did not open the lightbox: %+v", lb.img.lb.imgs)
	}
	// With no text, the thumbnail is the message: no "[1 file(s)]" beside it.
	if l := ux25QueueLabel(&cmpQueued{atts: []*cmpAtt{pic}}); l != "" {
		t.Fatalf("an image-only queued message reads %q", l)
	}
	doc := &cmpAtt{id: "d1", name: "a.pdf", mediaType: "application/pdf"}
	if l := ux25QueueLabel(&cmpQueued{atts: []*cmpAtt{pic, doc}}); !strings.Contains(l, "1 ") {
		t.Fatalf("a queued message with a picture and a PDF reads %q", l)
	}

	// The composer's chip.
	lb.img.lb.open = false
	a.cmp.queue[id] = nil
	chip := &cmpAtt{id: "i2", name: "draft.png", mediaType: "image/png", dataURL: "http://127.0.0.1:1/u/draft.png", thumb: thumb}
	a.cmp.atts[id] = []*cmpAtt{chip}
	tt.Frame()
	tt.Frame()
	if err := tt.Click("draft.png"); err != nil {
		t.Fatalf("no chip: %v", err)
	}
	tt.Frame()
	if !lb.img.lb.open || lb.img.lb.imgs[0].url != chip.dataURL {
		t.Fatal("the chip did not open the lightbox")
	}
	// An upload still running has nothing to show yet.
	if ux25AttViewable(&cmpAtt{mediaType: "image/png", uploading: true}) {
		t.Fatal("an uploading image counts as viewable")
	}
}

// Multiple viewable images in the composer or in a queued message open the
// lightbox together, positioned at the clicked image so left/right navigation
// steps through the batch.
func TestUx25MultiImageLightbox(t *testing.T) {
	a, _ := liveApp()
	a.defaultModel = "p:m"
	id := a.current
	a.handleEvent(ev("message_added", mustMsg("m1", "user", "hello", 0)))
	tt := ui.NewTester(a.View, 1100, 760)
	thumb := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8)))
	mkPic := func(cid, name, url string) *cmpAtt {
		return &cmpAtt{id: cid, name: name, mediaType: "image/png", dataURL: url, thumb: thumb}
	}

	// Queued message with 3 viewable images, 1 PDF, and 1 uploading image.
	q1 := mkPic("q-1", "q1.png", "http://127.0.0.1:1/u/q1.png")
	q2 := mkPic("q-2", "q2.png", "http://127.0.0.1:1/u/q2.png")
	q3 := mkPic("q-3", "q3.png", "http://127.0.0.1:1/u/q3.png")
	doc := &cmpAtt{id: "q-doc", name: "spec.pdf", mediaType: "application/pdf", dataURL: "http://127.0.0.1:1/u/spec.pdf"}
	up := &cmpAtt{id: "q-up", name: "pending.png", mediaType: "image/png", uploading: true, dataURL: "http://127.0.0.1:1/u/pending.png"}
	a.cmp.queue[id] = []*cmpQueued{{id: "qmsg", content: "batch", atts: []*cmpAtt{q1, doc, q2, up, q3}}}
	for i := 0; i < 3; i++ {
		tt.Frame()
	}
	lb := &a.msgState().media.lb
	if err := tt.Click("q2.png"); err != nil {
		t.Fatalf("no queued thumbnail: %v %q", err, tt.Texts())
	}
	tt.Frame()
	if !lb.img.lb.open || len(lb.img.lb.imgs) != 3 || lb.img.lb.idx != 1 || lb.img.lb.counter != "2 / 3" {
		t.Fatalf("queued lightbox = open:%v len:%d idx:%d counter:%q imgs:%+v", lb.img.lb.open, len(lb.img.lb.imgs), lb.img.lb.idx, lb.img.lb.counter, lb.img.lb.imgs)
	}
	if lb.img.lb.imgs[0].url != q1.dataURL || lb.img.lb.imgs[1].url != q2.dataURL || lb.img.lb.imgs[2].url != q3.dataURL {
		t.Fatalf("queued lightbox order mismatch: %+v", lb.img.lb.imgs)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if lb.img.lb.idx != 2 || lb.img.lb.counter != "3 / 3" {
		t.Fatalf("after KeyRight: idx:%d counter:%q", lb.img.lb.idx, lb.img.lb.counter)
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if lb.img.lb.idx != 1 || lb.img.lb.counter != "2 / 3" {
		t.Fatalf("after KeyLeft: idx:%d counter:%q", lb.img.lb.idx, lb.img.lb.counter)
	}

	// Composer chips with 3 viewable images, 1 PDF, and 1 uploading image.
	lb.img.lb.open = false
	a.cmp.queue[id] = nil
	c1 := mkPic("c-1", "c1.png", "http://127.0.0.1:1/u/c1.png")
	c2 := mkPic("c-2", "c2.png", "http://127.0.0.1:1/u/c2.png")
	c3 := mkPic("c-3", "c3.png", "http://127.0.0.1:1/u/c3.png")
	a.cmp.atts[id] = []*cmpAtt{c1, doc, c2, up, c3}
	tt.Frame()
	tt.Frame()
	if err := tt.Click("c3.png"); err != nil {
		t.Fatalf("no composer chip: %v %q", err, tt.Texts())
	}
	tt.Frame()
	if !lb.img.lb.open || len(lb.img.lb.imgs) != 3 || lb.img.lb.idx != 2 || lb.img.lb.counter != "3 / 3" {
		t.Fatalf("composer lightbox = open:%v len:%d idx:%d counter:%q imgs:%+v", lb.img.lb.open, len(lb.img.lb.imgs), lb.img.lb.idx, lb.img.lb.counter, lb.img.lb.imgs)
	}
	if lb.img.lb.imgs[0].url != c1.dataURL || lb.img.lb.imgs[1].url != c2.dataURL || lb.img.lb.imgs[2].url != c3.dataURL {
		t.Fatalf("composer lightbox order mismatch: %+v", lb.img.lb.imgs)
	}

	// Duplicate URLs still track the exact clicked attachment pointer.
	dupA := mkPic("d-1", "dup1.png", "http://127.0.0.1:1/u/dup.png")
	dupB := mkPic("d-2", "dup2.png", "http://127.0.0.1:1/u/dup.png")
	if set := ux25AttImgSet([]*cmpAtt{dupA, dupB}, dupB, id); len(set.imgs) != 2 || set.idx != 1 {
		t.Fatalf("duplicate URL set = %+v, want len 2 idx 1", set)
	}
	// Missing target or single viewable image yields an empty set.
	if set := ux25AttImgSet([]*cmpAtt{dupA, dupB}, c1, id); len(set.imgs) != 0 {
		t.Fatalf("absent target yielded %+v", set)
	}
	if set := ux25AttImgSet([]*cmpAtt{c1, doc, up}, c1, id); len(set.imgs) != 0 {
		t.Fatalf("single viewable image yielded %+v", set)
	}
}
