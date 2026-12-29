package herdr

// Kitty graphics virtual placements captured from a live herdr-core attach
// stream. herdr-core's libghostty-vt repaint emits the U+10EEEE Unicode
// placeholder cells with their SGR image-id colors and diacritics, but does
// not replay Kitty APC (\x1b_G...) image uploads on re-attach. Capturing
// \x1b_G commands on an observe-only attach channel stores the PNGs in the
// herdr image store and exposes active virtual placements alongside the
// screen so clients can draw the image previews instead of green tofu boxes.

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	kittyMaxData       = 64 << 20 // max base64 payload bytes for one Kitty transfer
	kittyMaxPixels     = 1 << 24  // max pixels per image (16M)
	kittyMaxImages     = 64       // max stored images per pane
	kittyMaxPlacements = 128      // max virtual placements per pane
)

// KittyPlacement is one Kitty graphics virtual placement (U=1) ready for a
// terminal view to render under U+10EEEE placeholder cells.
type KittyPlacement struct {
	ID        uint32
	Placement uint32
	URL       string
	Width     int
	Height    int
	Cols      int
	Rows      int
}

// JSON encodes p as the object carried in read.images.
func (p KittyPlacement) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", float64(p.ID))
	if p.Placement != 0 {
		o.Set("p", float64(p.Placement))
	}
	o.Set("url", p.URL)
	o.Set("w", float64(p.Width))
	o.Set("h", float64(p.Height))
	if p.Cols > 0 {
		o.Set("cols", float64(p.Cols))
	}
	if p.Rows > 0 {
		o.Set("rows", float64(p.Rows))
	}
	return o
}

type kittyStoredImage struct {
	id     uint32
	url    string
	width  int
	height int
}

type kittyPlaceKey struct {
	id        uint32
	placement uint32
}

type kittyPendCmd struct {
	keys map[string]string
	data []byte
}

type kittyScanState uint8

const (
	kittyGround kittyScanState = iota
	kittyEsc
	kittyAPCStart
	kittyAPC
	kittyAPCEsc
	kittyAPCSkip
	kittyAPCSkipEsc
)

// kittyPaneState parses a live terminal byte stream for Kitty graphics APC
// commands and maintains the pane's active virtual placements.
type kittyPaneState struct {
	mu       sync.Mutex
	putImage func(raw []byte, mediaType string) string

	// Scanner state across arbitrary chunk boundaries.
	state   kittyScanState
	apc     []byte
	pending *kittyPendCmd

	images     map[uint32]kittyStoredImage
	imgOrder   []uint32
	placements map[kittyPlaceKey]KittyPlacement
	placeOrder []kittyPlaceKey
	version    uint64
}

func newKittyPaneState(putImage func(raw []byte, mediaType string) string) *kittyPaneState {
	return &kittyPaneState{
		putImage:   putImage,
		images:     map[uint32]kittyStoredImage{},
		placements: map[kittyPlaceKey]KittyPlacement{},
	}
}

// Feed scans raw PTY bytes for Kitty graphics APC sequences. It returns true
// when the pane's visible virtual placements changed.
func (s *kittyPaneState) Feed(b []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	i := 0
	for i < len(b) {
		switch s.state {
		case kittyGround:
			idx := bytes.IndexByte(b[i:], 0x1b)
			if idx < 0 {
				return changed
			}
			i += idx + 1
			s.state = kittyEsc
		case kittyEsc:
			c := b[i]
			i++
			if c == '_' {
				s.state = kittyAPCStart
			} else if c != 0x1b {
				s.state = kittyGround
			}
		case kittyAPCStart:
			c := b[i]
			i++
			switch c {
			case 'G':
				s.apc = s.apc[:0]
				s.state = kittyAPC
			case 0x07:
				s.state = kittyGround
			case 0x1b:
				s.state = kittyAPCSkipEsc
			default:
				s.state = kittyAPCSkip
			}
		case kittyAPC:
			start := i
			for i < len(b) && b[i] != 0x1b && b[i] != 0x07 {
				i++
			}
			if i > start {
				if len(s.apc)+(i-start) <= kittyMaxData*4/3+4096 {
					s.apc = append(s.apc, b[start:i]...)
				} else {
					// Oversized APC: abort and skip to terminator.
					s.apc = s.apc[:0]
					s.pending = nil
					s.state = kittyAPCSkip
					continue
				}
			}
			if i >= len(b) {
				break
			}
			c := b[i]
			i++
			if c == 0x07 {
				if s.handleAPC(s.apc) {
					changed = true
				}
				s.apc = s.apc[:0]
				s.state = kittyGround
			} else {
				s.state = kittyAPCEsc
			}
		case kittyAPCEsc:
			c := b[i]
			i++
			if c == '\\' {
				if s.handleAPC(s.apc) {
					changed = true
				}
				s.apc = s.apc[:0]
				s.state = kittyGround
			} else {
				// Unexpected ESC inside APC; restart from ESC.
				s.apc = s.apc[:0]
				s.pending = nil
				if c == '_' {
					s.state = kittyAPCStart
				} else if c == 0x1b {
					s.state = kittyEsc
				} else {
					s.state = kittyGround
				}
			}
		case kittyAPCSkip:
			for i < len(b) && b[i] != 0x1b && b[i] != 0x07 {
				i++
			}
			if i >= len(b) {
				break
			}
			c := b[i]
			i++
			if c == 0x07 {
				s.state = kittyGround
			} else {
				s.state = kittyAPCSkipEsc
			}
		case kittyAPCSkipEsc:
			c := b[i]
			i++
			if c == '\\' {
				s.state = kittyGround
			} else if c != 0x1b {
				s.state = kittyAPCSkip
			}
		}
	}
	return changed
}

// Snapshot returns the active virtual placements (sorted deterministically)
// and the state's monotonic version.
func (s *kittyPaneState) Snapshot() ([]KittyPlacement, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.placements) == 0 {
		return nil, s.version
	}
	out := make([]KittyPlacement, 0, len(s.placements))
	for _, p := range s.placements {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Placement < out[j].Placement
	})
	return out, s.version
}

// SnapshotJSON returns the active virtual placements as JSON objects.
func (s *kittyPaneState) SnapshotJSON() ([]any, uint64) {
	ps, ver := s.Snapshot()
	if len(ps) == 0 {
		return nil, ver
	}
	out := make([]any, len(ps))
	for i, p := range ps {
		out[i] = p.JSON()
	}
	return out, ver
}

func (s *kittyPaneState) handleAPC(body []byte) bool {
	ctl, payload, _ := bytes.Cut(body, []byte{';'})
	keys := map[string]string{}
	for kv := range strings.SplitSeq(string(ctl), ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			keys[k] = v
		}
	}
	if p := s.pending; p != nil {
		if len(p.data)+len(payload) > kittyMaxData*4/3 {
			s.pending = nil
			return false
		}
		p.data = append(p.data, payload...)
		if keys["m"] != "1" {
			s.pending = nil
			return s.execCmd(p)
		}
		return false
	}
	cmd := &kittyPendCmd{keys: keys, data: append([]byte(nil), payload...)}
	if keys["m"] == "1" {
		s.pending = cmd
		return false
	}
	return s.execCmd(cmd)
}

func kittyStr(keys map[string]string, k, def string) string {
	if v, ok := keys[k]; ok && v != "" {
		return v
	}
	return def
}

func kittyUint(keys map[string]string, k string) uint32 {
	n, err := strconv.ParseUint(keys[k], 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

func kittyInt(keys map[string]string, k string) int {
	n, err := strconv.Atoi(keys[k])
	if err != nil {
		return 0
	}
	return n
}

func (s *kittyPaneState) execCmd(cmd *kittyPendCmd) bool {
	action := kittyStr(cmd.keys, "a", "t")
	switch action {
	case "t", "T":
		if kittyStr(cmd.keys, "t", "d") != "d" {
			return false
		}
		id := kittyUint(cmd.keys, "i")
		if id == 0 {
			return false // placeholders can only address images with an id
		}
		pngBytes, w, h, ok := decodeKittyPNG(cmd.keys, cmd.data)
		if !ok || s.putImage == nil {
			return false
		}
		name := s.putImage(pngBytes, "image/png")
		if name == "" {
			return false
		}
		url := name
		if !strings.HasPrefix(url, "/") {
			url = herdrtranscript.ImagePrefix + name
		}
		img := kittyStoredImage{id: id, url: url, width: w, height: h}
		s.storeImage(img)
		if action == "T" && cmd.keys["U"] == "1" {
			return s.setPlacement(img, kittyUint(cmd.keys, "p"), kittyInt(cmd.keys, "c"), kittyInt(cmd.keys, "r"))
		}
		return false
	case "p":
		if cmd.keys["U"] != "1" {
			return false
		}
		id := kittyUint(cmd.keys, "i")
		img, ok := s.images[id]
		if !ok {
			return false
		}
		return s.setPlacement(img, kittyUint(cmd.keys, "p"), kittyInt(cmd.keys, "c"), kittyInt(cmd.keys, "r"))
	case "d":
		return s.deleteKitty(cmd.keys)
	}
	return false
}

func (s *kittyPaneState) storeImage(img kittyStoredImage) {
	if _, exists := s.images[img.id]; !exists {
		s.imgOrder = append(s.imgOrder, img.id)
	}
	s.images[img.id] = img
	for len(s.images) > kittyMaxImages && len(s.imgOrder) > 0 {
		old := s.imgOrder[0]
		s.imgOrder = s.imgOrder[1:]
		if old != img.id {
			delete(s.images, old)
		}
	}
}

func (s *kittyPaneState) setPlacement(img kittyStoredImage, placement uint32, cols, rows int) bool {
	if cols < 0 {
		cols = 0
	}
	if rows < 0 {
		rows = 0
	}
	key := kittyPlaceKey{id: img.id, placement: placement}
	next := KittyPlacement{
		ID:        img.id,
		Placement: placement,
		URL:       img.url,
		Width:     img.width,
		Height:    img.height,
		Cols:      cols,
		Rows:      rows,
	}
	if prev, ok := s.placements[key]; ok && prev == next {
		return false
	}
	if _, exists := s.placements[key]; !exists {
		s.placeOrder = append(s.placeOrder, key)
	}
	s.placements[key] = next
	for len(s.placements) > kittyMaxPlacements && len(s.placeOrder) > 0 {
		old := s.placeOrder[0]
		s.placeOrder = s.placeOrder[1:]
		if old != key {
			delete(s.placements, old)
		}
	}
	s.version++
	return true
}

func (s *kittyPaneState) deleteKitty(keys map[string]string) bool {
	d := kittyStr(keys, "d", "a")
	changed := false
	switch d {
	case "i", "I":
		id := kittyUint(keys, "i")
		if id == 0 {
			return false
		}
		p := kittyUint(keys, "p")
		for k := range s.placements {
			if k.id == id && (p == 0 || k.placement == p) {
				delete(s.placements, k)
				changed = true
			}
		}
		if d == "I" && p == 0 {
			delete(s.images, id)
		}
	case "p", "P":
		p := kittyUint(keys, "p")
		if p == 0 {
			return false
		}
		id := kittyUint(keys, "i")
		for k := range s.placements {
			if k.placement == p && (id == 0 || k.id == id) {
				delete(s.placements, k)
				changed = true
			}
		}
	case "A":
		used := map[uint32]bool{}
		for k := range s.placements {
			used[k.id] = true
		}
		for id := range s.images {
			if !used[id] {
				delete(s.images, id)
			}
		}
	}
	if changed {
		s.version++
	}
	return changed
}

func decodeKittyBase64(data []byte) ([]byte, bool) {
	cleaned := make([]byte, 0, len(data))
	for _, c := range data {
		if c == '\n' || c == '\r' || c == ' ' || c == '\t' {
			continue
		}
		cleaned = append(cleaned, c)
	}
	if raw, err := base64.StdEncoding.DecodeString(string(cleaned)); err == nil {
		return raw, true
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(string(cleaned), "="))
	return raw, err == nil
}

func decodeKittyPNG(keys map[string]string, data []byte) ([]byte, int, int, bool) {
	raw, ok := decodeKittyBase64(data)
	if !ok || len(raw) == 0 {
		return nil, 0, 0, false
	}
	if keys["o"] == "z" {
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, 0, 0, false
		}
		defer zr.Close()
		out, err := io.ReadAll(io.LimitReader(zr, kittyMaxPixels*4+1))
		if err != nil || len(out) > kittyMaxPixels*4 {
			return nil, 0, 0, false
		}
		raw = out
	}
	switch f := kittyStr(keys, "f", "32"); f {
	case "100":
		cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > kittyMaxPixels {
			return nil, 0, 0, false
		}
		if format == "png" {
			return raw, cfg.Width, cfg.Height, true
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, 0, 0, false
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, 0, 0, false
		}
		return buf.Bytes(), cfg.Width, cfg.Height, true
	case "24", "32":
		w, h := kittyInt(keys, "s"), kittyInt(keys, "v")
		bpp := 4
		if f == "24" {
			bpp = 3
		}
		if w <= 0 || h <= 0 || w*h > kittyMaxPixels || len(raw) < w*h*bpp {
			return nil, 0, 0, false
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if bpp == 4 {
			copy(img.Pix, raw[:w*h*4])
		} else {
			for i := range w * h {
				copy(img.Pix[i*4:i*4+3], raw[i*3:i*3+3])
				img.Pix[i*4+3] = 255
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, 0, 0, false
		}
		return buf.Bytes(), w, h, true
	}
	return nil, 0, 0, false
}
