package herdr

// One terminal drawn again and again over one connection, for a view that
// is open on it. Every draw is a watch-only attach, as Observe's is: what
// it sends first is the screen, and what follows is the program's output
// as it comes. Observe closes there; a CoreWatch leaves the attach open
// until the next draw, so the first byte of output says that the screen is
// no longer what was drawn. Nothing is asked of herdr-core while the
// terminal rests, and a change is known the moment it happens
// (postmortem 649).

import (
	"bytes"
	"encoding/binary"
	"io"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// watchCredit: a screen's bytes are acknowledged this many at a time
	// (the core sends 256 KB before it waits).
	watchCredit = 64 * 1024
	// watchFlood: with this much output since the draw nothing more is
	// learned from reading on, so the attach is closed. While synchronized
	// output (DEC mode 2026) is open, keep reading up to watchSyncFlood so
	// we still observe the closing CSI ? 2026 l of a large frame.
	watchFlood     = 32 * 1024
	watchSyncFlood = 256 * 1024
	// watchNoEnd is how long a screen without the end marker is waited for.
	watchNoEnd = time.Second
	// watchNoMarker is the error's code then: Observe can still read it.
	watchNoMarker = "no_end_marker"
)

// screenHold reports whether live output indicates the terminal is mid-frame
// (synchronized update, cursor hidden for repaint, or display erased without
// redraw yet), so ScreenStream waits briefly before capturing the screen.
type screenHold uint8

const (
	holdNone screenHold = iota
	holdRepaint
	holdSync
)

// CoreWatch is a terminal watched. Read is for one goroutine at a time;
// Close may come from any.
type CoreWatch struct {
	c       *CoreClient
	attach  []byte
	changed func()

	mu      sync.Mutex
	conn    io.ReadWriteCloser
	ready   bool // the core agreed to frames
	over    bool
	err     error
	channel uint32 // the open attach's, 0: none
	asked   bool   // an attach was sent and is not answered
	want    bool   // a Read waits
	answer  chan error

	screen     []byte // the draw's bytes
	cols, rows int
	credited   int
	drawn      bool // the draw is whole: what follows is output
	after      afterPaint
	live       int // bytes of output since the draw
}

// Watch watches terminal. changed runs (on the watch's goroutine, or in
// Read) whenever the terminal put something out after the last draw, and
// when the watch ended.
func (c *CoreClient) Watch(terminal string, changed func()) *CoreWatch {
	return &CoreWatch{c: c, attach: attachFrame(c, terminal, 80, 24, 0, true), changed: changed, answer: make(chan error, 1)}
}

// Read draws the terminal's screen. After an error the watch is of no more
// use, but for an answer of the core's own (the terminal ended).
func (w *CoreWatch) Read(timeout time.Duration) (CoreScreenRead, error) {
	w.mu.Lock()
	if w.over {
		err := w.err
		w.mu.Unlock()
		return CoreScreenRead{}, err
	}
	select {
	case <-w.answer:
	default:
	}
	w.want = true
	if w.conn == nil {
		w.mu.Unlock()
		conn, err := w.c.dial(IPCPath(w.c.Socket(), w.c.goos), timeout)
		w.mu.Lock()
		if err != nil {
			w.want = false
			w.mu.Unlock()
			return CoreScreenRead{}, unavailable(err.Error())
		}
		if w.over {
			w.mu.Unlock()
			conn.Close()
			return CoreScreenRead{}, w.err
		}
		w.conn = conn
		go w.run(conn)
		_, _ = conn.Write(w.c.helloLine())
	} else if w.ready {
		w.draw()
	}
	w.mu.Unlock()

	t := time.NewTimer(min(timeout, watchNoEnd))
	defer t.Stop()
	var err error
	select {
	case err = <-w.answer:
	case <-t.C:
		w.mu.Lock()
		err = &RPCError{Code: "timeout", Message: "reading the screen timed out"}
		if len(w.screen) > 0 && !w.drawn {
			err = &RPCError{Code: watchNoMarker, Message: "this herdr-core doesn't say where a screen ends"}
		}
		w.endLocked(err)
		w.mu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.want = false
	if err != nil {
		return CoreScreenRead{}, err
	}
	return CoreScreenRead{Data: jsonx.DecodeUTF8(w.screen), Cols: w.cols, Rows: w.rows}, nil
}

// draw attaches anew, and lets the attach before go. Holding mu.
func (w *CoreWatch) draw() {
	b := make([]byte, 0, frameHeader+len(w.attach))
	if w.channel != 0 {
		b = append(b, EncodeFrame(w.channel, FrameClose, nil)...)
		w.channel = 0
	}
	w.screen = w.screen[:0]
	w.cols, w.rows = 80, 24
	w.credited, w.live, w.drawn, w.after = 0, 0, false, afterPaint{}
	w.asked = true
	// A write that fails is the connection closing, which run hears of.
	_, _ = w.conn.Write(append(b, w.attach...))
}

// Close ends the watch.
func (w *CoreWatch) Close() { w.end(unavailable("the watch was closed")) }

func (w *CoreWatch) end(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.endLocked(err)
}

func (w *CoreWatch) endLocked(err error) {
	if w.over {
		return
	}
	w.over, w.err = true, err
	w.tell(err)
	if w.conn != nil {
		w.conn.Close()
	}
}

// tell answers the Read that waits. Holding mu.
func (w *CoreWatch) tell(err error) {
	if w.want {
		w.want = false
		w.answer <- err
	}
}

// run reads the connection until it closes.
func (w *CoreWatch) run(conn io.Reader) {
	buf := make([]byte, 16*1024)
	in := 0 // bytes in buf not yet taken
	for {
		if in == len(buf) {
			buf = append(buf, make([]byte, len(buf))...)
		}
		n, err := conn.Read(buf[in:])
		in += n
		w.mu.Lock()
		if w.over {
			w.mu.Unlock()
			return
		}
		used, news, ferr := w.feed(buf[:in])
		if ferr == nil && err != nil {
			ferr = closedMsg(err, "herdr-core closed the connection")
		}
		if ferr != nil {
			w.endLocked(ferr)
			news = true
		}
		w.mu.Unlock()
		if news {
			w.changed()
		}
		if ferr != nil {
			return
		}
		in = copy(buf, buf[used:in])
	}
}

// feed takes what came: how much of it is done with, and whether the
// terminal put something out since the draw. Holding mu.
func (w *CoreWatch) feed(b []byte) (used int, news bool, err error) {
	if !w.ready {
		nl := bytes.IndexByte(b, '\n')
		if nl < 0 {
			return 0, false, nil
		}
		v, perr := jsonx.Parse(b[:nl])
		if perr != nil {
			return 0, false, perr
		}
		reply := objOf(v)
		if reply == nil {
			reply = jsonx.NewObject()
		}
		if err := framedOK(reply); err != nil {
			return 0, false, err
		}
		used = nl + 1
		w.ready = true
		if w.want {
			w.draw()
		}
	}
	for len(b)-used >= frameHeader {
		n := int(binary.LittleEndian.Uint32(b[used+5:]))
		if len(b)-used-frameHeader < n {
			break
		}
		f := CoreFrame{Channel: binary.LittleEndian.Uint32(b[used:]), Type: b[used+4], Payload: b[used+frameHeader : used+frameHeader+n]}
		used += frameHeader + n
		if w.frame(f) {
			news = true
		}
	}
	return used, news, nil
}

func (w *CoreWatch) frame(f CoreFrame) (news bool) {
	if f.Channel == 0 {
		if !w.asked || f.Type != FrameData {
			return false
		}
		skip, channel, term, err := attachReply(f)
		if skip {
			return false
		}
		w.asked = false
		if err != nil {
			w.tell(err)
			return false
		}
		w.channel = uint32(channel)
		if n := jsonx.ToNumber(term.Val("cols")); n > 0 {
			w.cols = int(n)
		}
		if n := jsonx.ToNumber(term.Val("rows")); n > 0 {
			w.rows = int(n)
		}
		return false
	}
	if f.Channel != w.channel {
		return false // an attach let go of
	}
	if f.Type == FrameClose {
		// The terminal ended.
		w.channel = 0
		if !w.drawn {
			w.drawn = true
			w.tell(nil)
		}
		return true
	}
	if f.Type != FrameData {
		return false
	}
	if w.drawn {
		return w.output(f.Payload)
	}
	from := max(0, len(w.screen)-len(paintEnd))
	w.screen = append(w.screen, f.Payload...)
	if n := len(w.screen) - w.credited; n >= watchCredit {
		w.credited = len(w.screen)
		_, _ = w.conn.Write(creditFrame(float64(w.channel), n))
	}
	end := bytes.Index(w.screen[from:], paintEnd)
	if end < 0 {
		return false
	}
	end += from + len(paintEnd) + 1
	if len(w.screen) < end {
		return false
	}
	w.drawn = true
	rest := w.screen[end:]
	w.screen = w.screen[:end]
	w.after.wasVisible = repaintCursorVisible(w.screen)
	w.tell(nil)
	return w.output(rest)
}

// Hold reports whether live output after the last draw left the terminal
// mid-frame (e.g. inside DEC synchronized output CSI ? 2026 h ... l, or with
// the cursor hidden / display cleared awaiting a redraw).
func (w *CoreWatch) Hold() screenHold {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.channel == 0 || !w.drawn {
		return holdNone
	}
	return w.after.hold()
}

// output is bytes after the draw.
func (w *CoreWatch) output(b []byte) bool {
	if !w.after.output(b) {
		return false
	}
	limit := watchFlood
	if w.after.syncing {
		limit = watchSyncFlood
	}
	w.live += len(b)
	if w.live > limit && w.channel != 0 {
		_, _ = w.conn.Write(EncodeFrame(w.channel, FrameClose, nil))
		w.channel = 0
	}
	return true
}

// afterPaint tells output from the end of a draw: past its end marker the
// core still writes the status records it keeps for the terminal
// (`OSC 7501`), which change nothing on the screen. Once real output arrives
// (at < 0), it also scans VT sequences to detect synchronized updates
// (`CSI ? 2026 h` / `l`), cursor hide/show (`CSI ? 25 l` / `h`), and display
// erases (`CSI J` / `2J`) across chunk boundaries.
type afterPaint struct {
	at  int
	esc bool

	// Streaming VT scan state after real output starts (at < 0).
	wasVisible   bool // cursor was visible at the end of the last draw
	syncing      bool // inside CSI ? 2026 h ... l
	cursorHidden bool // saw CSI ? 25 l without a matching CSI ? 25 h
	erased       bool // saw CSI 0J/2J/3J without printable redraw after it

	st       uint8
	priv     byte
	inter    byte
	params   [8]int
	nparam   int
	cur      int
	hasCur   bool
	overflow bool
}

const (
	apGround uint8 = iota
	apEsc
	apCSI
	apStr
	apStrEsc
)

const statusOpen = "\x1b]7501;"

func (a *afterPaint) hold() screenHold {
	if a.syncing {
		return holdSync
	}
	if (a.wasVisible && a.cursorHidden) || a.erased {
		return holdRepaint
	}
	return holdNone
}

func (a *afterPaint) output(b []byte) bool {
	for i, c := range b {
		switch {
		case a.at < 0:
			a.scan(b[i:])
			return true
		case a.at < len(statusOpen):
			if c != statusOpen[a.at] {
				matched := a.at
				a.at = -1
				if matched > 0 {
					a.scan([]byte(statusOpen[:matched]))
				}
				a.scan(b[i:])
				return true
			}
			a.at++
		case c == 0x07 || a.esc && c == '\\':
			a.at, a.esc = 0, false
		default:
			a.esc = c == 0x1b
		}
	}
	return a.at < 0
}

func (a *afterPaint) scan(b []byte) {
	for _, c := range b {
		switch a.st {
		case apGround:
			if c == 0x1b {
				a.st = apEsc
			} else if c >= 0x20 && c != 0x7f || c == '\t' {
				a.erased = false
			}
		case apEsc:
			switch c {
			case '[':
				a.st = apCSI
				a.priv, a.inter = 0, 0
				a.nparam, a.cur, a.hasCur, a.overflow = 0, 0, false, false
			case ']', 'P', '_', '^', 'X':
				a.st = apStr
			case 0x1b:
				a.st = apEsc
			default:
				a.st = apGround
			}
		case apStr:
			if c == 0x07 {
				a.st = apGround
			} else if c == 0x1b {
				a.st = apStrEsc
			}
		case apStrEsc:
			switch c {
			case '\\':
				a.st = apGround
			case 0x1b:
				a.st = apStrEsc
			default:
				a.st = apStr
			}
		case apCSI:
			switch {
			case c >= '0' && c <= '9':
				if a.cur < 1_000_000 {
					a.cur = a.cur*10 + int(c-'0')
				}
				a.hasCur = true
			case c == ';':
				if a.nparam < len(a.params) {
					a.params[a.nparam] = a.cur
					a.nparam++
				} else {
					a.overflow = true
				}
				a.cur, a.hasCur = 0, false
			case c >= 0x3c && c <= 0x3f: // private prefix: < = > ?
				if a.nparam == 0 && !a.hasCur && a.priv == 0 {
					a.priv = c
				}
			case c >= 0x20 && c <= 0x2f: // intermediate
				if a.inter == 0 {
					a.inter = c
				}
			case c >= 0x40 && c <= 0x7e: // final byte
				if a.hasCur || a.nparam > 0 {
					if a.nparam < len(a.params) {
						a.params[a.nparam] = a.cur
						a.nparam++
					} else {
						a.overflow = true
					}
				}
				a.dispatchCSI(c)
				a.st = apGround
			case c == 0x18 || c == 0x1a:
				a.st = apGround
			case c == 0x1b:
				a.st = apEsc
			}
		}
	}
}

func (a *afterPaint) dispatchCSI(final byte) {
	if a.priv == '?' && a.inter == 0 && (final == 'h' || final == 'l') {
		on := final == 'h'
		for i := 0; i < a.nparam; i++ {
			switch a.params[i] {
			case 2026:
				a.syncing = on
				if !on {
					a.erased = false
				}
			case 25:
				a.cursorHidden = !on
				if on {
					a.erased = false
				}
			}
		}
		return
	}
	if a.priv == 0 && a.inter == 0 && final == 'J' {
		mode := 0
		if a.nparam > 0 {
			mode = a.params[0]
		}
		if mode == 0 || mode == 2 || mode == 3 {
			a.erased = true
		}
	}
}

// repaintCursorVisible scans a herdr-core repaint (which begins with CSI ! p
// showing the cursor and may toggle CSI ? 25 l / h) and reports whether the
// cursor ends visible.
func repaintCursorVisible(screen []byte) bool {
	vis := true
	i := 0
	for i < len(screen) {
		if screen[i] != 0x1b || i+1 >= len(screen) {
			i++
			continue
		}
		next := screen[i+1]
		if next == '[' {
			j := i + 2
			for j < len(screen) && (screen[j] < 0x40 || screen[j] > 0x7e) {
				j++
			}
			if j >= len(screen) {
				break
			}
			body, final := screen[i+2:j], screen[j]
			i = j + 1
			if len(body) == 1 && body[0] == '!' && final == 'p' {
				vis = true
				continue
			}
			if len(body) > 1 && body[0] == '?' && (final == 'h' || final == 'l') {
				on := final == 'h'
				p := body[1:]
				for len(p) > 0 {
					semi := bytes.IndexByte(p, ';')
					var tok []byte
					if semi < 0 {
						tok, p = p, nil
					} else {
						tok, p = p[:semi], p[semi+1:]
					}
					if len(tok) == 2 && tok[0] == '2' && tok[1] == '5' {
						vis = on
					}
				}
			}
			continue
		}
		if next == ']' || next == 'P' || next == '_' || next == '^' || next == 'X' {
			j := i + 2
			for j < len(screen) && screen[j] != 0x07 && !(screen[j] == 0x1b && j+1 < len(screen) && screen[j+1] == '\\') {
				j++
			}
			if j < len(screen) && screen[j] == 0x07 {
				i = j + 1
			} else {
				i = j + 2
			}
			continue
		}
		i += 2
	}
	return vis
}
