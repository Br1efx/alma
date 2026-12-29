package herdr

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func makeTestPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestKittyPaneStateChunkedPNGAndDelete(t *testing.T) {
	store := herdrtranscript.NewImageStore(t.TempDir())
	s := newKittyPaneState(store.PutRaw)

	rawPNG := makeTestPNG(t, 12, 8, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	b64 := base64.StdEncoding.EncodeToString(rawPNG)
	mid := len(b64) / 2

	// Split across multiple Feed calls, including mid-ESC and mid-APC.
	seq := "hello \x1b_Ga=t,f=100,i=3407475,q=2,m=1;" + b64[:mid] + "\x1b\\" +
		"\x1b_Gm=0;" + b64[mid:] + "\x1b\\" +
		"\x1b_Ga=p,U=1,i=3407475,c=20,r=8,q=2;\x1b\\world"

	changed := false
	for i := 0; i < len(seq); i += 7 {
		if s.Feed([]byte(seq[i:min(i+7, len(seq))])) {
			changed = true
		}
	}
	if !changed {
		t.Fatal("expected virtual placement change")
	}

	ps, ver := s.Snapshot()
	if ver != 1 || len(ps) != 1 {
		t.Fatalf("got ver=%d placements=%+v, want 1", ver, ps)
	}
	p := ps[0]
	if p.ID != 3407475 || p.Placement != 0 || p.Width != 12 || p.Height != 8 || p.Cols != 20 || p.Rows != 8 {
		t.Fatalf("unexpected placement: %+v", p)
	}
	if !strings.HasPrefix(p.URL, herdrtranscript.ImagePrefix) || !strings.HasSuffix(p.URL, ".png") {
		t.Fatalf("unexpected url: %q", p.URL)
	}

	// Re-sending the exact same placement does not bump version.
	if s.Feed([]byte("\x1b_Ga=p,U=1,i=3407475,c=20,r=8,q=2;\x1b\\")) {
		t.Fatal("identical placement should not report change")
	}

	// Updating placement dimensions bumps version.
	if !s.Feed([]byte("\x1b_Ga=p,U=1,i=3407475,c=10,r=4,q=2;\x1b\\")) {
		t.Fatal("resized placement should report change")
	}
	ps, ver = s.Snapshot()
	if ver != 2 || len(ps) != 1 || ps[0].Cols != 10 || ps[0].Rows != 4 {
		t.Fatalf("after resize: ver=%d placements=%+v", ver, ps)
	}

	// Deleting by image id removes the placement.
	if !s.Feed([]byte("\x1b_Ga=d,d=I,i=3407475;\x1b\\")) {
		t.Fatal("delete should report change")
	}
	ps, ver = s.Snapshot()
	if ver != 3 || len(ps) != 0 {
		t.Fatalf("after delete: ver=%d placements=%+v", ver, ps)
	}
}

func TestKittyPaneStateRawRGBAndZlibAndPlacementID(t *testing.T) {
	store := herdrtranscript.NewImageStore(t.TempDir())
	s := newKittyPaneState(store.PutRaw)

	// 4x2 RGB image, zlib-compressed, combined transmit+virtual placement with p=3.
	rgb := bytes.Repeat([]byte{10, 20, 240}, 4*2)
	var zb bytes.Buffer
	zw := zlib.NewWriter(&zb)
	_, _ = zw.Write(rgb)
	_ = zw.Close()
	b64 := base64.StdEncoding.EncodeToString(zb.Bytes())

	cmd := "\x1b_Ga=T,U=1,f=24,s=4,v=2,o=z,i=42,p=3,c=6,r=3,q=2;" + b64 + "\x1b\\"
	if !s.Feed([]byte(cmd)) {
		t.Fatal("expected placement from a=T,U=1")
	}
	ps, _ := s.Snapshot()
	if len(ps) != 1 {
		t.Fatalf("got %d placements, want 1", len(ps))
	}
	if ps[0].ID != 42 || ps[0].Placement != 3 || ps[0].Width != 4 || ps[0].Height != 2 || ps[0].Cols != 6 || ps[0].Rows != 3 {
		t.Fatalf("unexpected placement: %+v", ps[0])
	}

	// Delete only placement p=3.
	if !s.Feed([]byte("\x1b_Ga=d,d=p,i=42,p=3;\x1b\\")) {
		t.Fatal("delete by placement id should report change")
	}
	if ps, _ := s.Snapshot(); len(ps) != 0 {
		t.Fatalf("expected 0 placements after d=p, got %+v", ps)
	}
}

func TestKittyTapHubAndScreenStream(t *testing.T) {
	store := herdrtranscript.NewImageStore(t.TempDir())
	rawPNG := makeTestPNG(t, 16, 16, color.NRGBA{R: 0, G: 0, B: 255, A: 255})
	b64 := base64.StdEncoding.EncodeToString(rawPNG)

	// Fake herdr-core framed connection that sends an initial text paint then
	// streams a Kitty upload + virtual placement live.
	var srvMu sync.Mutex
	var srvConns []net.Conn
	kittySent := make(chan struct{})
	client := NewCoreClient(func() []string { return []string{"fake"} }, "fake")
	client.dial = func(_ string, _ time.Duration) (io.ReadWriteCloser, error) {
		c1, c2 := net.Pipe()
		srvMu.Lock()
		srvConns = append(srvConns, c2)
		srvMu.Unlock()
		go func() {
			defer c2.Close()
			buf := make([]byte, 4096)
			// Read hello line.
			n, err := c2.Read(buf)
			if err != nil || n == 0 {
				return
			}
			_, _ = c2.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"framed":true,"generation":1}}` + "\n"))
			// Read attach frame.
			n, err = c2.Read(buf)
			if err != nil || n == 0 {
				return
			}
			reply := `{"jsonrpc":"2.0","id":1,"result":{"channel":7,"terminal":{"cols":80,"rows":24}}}`
			_, _ = c2.Write(EncodeFrame(0, FrameData, []byte(reply)))
			// Initial repaint + live Kitty graphics upload.
			_, _ = c2.Write(EncodeFrame(7, FrameData, []byte("prompt\r\n\x1b[?9001h")))
			_, _ = c2.Write(EncodeFrame(7, FrameData, []byte("\x1b_Ga=T,U=1,f=100,i=99,c=12,r=6,q=2;"+b64+"\x1b\\")))
			select {
			case <-kittySent:
			default:
				close(kittySent)
			}
			// Hold open until closed by caller.
			for {
				if _, err := c2.Read(buf); err != nil {
					return
				}
			}
		}()
		return c1, nil
	}

	changedCh := make(chan string, 4)
	hub := newKittyTapHub(client, store.PutRaw, func(paneID string) {
		changedCh <- paneID
	})
	hub.grace = 0
	defer hub.Close()

	// Simulate viewing in Chat mode first, then switching to Terminal mode.
	leaveChat := hub.Watch("hc:t1")
	select {
	case id := <-changedCh:
		if id != "hc:t1" {
			t.Fatalf("changed pane = %q, want hc:t1", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for kitty tap capture")
	}
	leaveChat()

	// Placement stays cached after Chat leaves, ready for Terminal ScreenStream.
	imgs, ver := hub.PlacementsJSON("hc:t1")
	if ver == 0 || len(imgs) != 1 {
		t.Fatalf("after chat leave: ver=%d imgs=%+v", ver, imgs)
	}

	var sent []*jsonx.Object
	ss := NewScreenStream(func(method string, params any, timeout time.Duration) (any, error) {
		return obj("read", obj("text", "row0")), nil
	}, "hc:t1", func(m *jsonx.Object) bool {
		sent = append(sent, m)
		return true
	}, func(string) {}, time.Hour)
	ss.patches = true
	ss.images = func() ([]any, uint64) { return hub.PlacementsJSON("hc:t1") }

	ss.Poll()
	if len(sent) != 1 {
		t.Fatalf("got %d frames, want 1", len(sent))
	}
	gotImgs := asAnyList(ccGet(ccGet(sent[0], "read"), "images"))
	if len(gotImgs) != 1 || ccGet(gotImgs[0], "id") != float64(99) || ccGet(gotImgs[0], "cols") != float64(12) {
		t.Fatalf("first frame images = %+v", gotImgs)
	}

	// Second poll with same text and same image version emits nothing.
	ss.Poll()
	if len(sent) != 1 {
		t.Fatalf("unexpected duplicate frame: %d", len(sent))
	}

	// Deleting the image bumps version and emits a patch carrying images: [].
	hub.mu.Lock()
	hub.panes["hc:t1"].state.Feed([]byte("\x1b_Ga=d,d=I,i=99;\x1b\\"))
	hub.mu.Unlock()
	ss.Poll()
	if len(sent) != 2 {
		t.Fatalf("expected patch frame on image delete, got %d frames", len(sent))
	}
	cleared, ok := ccGet(sent[1], "read").(*jsonx.Object).Get("images")
	if !ok || len(asAnyList(cleared)) != 0 {
		t.Fatalf("expected empty images array on delete, got %v (ok=%v)", cleared, ok)
	}
}
