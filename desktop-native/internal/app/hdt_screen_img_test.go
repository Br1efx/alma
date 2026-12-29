package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestHdtPlaceholderGraphemesAndCellWidth(t *testing.T) {
	ph := string(vtPlaceholder)
	for i, mk := range vtPlaceMarks {
		gs := herdr.Graphemes(ph + string(mk))
		if len(gs) != 1 {
			t.Fatalf("mark %d (%U): Graphemes split into %d clusters", i, mk, len(gs))
		}
		if w := herdr.CellWidth(gs[0]); w != 1 {
			t.Fatalf("mark %d (%U): CellWidth = %d, want 1", i, mk, w)
		}
	}
}

func TestHdtShapeRowKittyPlaceholders(t *testing.T) {
	ph := string(vtPlaceholder)
	mk := func(i int) string { return string(vtPlaceMarks[i]) }

	// Explicit row & column marks on every cell (as Claude Code emits with #33FE73).
	var row0 strings.Builder
	row0.WriteString("│")
	row0.WriteString("\x1b[38;2;51;254;115m")
	for c := range 4 {
		row0.WriteString(ph + mk(0) + mk(c))
	}
	row0.WriteString("\x1b[0m│")

	spans := herdr.ParseAnsi(row0.String())
	rw := hdtShapeRow(spans, "monospace", 13)
	// Placeholder cells become clean spaces; borders remain intact.
	if got := string(rw.text); got != "│    │" {
		t.Fatalf("row text = %q, want %q", got, "│    │")
	}
	if len(rw.imgs) != 1 {
		t.Fatalf("got %d img runs, want 1: %+v", len(rw.imgs), rw.imgs)
	}
	ir := rw.imgs[0]
	if ir.imageID != 0x33fe73 || ir.placementID != 0 || ir.imgRow != 0 || ir.imgCol != 0 || ir.n != 4 {
		t.Fatalf("unexpected img run: %+v", ir)
	}

	// Continuation without marks + high byte ID + placement ID via SGR 58.
	line := "\x1b[38;5;42;58;5;5m" + ph + mk(1) + mk(0) + mk(2) + ph + ph + "\x1b[0m"
	rw2 := hdtShapeRow(herdr.ParseAnsi(line), "monospace", 13)
	if got := string(rw2.text); got != "   " {
		t.Fatalf("continued text = %q, want 3 spaces", got)
	}
	if len(rw2.imgs) != 1 || rw2.imgs[0].imageID != (2<<24|42) || rw2.imgs[0].placementID != 5 || rw2.imgs[0].imgRow != 1 || rw2.imgs[0].imgCol != 0 || rw2.imgs[0].n != 3 {
		t.Fatalf("unexpected continued run: %+v", rw2.imgs)
	}
}

func TestHdtScreenRendersKittyImagePreviewAndNoGreenTofu(t *testing.T) {
	// 80x40 solid blue PNG served at /api/herdr/image/<hash>.png.
	img := image.NewNRGBA(image.Rect(0, 0, 80, 40))
	for y := range 40 {
		for x := range 80 {
			img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 255, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	const imgURL = "/api/herdr/image/0123456789abcdef0123456789abcdef.png"

	ph := string(vtPlaceholder)
	mk := func(i int) string { return string(vtPlaceMarks[i]) }
	var screen strings.Builder
	screen.WriteString("╭────────────────╮\n")
	for r := range 6 {
		screen.WriteString("│\x1b[38;2;51;254;115m")
		for c := range 16 {
			screen.WriteString(ph + mk(r) + mk(c))
		}
		screen.WriteString("\x1b[0m│\n")
	}
	screen.WriteString("╰────────────────╯\n")
	// Second box with an image ID that never arrived: must draw zero green pixels.
	screen.WriteString("│\x1b[38;2;0;255;0m" + ph + mk(0) + mk(0) + ph + ph + ph + "\x1b[0m│")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case imgURL:
			w.Header().Set("content-type", "image/png")
			_, _ = w.Write(pngBuf.Bytes())
		case "/api/herdr/rpc":
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{
					"read": map[string]any{
						"text": screen.String(),
						"images": []map[string]any{
							{"id": 3407475, "url": imgURL, "w": 80, "h": 40, "cols": 16, "rows": 6},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, _ := liveApp()
	backend := &herdr.Backend{HostID: herdr.LocalHostID, Base: srv.URL, HTTP: srv.Client()}
	pane := &hdtPane{HostID: herdr.LocalHostID, ID: "hc:t1", Backend: backend}
	st := a.hdtScreenFor(pane)
	defer st.close()

	view := func(c *ui.Context) {
		p := a.palette(c)
		ui.Box(c).Fill().Background(p.Background).Children(func() {
			a.hdtScreen(c, p, pane)
		})
	}
	tt := ui.NewTester(view, 640, 480)
	// Wait for the RPC screen read and async PNG fetch to complete.
	deadline := time.Now().Add(3 * time.Second)
	blueCount := 0
	greenCount := 0
	for time.Now().Before(deadline) {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		shot := tt.Image()
		b := shot.Bounds()
		blueCount, greenCount = 0, 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				c := color.NRGBAModel.Convert(shot.At(x, y)).(color.NRGBA)
				if c.B > 220 && c.R < 30 && c.G < 30 {
					blueCount++
				}
				if c.G > 180 && c.R < 90 && c.B < 140 {
					greenCount++
				}
			}
		}
		if blueCount > 500 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if dir := os.Getenv("ALMA_HDT_IMG_SHOT"); dir != "" {
		if f, err := os.Create(dir + "/hdt-kitty-preview.png"); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
	if blueCount < 500 {
		t.Fatalf("expected rendered blue image preview pixels (>500), got %d", blueCount)
	}
	if greenCount != 0 {
		t.Fatalf("expected 0 green placeholder tofu pixels, got %d", greenCount)
	}
}
