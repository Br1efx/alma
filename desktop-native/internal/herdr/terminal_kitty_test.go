package herdr

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestParseAnsiKittyColors(t *testing.T) {
	spans := ParseAnsi("\x1b[38;2;51;254;115;58;5;7mA\x1b[38;5;42;58;2;1;2;3mB\x1b[32;59mC\x1b[0mD")
	if len(spans) != 4 {
		t.Fatalf("got %d spans, want 4: %+v", len(spans), spans)
	}
	if spans[0].Style.FgKitty != 0x33fe73 || spans[0].Style.UlKitty != 7 {
		t.Errorf("span 0 kitty = (%#x, %#x), want (0x33fe73, 7)", spans[0].Style.FgKitty, spans[0].Style.UlKitty)
	}
	if spans[1].Style.FgKitty != 42 || spans[1].Style.UlKitty != 0x010203 {
		t.Errorf("span 1 kitty = (%#x, %#x), want (42, 0x010203)", spans[1].Style.FgKitty, spans[1].Style.UlKitty)
	}
	if spans[2].Style.FgKitty != 2 || spans[2].Style.UlKitty != 0 {
		t.Errorf("span 2 kitty = (%#x, %#x), want (2, 0)", spans[2].Style.FgKitty, spans[2].Style.UlKitty)
	}
	if spans[3].Style.FgKitty != 0 || spans[3].Style.UlKitty != 0 {
		t.Errorf("span 3 kitty = (%#x, %#x), want (0, 0)", spans[3].Style.FgKitty, spans[3].Style.UlKitty)
	}

	// Colon sub-parameter form (38:2::R:G:B and 58:5:N).
	colon := ParseAnsi("\x1b[38:2::18:171:7;58:5:9mX\x1b[39mY")
	if len(colon) != 2 || colon[0].Style.FgKitty != 0x12ab07 || colon[0].Style.UlKitty != 9 {
		t.Fatalf("colon spans = %+v", colon)
	}
	if colon[1].Style.FgKitty != 0 || colon[1].Style.UlKitty != 9 {
		t.Fatalf("after 39: %+v", colon[1].Style)
	}
}

func TestScreenFeedImagesPushAndPatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/herdr/rpc":
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"result":{"read":{"text":"init"}}}`))
		case "/ws/herdr/screen":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			ctx := r.Context()
			// Frame 1: full screen with Kitty image.
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"screen","seq":1,"cols":80,"rows":24,"read":{"text":"line0\nline1","images":[{"id":3407475,"url":"/api/herdr/image/0123456789abcdef0123456789abcdef.png","w":640,"h":480,"cols":20,"rows":8}]}}`))
			time.Sleep(30 * time.Millisecond)
			// Frame 2: text-only patch omitting images (must preserve existing images).
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"screen","seq":2,"base":1,"patch":[[0,1],"line1b"],"read":{}}`))
			time.Sleep(30 * time.Millisecond)
			// Frame 3: patch clearing images explicitly.
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"screen","seq":3,"base":2,"patch":[[0,2]],"read":{"images":[]}}`))
			<-ctx.Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	changes := make(chan ScreenState, 16)
	var f *ScreenFeed
	f = NewScreenFeed(&Backend{Base: srv.URL, HTTP: srv.Client()}, "hc:t1", nil, func() {
		select {
		case changes <- f.State():
		default:
		}
	})
	defer f.Close()

	deadline := time.After(3 * time.Second)
	var sawImg, sawPreserved, sawCleared bool
	for !(sawImg && sawPreserved && sawCleared) {
		select {
		case st := <-changes:
			if st.Text == "line0\nline1" && len(st.Images) == 1 && st.Images[0].ID == 3407475 && st.Images[0].Cols == 20 && st.Images[0].Rows == 8 {
				sawImg = true
			}
			if st.Text == "line0\nline1b" && len(st.Images) == 1 && st.Images[0].ID == 3407475 {
				sawPreserved = true
			}
			if st.Text == "line0\nline1b" && sawPreserved && len(st.Images) == 0 {
				sawCleared = true
			}
		case <-deadline:
			t.Fatalf("timed out: sawImg=%v sawPreserved=%v sawCleared=%v last=%+v", sawImg, sawPreserved, sawCleared, f.State())
		}
	}
}
