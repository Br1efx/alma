package herdr

// Live observe-only tap on herdr-core panes to capture Kitty graphics APC
// sequences while a pane is viewed in Chat or Terminal mode.
//
// CoreWatch closes and re-attaches on every screen redraw, which would clip
// multi-chunk image uploads and misses uploads sent while the user is in Chat
// mode. Keeping a dedicated observe-only channel per viewed pane lets every
// Kitty upload arrive whole and stays ready across Chat <-> Terminal switches.

import (
	"bytes"
	"encoding/binary"
	"io"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	kittyTapGrace    = 30 * time.Second
	kittyTapCredit   = 64 * 1024
	kittyTapRetryMin = 2 * time.Second
	kittyTapRetryMax = 16 * time.Second
)

// kittyTapHub manages per-pane Kitty graphics state and live observe taps.
type kittyTapHub struct {
	open     func(terminal string, onData func([]byte)) (stop func(), done <-chan bool)
	putImage func(raw []byte, mediaType string) string
	onChange func(paneID string)
	grace    time.Duration

	mu     sync.Mutex
	closed bool
	panes  map[string]*kittyTapEntry
}

type kittyTapEntry struct {
	paneID   string
	terminal string
	state    *kittyPaneState

	refs    int
	running bool
	stop    func()
	cancel  chan struct{} // closed to wake/stop a sleeping retry loop
	linger  *time.Timer
}

func newKittyTapHub(c *CoreClient, putImage func(raw []byte, mediaType string) string, onChange func(paneID string)) *kittyTapHub {
	h := &kittyTapHub{
		putImage: putImage,
		onChange: onChange,
		grace:    kittyTapGrace,
		panes:    map[string]*kittyTapEntry{},
	}
	if c != nil {
		h.open = c.tapObserve
	}
	return h
}

// Watch keeps a live Kitty tap open for paneID while a viewer (Chat or
// Terminal stream) is attached; call the returned function when it leaves.
func (h *kittyTapHub) Watch(paneID string) func() {
	if h == nil || !isCoreID(paneID) || h.open == nil {
		return func() {}
	}
	term := fromCoreID(paneID)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return func() {}
	}
	e := h.panes[paneID]
	if e == nil {
		e = &kittyTapEntry{
			paneID:   paneID,
			terminal: term,
			state:    newKittyPaneState(h.putImage),
		}
		h.panes[paneID] = e
	}
	if e.linger != nil {
		e.linger.Stop()
		e.linger = nil
	}
	e.refs++
	if !e.running {
		e.running = true
		e.cancel = make(chan struct{})
		go h.run(e, e.cancel)
	}
	h.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() { h.unwatch(paneID) })
	}
}

func (h *kittyTapHub) stopEntryLocked(e *kittyTapEntry) func() {
	if e.linger != nil {
		e.linger.Stop()
		e.linger = nil
	}
	if e.cancel != nil {
		close(e.cancel)
		e.cancel = nil
	}
	return e.stop
}

func (h *kittyTapHub) unwatch(paneID string) {
	h.mu.Lock()
	e := h.panes[paneID]
	if e == nil {
		h.mu.Unlock()
		return
	}
	if e.refs > 0 {
		e.refs--
	}
	if e.refs > 0 || !e.running || h.closed {
		h.mu.Unlock()
		return
	}
	if e.linger != nil {
		e.linger.Stop()
	}
	grace := h.grace
	if grace <= 0 {
		stop := h.stopEntryLocked(e)
		h.mu.Unlock()
		if stop != nil {
			stop()
		}
		return
	}
	e.linger = time.AfterFunc(grace, func() {
		h.mu.Lock()
		var stop func()
		if cur := h.panes[paneID]; cur == e && e.refs == 0 {
			stop = h.stopEntryLocked(e)
		}
		h.mu.Unlock()
		if stop != nil {
			stop()
		}
	})
	h.mu.Unlock()
}

func (h *kittyTapHub) run(e *kittyTapEntry, cancel <-chan struct{}) {
	retry := kittyTapRetryMin
	for {
		h.mu.Lock()
		if h.closed || e.cancel != cancel || (e.refs == 0 && e.linger == nil) {
			e.running = false
			e.stop = nil
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()

		began := time.Now()
		stop, done := h.open(e.terminal, func(b []byte) {
			if e.state.Feed(b) && h.onChange != nil {
				h.onChange(e.paneID)
			}
		})

		h.mu.Lock()
		if h.closed || e.cancel != cancel || (e.refs == 0 && e.linger == nil) {
			e.running = false
			e.stop = nil
			h.mu.Unlock()
			if stop != nil {
				stop()
			}
			return
		}
		e.stop = stop
		h.mu.Unlock()

		ended := false
		if done != nil {
			ended = <-done
		}
		if stop != nil {
			stop()
		}

		h.mu.Lock()
		e.stop = nil
		if h.closed || ended || e.cancel != cancel || (e.refs == 0 && e.linger == nil) {
			e.running = false
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()

		if time.Since(began) > kittyTapRetryMax {
			retry = kittyTapRetryMin
		}
		t := time.NewTimer(retry)
		select {
		case <-cancel:
			t.Stop()
			h.mu.Lock()
			e.running = false
			h.mu.Unlock()
			return
		case <-t.C:
		}
		retry = min(retry*2, kittyTapRetryMax)
	}
}

// PlacementsJSON returns the active virtual placements for paneID (as JSON
// objects) and their version.
func (h *kittyTapHub) PlacementsJSON(paneID string) ([]any, uint64) {
	if h == nil {
		return nil, 0
	}
	h.mu.Lock()
	e := h.panes[paneID]
	h.mu.Unlock()
	if e == nil {
		return nil, 0
	}
	return e.state.SnapshotJSON()
}

// Prune forgets panes no longer present in live snapshots.
func (h *kittyTapHub) Prune(liveIDs map[string]bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	var stops []func()
	for id, e := range h.panes {
		if liveIDs[id] || e.refs > 0 {
			continue
		}
		if stop := h.stopEntryLocked(e); stop != nil {
			stops = append(stops, stop)
		}
		delete(h.panes, id)
	}
	h.mu.Unlock()
	for _, s := range stops {
		s()
	}
}

// Close stops all active taps on shutdown.
func (h *kittyTapHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.closed = true
	var stops []func()
	for _, e := range h.panes {
		if stop := h.stopEntryLocked(e); stop != nil {
			stops = append(stops, stop)
		}
	}
	h.panes = map[string]*kittyTapEntry{}
	h.mu.Unlock()
	for _, s := range stops {
		s()
	}
}

// tapObserve opens an observe-only attach channel on CoreClient and delivers
// every FrameData payload to onData until stopped or the stream closes.
// done receives true when the terminal ended cleanly (FrameClose, not_found,
// or finished), false on a transient connection error.
func (c *CoreClient) tapObserve(terminal string, onData func([]byte)) (stop func(), done <-chan bool) {
	conn, err := c.dial(IPCPath(c.Socket(), c.goos), 5*time.Second)
	if err != nil {
		ch := make(chan bool, 1)
		ch <- false
		close(ch)
		return func() {}, ch
	}
	var closeOnce sync.Once
	stopFn := func() {
		closeOnce.Do(func() {
			_ = conn.Close()
		})
	}
	doneCh := make(chan bool, 1)
	go func() {
		ended := false
		defer func() {
			stopFn()
			doneCh <- ended
			close(doneCh)
		}()
		if _, err := conn.Write(c.helloLine()); err != nil {
			return
		}
		buf := make([]byte, 32*1024)
		in := 0
		ready := false
		var channel uint32
		attach := attachFrame(c, terminal, 80, 24, 0, true)
		credited := 0
		total := 0
		for {
			if in == len(buf) {
				buf = append(buf, make([]byte, len(buf))...)
			}
			n, rerr := conn.Read(buf[in:])
			in += n
			used := 0
			if !ready {
				nl := bytes.IndexByte(buf[:in], '\n')
				if nl >= 0 {
					v, perr := jsonx.Parse(buf[:nl])
					if perr != nil {
						return
					}
					reply := objOf(v)
					if reply == nil {
						reply = jsonx.NewObject()
					}
					if err := framedOK(reply); err != nil {
						return
					}
					ready = true
					used = nl + 1
					if _, werr := conn.Write(attach); werr != nil {
						return
					}
				}
			}
			if ready {
				for in-used >= frameHeader {
					fl := int(binary.LittleEndian.Uint32(buf[used+5:]))
					if in-used-frameHeader < fl {
						break
					}
					f := CoreFrame{
						Channel: binary.LittleEndian.Uint32(buf[used:]),
						Type:    buf[used+4],
						Payload: buf[used+frameHeader : used+frameHeader+fl],
					}
					used += frameHeader + fl
					if f.Channel == 0 && f.Type == FrameData && channel == 0 {
						skip, ch, _, aerr := attachReply(f)
						if skip {
							continue
						}
						if aerr != nil {
							if re, ok := aerr.(*RPCError); ok && (re.Code == "not_found" || re.Code == "finished") {
								ended = true
							}
							return
						}
						channel = uint32(ch)
						continue
					}
					if channel == 0 || f.Channel != channel {
						continue
					}
					if f.Type == FrameClose {
						ended = true
						return
					}
					if f.Type == FrameData && len(f.Payload) > 0 {
						total += len(f.Payload)
						if total-credited >= kittyTapCredit {
							inc := total - credited
							credited = total
							_, _ = conn.Write(creditFrame(float64(channel), inc))
						}
						onData(f.Payload)
					}
				}
			}
			if used > 0 {
				in = copy(buf, buf[used:in])
			}
			if rerr != nil {
				if rerr == io.EOF {
					return
				}
				return
			}
		}
	}()
	return stopFn, doneCh
}
