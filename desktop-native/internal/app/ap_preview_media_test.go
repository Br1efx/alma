package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestApMediaDocErrorAndPlayRejection(t *testing.T) {
	vdoc := apVideoDoc("http://127.0.0.1:9/tok/f?u=clip.mp4")
	for _, want := range []string{
		"MEDIA_ERR_SRC_NOT_SUPPORTED",
		"MEDIA_ERR_DECODE",
		".catch(",
		"unhandledrejection",
	} {
		if !strings.Contains(vdoc, want) {
			t.Errorf("apVideoDoc missing %q", want)
		}
	}

	adoc := apAudioDoc("http://127.0.0.1:9/tok/f?u=clip.mp3", false)
	for _, want := range []string{
		"MEDIA_ERR_SRC_NOT_SUPPORTED",
		"MEDIA_ERR_DECODE",
		".catch(",
	} {
		if !strings.Contains(adoc, want) {
			t.Errorf("apAudioDoc missing %q", want)
		}
	}
}

func TestApMediaViewFailureFallbackAndRetry(t *testing.T) {
	a := &App{}
	ps := a.apS()

	t.Run("surfaces pv.web.failed with Retry and Open in default app", func(t *testing.T) {
		var opened int
		w := &apWeb{a: a, done: make(chan struct{}), failed: true}
		pv := &apPrev{
			key:     "ws\x00clip.mp4",
			ws:      "ws",
			path:    "clip.mp4",
			kind:    artKindVideo,
			web:     w,
			openExt: func() { opened++ },
		}
		ps.webs["file|"+pv.key] = w
		ps.pv = pv

		tt := ui.NewTester(func(c *ui.Context) {
			p := a.palette(c)
			ui.Column(c).Fill().Children(func() { a.apMediaView(c, p, pv, true) })
		}, 480, 320)
		tt.Frame()

		if _, ok := tt.Find("Retry"); !ok {
			t.Fatalf("expected Retry button when pv.web.failed is true")
		}
		if _, ok := tt.Find("Open in default app"); !ok {
			t.Fatalf("expected Open in default app button when pv.web.failed is true")
		}

		tt.Click("Open in default app")
		tt.Frame()
		if opened != 1 {
			t.Fatalf("openExt count = %d, want 1", opened)
		}

		tt.Click("Retry")
		tt.Frame()
		if !w.gone {
			t.Fatalf("Retry should destroy failed web view")
		}
		if pv.err != "" {
			t.Fatalf("Retry should clear pv.err, got %q", pv.err)
		}
	})

	t.Run("surfaces pv.err with Retry and hides external button when unavailable", func(t *testing.T) {
		w := &apWeb{a: a, done: make(chan struct{})}
		pv := &apPrev{
			key:  "ws\x00bad.mp4",
			ws:   "ws",
			path: "bad.mp4",
			kind: artKindVideo,
			web:  w,
			err:  "Unsupported video format or codec (MEDIA_ERR_SRC_NOT_SUPPORTED)",
		}
		ps.webs["file|"+pv.key] = w
		ps.pv = pv

		tt := ui.NewTester(func(c *ui.Context) {
			p := a.palette(c)
			ui.Column(c).Fill().Children(func() { a.apMediaView(c, p, pv, true) })
		}, 480, 320)
		tt.Frame()

		wantErr := "Failed to load video: Unsupported video format or codec (MEDIA_ERR_SRC_NOT_SUPPORTED)"
		if _, ok := tt.Find(wantErr); !ok {
			t.Fatalf("expected error text %q", wantErr)
		}
		if _, ok := tt.Find("Retry"); !ok {
			t.Fatalf("expected Retry button on media error")
		}
		if _, ok := tt.Find("Open in default app"); ok {
			t.Fatalf("did not expect Open in default app when openExt is nil")
		}
	})

	t.Run("uses Download file label in webFileUI mode", func(t *testing.T) {
		prevUI := webFileUI
		webFileUI = true
		t.Cleanup(func() { webFileUI = prevUI })

		var downloaded int
		w := &apWeb{a: a, done: make(chan struct{})}
		pv := &apPrev{
			key:     "ws\x00web.mp4",
			ws:      "ws",
			path:    "web.mp4",
			kind:    artKindVideo,
			web:     w,
			err:     "Could not decode video (MEDIA_ERR_DECODE)",
			openExt: func() { downloaded++ },
		}
		ps.webs["file|"+pv.key] = w
		ps.pv = pv

		tt := ui.NewTester(func(c *ui.Context) {
			p := a.palette(c)
			ui.Column(c).Fill().Children(func() { a.apMediaView(c, p, pv, true) })
		}, 480, 320)
		tt.Frame()

		if _, ok := tt.Find("Open in default app"); ok {
			t.Fatalf("webFileUI must not show Open in default app")
		}
		if _, ok := tt.Find(webDownloadLabel()); !ok {
			t.Fatalf("webFileUI must show %q", webDownloadLabel())
		}
		tt.Click(webDownloadLabel())
		tt.Frame()
		if downloaded != 1 {
			t.Fatalf("download count = %d, want 1", downloaded)
		}
	})
}
