package herdr

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

type rewindCoreHC struct {
	mu       sync.Mutex
	terminal *jsonx.Object
	doc      *jsonx.Object
	cwd      string
	typed    []string
}

func (h *rewindCoreHC) Call(method string, params any, _ time.Duration) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := objOf(jsonx.DeepClone(params))
	switch method {
	case "hello":
		return obj("features", []any{"ansi"}), nil
	case "terminal.list":
		return obj("terminals", []any{jsonx.DeepClone(h.terminal)}), nil
	case "terminal.get":
		if addr, _ := strAt(p, "terminal"); addr != addressOf(h.terminal) {
			return nil, &RPCError{Code: "not_found", Message: "no terminal " + addr}
		}
		return jsonx.DeepClone(h.terminal), nil
	case "doc.get":
		return jsonx.DeepClone(h.doc), nil
	case "terminal.read":
		return obj("text", "$ "), nil
	case "terminal.keys":
		// Codex exits back to the shell when SleepAgent sends esc / ctrl+c.
		h.terminal.Set("foreground", obj("pid", 10.0, "argv", []any{"zsh"}, "cwd", h.cwd))
		h.terminal.Delete("status")
		return obj(), nil
	case "terminal.label":
		labels := objOf(h.terminal.Val("labels"))
		if labels == nil {
			labels = jsonx.NewObject()
		} else {
			labels = labels.Clone()
		}
		if set := objOf(val(p, "labels")); set != nil {
			for _, k := range set.Keys() {
				v := set.Val(k)
				if v == "" {
					labels.Delete(k)
				} else {
					labels.Set(k, v)
				}
			}
		}
		h.terminal.Set("labels", labels)
		return obj(), nil
	}
	return obj(), nil
}

func (h *rewindCoreHC) Observe(string, int, time.Duration) (CoreScreenRead, error) {
	return CoreScreenRead{Data: "$ ", Cols: 80, Rows: 24}, nil
}

func (h *rewindCoreHC) Type(_ string, data string, _, _ int, _ time.Duration) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.typed = append(h.typed, data)
	if strings.Contains(data, "codex") {
		h.terminal.Set("foreground", obj("pid", 30.0, "argv", []any{"codex"}, "cwd", h.cwd))
		h.terminal.Set("status", obj("state", "idle"))
	}
	return nil
}

func (h *rewindCoreHC) label(k string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, _ := labelOf(h.terminal, k)
	return v
}

type rewindCoreBackend struct {
	sock string
	src  *CoreSource
}

func (b *rewindCoreBackend) Socket() string     { return b.sock }
func (b *rewindCoreBackend) SetSocket(s string) { b.sock = s }
func (b *rewindCoreBackend) Sockets() []string  { return []string{b.sock} }
func (b *rewindCoreBackend) Snapshot(context.Context) (*jsonx.Object, error) {
	return b.src.Snapshot()
}
func (b *rewindCoreBackend) Subscribe(func(string, *jsonx.Object), func(error)) func() {
	return func() {}
}

func TestRewindCodexCorePaneUpdatesSession(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	cwd := filepath.Join(t.TempDir(), "proj")
	codexHome := filepath.Join(home, ".codex")
	oldID := "11111111-2222-4333-8444-555555555555"
	rollout := filepath.Join(codexHome, "sessions", "2026", "11", "29", "rollout-2026-11-29T09-00-00-"+oldID+".jsonl")
	ts := func(s string) string { return `"timestamp":"2026-11-29T09:00:` + s + `.000Z"` }
	writeRows(t, rollout,
		`{`+ts("00")+`,"type":"session_meta","payload":{"id":"`+oldID+`","cwd":`+jsonx.MarshalString(cwd)+`}}`,
		`{`+ts("01")+`,"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
		`{`+ts("01")+`,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}]}}`,
		`{`+ts("03")+`,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"one"}]}}`,
		`{`+ts("04")+`,"type":"event_msg","payload":{"type":"task_complete"}}`,
		`{`+ts("10")+`,"type":"event_msg","payload":{"type":"task_started","turn_id":"t2"}}`,
		`{`+ts("10")+`,"type":"turn_context","payload":{"cwd":`+jsonx.MarshalString(cwd)+`}}`,
		`{`+ts("10")+`,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"second"}]}}`,
		`{`+ts("12")+`,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"two"}]}}`,
	)
	pts, err := RewindPoints(&herdrtranscript.Transcript{Path: rollout, Format: herdrtranscript.Codex})
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 2 {
		t.Fatalf("expected 2 rewind points, got %d", len(pts))
	}

	var nowMu sync.Mutex
	now := isoMs(t, "2026-11-30T10:30:00.000Z")
	nowFn := func() float64 {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	sleepFn := func(ms int) {
		nowMu.Lock()
		now += float64(ms)
		nowMu.Unlock()
	}
	hc := &rewindCoreHC{
		cwd: cwd,
		doc: obj("value", obj("spaces", []any{
			obj("id", "sp1", "folder", cwd, "name", "proj", "tabs", []any{
				obj("id", "tab1", "name", "", "root", obj("id", "tab1", "type", "row", "children", []any{
					obj("id", "p1", "type", "block", "content", obj("terminal", "t1")),
				})),
			}),
		}), "version", 1.0),
		terminal: obj(
			"address", "t1",
			"state", "live",
			"cwd", cwd,
			"pid", 10.0,
			"argv", []any{"zsh"},
			"foreground", obj("pid", 20.0, "argv", []any{"codex"}, "cwd", cwd),
			"status", obj("state", "idle"),
			"labels", obj(
				SpaceLabel, "sp1",
				SessionLabel, "codex:id:"+oldID,
				FoundByLabel, FoundBy,
			),
		),
	}
	src := NewCoreSource(hc, CoreSourceOptions{
		Home:             home,
		AppSocket:        filepath.Join(dir, "app", "herdr-app.sock"),
		ClaudeConfigDirs: func() []string { return nil },
		Processes:        func() (*Processes, error) { return ccProcesses(nil), nil },
		Codex:            csCodex{answer: func() any { return nil }, calls: &[]any{}},
		Alive:            func(float64) bool { return true },
		Now:              nowFn,
		AppRunning:       func() bool { return false },
		Sleep:            sleepFn,
	})

	coreSock := filepath.Join(dir, "hc.sock")
	clock := newFakeClock()
	timers := &runtimeTimers{}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             snapsClient(nil),
		Core:            &rewindCoreBackend{sock: coreSock, src: src},
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == coreSock }, Home: home, Clock: clock},
		Now:             nowFn,
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return []string{codexHome} },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
		Checkpoints:     NewCheckpoints(filepath.Join(dir, "cp"), nil, nowFn),
	})
	src.accounts = r.Accounts
	r.CoreSource = src
	r.Router.Core = src
	r.Calls.Pause = func(int) {}
	r.Calls.Ps = func() string { return "" }
	r.Calls.Kill = func(float64, string) {}
	r.Calls.RandHex = func() string { return "1a2b3c4d" }
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2e9)
	r.Listener.Wait()

	if p := r.PaneSession("hc:t1"); p == nil || paneSessionOf(p) != oldID {
		t.Fatalf("initial pane session = %v, want %s", p, oldID)
	}

	got, err := r.Rewind("hc:t1", pts[1].ID, "conversation")
	if err != nil {
		t.Fatalf("Rewind failed: %v", err)
	}
	sid, _ := strAt(got, "session_id")
	if sid == "" || sid == oldID {
		t.Fatalf("expected new forked session_id, got %q (result=%s)", sid, jsonx.MarshalString(got))
	}
	if want := "codex:id:" + sid; hc.label(SessionLabel) != want {
		t.Fatalf("%s = %q, want %q", SessionLabel, hc.label(SessionLabel), want)
	}
	if hc.label(FoundByLabel) != FoundBy {
		t.Fatalf("%s = %q, want %q", FoundByLabel, hc.label(FoundByLabel), FoundBy)
	}

	// pane.get and Snapshot must now report the forked session immediately.
	paneRes, err := src.Call("pane.get", obj("pane_id", "hc:t1"), 2*time.Second)
	if err != nil {
		t.Fatalf("pane.get failed: %v", err)
	}
	if gotID := strOr(routeField(paneRes, "pane", "agent_session", "value")); gotID != sid {
		t.Fatalf("pane.get agent_session = %q, want %q", gotID, sid)
	}
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	var snapID string
	for _, p := range snapshotPanes(snap) {
		if v, _ := strAt(p, "pane_id"); v == "hc:t1" {
			snapID = paneSessionOf(p)
		}
	}
	if snapID != sid {
		t.Fatalf("Snapshot agent_session = %q, want %q", snapID, sid)
	}
}
