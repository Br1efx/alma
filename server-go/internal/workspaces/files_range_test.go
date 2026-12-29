package workspaces

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestServeContentRangeClampingAnd416(t *testing.T) {
	reg := router.New("")
	RegisterAbs(reg)

	dir := t.TempDir()
	payload := bytes.Repeat([]byte("0123456789abcdef"), 64) // 1024 bytes
	mp4 := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(mp4, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	emptyMP4 := filepath.Join(dir, "empty.mp4")
	if err := os.WriteFile(emptyMP4, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	do := func(method, filePath, rangeHdr string) (*httptest.ResponseRecorder, error) {
		target := "/api/files-abs-binary?path=" + url.QueryEscape(filePath)
		req := httptest.NewRequest(method, target, nil)
		if rangeHdr != "" {
			req.Header.Set("Range", rangeHdr)
		}
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatalf("no route for %s %s", method, target)
		}
		rec := httptest.NewRecorder()
		err := rt.Handler(rec, req, nil, false)
		return rec, err
	}

	t.Run("end >= size clamps to size-1", func(t *testing.T) {
		w, err := do(http.MethodGet, mp4, "bytes=0-99999")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w.Code != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", w.Code)
		}
		if got := w.Header().Get("Content-Range"); got != "bytes 0-1023/1024" {
			t.Fatalf("Content-Range = %q, want bytes 0-1023/1024", got)
		}
		if got := w.Header().Get("Content-Length"); got != "1024" {
			t.Fatalf("Content-Length = %q, want 1024", got)
		}
		if got := w.Header().Get("Content-Type"); got != "video/mp4" {
			t.Fatalf("Content-Type = %q, want video/mp4", got)
		}
		if !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatalf("body len = %d, want full 1024-byte payload", w.Body.Len())
		}
	})

	t.Run("tail probe with end >= size clamps cleanly", func(t *testing.T) {
		w, err := do(http.MethodGet, mp4, "bytes=500-99999")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w.Code != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", w.Code)
		}
		if got := w.Header().Get("Content-Range"); got != "bytes 500-1023/1024" {
			t.Fatalf("Content-Range = %q, want bytes 500-1023/1024", got)
		}
		if got := w.Header().Get("Content-Length"); got != "524" {
			t.Fatalf("Content-Length = %q, want 524", got)
		}
		if !bytes.Equal(w.Body.Bytes(), payload[500:]) {
			t.Fatalf("body mismatch for tail probe")
		}
	})

	t.Run("open-ended bytes=0- returns full 206", func(t *testing.T) {
		w, err := do(http.MethodGet, mp4, "bytes=0-")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w.Code != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", w.Code)
		}
		if got := w.Header().Get("Content-Range"); got != "bytes 0-1023/1024" {
			t.Fatalf("Content-Range = %q, want bytes 0-1023/1024", got)
		}
		if got := w.Header().Get("Content-Length"); got != "1024" {
			t.Fatalf("Content-Length = %q, want 1024", got)
		}
		if !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatalf("body mismatch for bytes=0-")
		}
	})

	t.Run("suffix ranges", func(t *testing.T) {
		w, err := do(http.MethodGet, mp4, "bytes=-100")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w.Code != http.StatusPartialContent || w.Header().Get("Content-Range") != "bytes 924-1023/1024" || !bytes.Equal(w.Body.Bytes(), payload[924:]) {
			t.Fatalf("suffix -100: code=%d cr=%q len=%d", w.Code, w.Header().Get("Content-Range"), w.Body.Len())
		}
		w, err = do(http.MethodGet, mp4, "bytes=-5000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w.Code != http.StatusPartialContent || w.Header().Get("Content-Range") != "bytes 0-1023/1024" || !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatalf("suffix -5000: code=%d cr=%q len=%d", w.Code, w.Header().Get("Content-Range"), w.Body.Len())
		}
	})

	t.Run("start >= size and invalid ranges return 416", func(t *testing.T) {
		for _, hdr := range []string{"bytes=1024-", "bytes=1024-2000", "bytes=5000-6000", "bytes=20-10", "bytes=-0"} {
			w, err := do(http.MethodGet, mp4, hdr)
			if err != nil {
				t.Fatalf("range %q unexpected error: %v", hdr, err)
			}
			if w.Code != http.StatusRequestedRangeNotSatisfiable {
				t.Fatalf("range %q status = %d, want 416", hdr, w.Code)
			}
			if got := w.Header().Get("Content-Range"); got != "bytes */1024" {
				t.Fatalf("range %q Content-Range = %q, want bytes */1024", hdr, got)
			}
			if got := w.Header().Get("Accept-Ranges"); got != "bytes" {
				t.Fatalf("range %q Accept-Ranges = %q, want bytes", hdr, got)
			}
			if w.Body.Len() != 0 {
				t.Fatalf("range %q body len = %d, want 0", hdr, w.Body.Len())
			}
		}

		// Empty file with any byte range -> 416 bytes */0
		w, err := do(http.MethodGet, emptyMP4, "bytes=0-")
		if err != nil {
			t.Fatalf("empty file range unexpected error: %v", err)
		}
		if w.Code != http.StatusRequestedRangeNotSatisfiable || w.Header().Get("Content-Range") != "bytes */0" {
			t.Fatalf("empty file range: code=%d cr=%q", w.Code, w.Header().Get("Content-Range"))
		}
	})

	t.Run("HEAD full, clamped range, and 416", func(t *testing.T) {
		w, err := do(http.MethodHead, mp4, "")
		if err != nil {
			t.Fatalf("HEAD full unexpected error: %v", err)
		}
		if w.Code != http.StatusOK || w.Header().Get("Content-Length") != "1024" || w.Header().Get("Accept-Ranges") != "bytes" || w.Header().Get("Content-Type") != "video/mp4" || w.Body.Len() != 0 {
			t.Fatalf("HEAD full: code=%d hdr=%v bodyLen=%d", w.Code, w.Header(), w.Body.Len())
		}

		w, err = do(http.MethodHead, mp4, "bytes=0-99999")
		if err != nil {
			t.Fatalf("HEAD clamped unexpected error: %v", err)
		}
		if w.Code != http.StatusPartialContent || w.Header().Get("Content-Range") != "bytes 0-1023/1024" || w.Header().Get("Content-Length") != "1024" || w.Body.Len() != 0 {
			t.Fatalf("HEAD clamped: code=%d hdr=%v bodyLen=%d", w.Code, w.Header(), w.Body.Len())
		}

		w, err = do(http.MethodHead, mp4, "bytes=2000-")
		if err != nil {
			t.Fatalf("HEAD 416 unexpected error: %v", err)
		}
		if w.Code != http.StatusRequestedRangeNotSatisfiable || w.Header().Get("Content-Range") != "bytes */1024" || w.Body.Len() != 0 {
			t.Fatalf("HEAD 416: code=%d hdr=%v bodyLen=%d", w.Code, w.Header(), w.Body.Len())
		}
	})
}
