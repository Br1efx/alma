package herdr

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestCoreStatusGolden runs testdata/corestatus-cases.json the way
// electron/herdr/corestatus.golden.test.ts runs it through HerdrCoreSource,
// and compares the output to its golden, byte for byte.
func TestCoreStatusGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/corestatus-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases := asList(ccGet(doc, "cases"))
	goldenRaw, err := os.ReadFile("testdata/corestatus-golden.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	golden := strings.Split(strings.TrimSuffix(string(goldenRaw), "\n"), "\n")
	if len(golden) != len(cases) {
		t.Fatalf("golden has %d lines, cases %d", len(golden), len(cases))
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, raw := range cases {
		dir := filepath.Join(root, "c"+strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := jsonx.NewObject()
		line.Set("name", ccGet(raw, "name"))
		line.Set("out", cstRun(t, dir, ccFill(raw, dir)))
		esc := strings.Trim(jsonx.MarshalString(dir), `"`)
		got := strings.ReplaceAll(jsonx.MarshalString(line), esc, "@DIR@")
		if got != golden[i] {
			t.Errorf("case %d:\n go: %s\n ts: %s", i, got, golden[i])
		}
	}
}

func cstRun(t *testing.T, dir string, c any) any {
	ccWrite(t, dir, ccGet(c, "files"), ccGet(c, "mtimes"))
	var step any
	screens := map[string]string{}
	var reads, claudeReads, piReads, statusReads []string
	var labels []any
	procAsks := 0
	var ps any
	dead := func(pid float64) bool {
		for _, d := range asList(ccGet(step, "dead")) {
			if ccNum(d) == pid {
				return true
			}
		}
		return false
	}
	label := func(address string, l *jsonx.Object) { labels = append(labels, []any{address, l}) }
	now := func() float64 { return ccNum(ccGet(step, "now")) }
	windows := ccGet(c, "windows") == true
	step = asList(ccGet(c, "steps"))[0]
	cc := NewCoreClaude(CoreClaudeDeps{
		Home:         dir,
		Windows:      windows,
		ConfigDirs:   func() []string { return []string{} },
		AskProcesses: func() { procAsks++ },
		ReadScreen: func(address string) {
			reads = append(reads, address)
			claudeReads = append(claudeReads, address)
		},
		Label: label,
		Alive: func(pid int) bool { return !dead(float64(pid)) },
		Now:   now,
	})
	sessions := NewCoreSessions(CoreSessionsDeps{
		Home:     dir,
		Windows:  windows,
		Claude:   cc,
		Codex:    csCodex{answer: func() any { return ccGet(step, "codex") }, calls: &[]any{}},
		Machines: func() []NamedMachine { return nil },
		ReadPiScreen: func(address string) {
			reads = append(reads, address)
			piReads = append(piReads, address)
		},
		AskStart: func(float64) {},
		Label:    label,
		PidAlive: func(pid float64) bool { return !dead(pid) },
		Now:      now,
	})
	// Made once the clock is the case's: Alma began watching at the first step.
	s := NewCoreStatus(CoreStatusDeps{
		Home:     dir,
		Windows:  windows,
		Claude:   cc,
		Sessions: sessions,
		ReadScreen: func(address string) {
			reads = append(reads, address)
			statusReads = append(statusReads, address)
		},
		CodexHomes: func() []string { return []string{filepath.Join(dir, ".codex")} },
		Now:        now,
	})
	out := []any{}
	for _, st := range asList(ccGet(c, "steps")) {
		step = st
		if v := ccGet(st, "ps"); v != nil {
			ps = v
			cc.SetProcesses(ccProcesses(v))
		}
		sc := ccGet(st, "screens")
		for _, a := range ccKeys(sc) {
			screens[a] = ccStr(ccGet(sc, a))
		}
		reads, claudeReads, piReads, statusReads, labels, procAsks = []string{}, nil, nil, nil, []any{}, 0
		for _, rel := range asList(ccGet(st, "remove")) {
			os.Remove(filepath.Join(dir, ccStr(rel)))
		}
		ccWrite(t, dir, ccGet(st, "files"), ccGet(st, "mtimes"))
		terminals := []*jsonx.Object{}
		for _, x := range asList(ccGet(st, "terminals")) {
			terminals = append(terminals, x.(*jsonx.Object))
		}
		s.NoticeTitles(terminals)
		s.DropLeftStatus(terminals)
		sessions.FindSessions(terminals)
		s.InferStatus(terminals)
		each := []any{}
		for _, term := range terminals {
			o := jsonx.NewObject()
			o.Set("address", addressOf(term))
			o.Set("status", term.Val("status"))
			o.Set("status_ms", term.Val("status_ms"))
			each = append(each, o)
		}
		// Node's answers come after the look, as the promises settle.
		for _, a := range claudeReads {
			cc.ScreenRead(a, screens[a])
		}
		for _, a := range piReads {
			sessions.PiScreenRead(a, screens[a])
		}
		for _, a := range statusReads {
			s.ScreenRead(a, screens[a])
		}
		if procAsks > 0 {
			cc.SetProcesses(ccProcesses(ps))
		}
		o := jsonx.NewObject()
		o.Set("reads", reads)
		o.Set("labels", labels)
		o.Set("procAsks", float64(procAsks))
		o.Set("terminals", each)
		s.mu.Lock()
		o.Set("turns", ccSorted(s.turns, func(v *statusTurn) any {
			var state any
			if v.state != "" {
				state = v.state
			}
			return []any{v.file, v.mtime, v.size, v.written, v.turn.JSON(), state, v.since}
		}))
		o.Set("transcripts", ccSorted(s.transcripts, func(v transcriptAt) any { return []any{v.file, v.at} }))
		o.Set("asking", ccSorted(s.asking, func(v bool) any { return v }))
		o.Set("readAt", ccSorted(s.screenReadAt, func(v float64) any { return v }))
		o.Set("askedAt", ccSorted(s.screenAskedAt, func(v float64) any { return v }))
		o.Set("titles", ccSorted(s.titles, func(v any) any { return v }))
		s.mu.Unlock()
		out = append(out, o)
	}
	return out
}

// TestCoreStatusMirrorsNode: the parts of core-source.ts this port follows.
func TestCoreStatusMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "core-source.ts")
	for _, want := range []string{
		"const FIRST_SCREEN_AGENTS = new Set(['claude', 'codex']);",
		"const TRANSCRIPT_RECHECK_MS = 60_000;",
		"if (changed && this.shellHidesChildren) void this.refreshProcesses(true);",
		"if (!isShell(t) || !t.foreground?.pid || (t.pid && t.foreground.pid !== t.pid)) continue;",
		"if (!this.processes.size || this.agentUnderShell(t)) continue;",
		"const fresh = agent !== 'codex' || Date.now() - (known?.at ?? 0) < TRANSCRIPT_RECHECK_MS;",
		"if (reported && (reported === 'blocked' || this.agentOf(t) !== 'claude')) continue;",
		"const written = entry?.file === file ? Math.max(st.mtime, now) : st.mtime;",
		"if (state === 'done' && entry.written < this.startedAt) state = 'idle';",
		"else if (state === 'working' && entry.turn.toolPending && now - entry.written > 1_500) {",
		"return (s.status === 'idle' || s.status === 'shell') && s.statusAt ? s.statusAt : null;",
		"if ((this.screenReadAt.get(address) ?? 0) > now - 2_000) return;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("core-source.ts changed: %q gone", want)
		}
	}
}

// A spinner turning in an agent's title is no new program: on Windows each
// title change asked for the process list (X: @soidasoidakenvx).
func TestTitleProgramChanged(t *testing.T) {
	same := [][2]any{
		{"⠋ agy", "⠙ agy"},
		{"✳ Fix the login bug", "✶ Fix the login bug"},
		{"Thinking.", "Thinking..."},
		{nil, ""},
	}
	for _, c := range same {
		if TitleProgramChanged(c[0], c[1]) {
			t.Fatalf("%q → %q is a spinner's frame", c[0], c[1])
		}
	}
	changed := [][2]any{
		{"pwsh", "agy"},
		{"C:\\Users\\me\\proj", "✳ Claude Code"},
		{"", "agy"},
	}
	for _, c := range changed {
		if !TitleProgramChanged(c[0], c[1]) {
			t.Fatalf("%q → %q is another program", c[0], c[1])
		}
	}
}

// One process list at a time: an ask while one is under way waits for it
// instead of starting a second PowerShell (X: @soidasoidakenvx).
func TestAskProcessesOneAtATime(t *testing.T) {
	var queue []func()
	lists := 0
	src := NewCoreSource(nil, CoreSourceOptions{
		Windows:   true,
		Processes: func() (*Processes, error) { lists++; return &Processes{}, nil },
		Go:        func(f func()) { queue = append(queue, f) },
	})
	src.askProcesses()
	src.askProcesses()
	src.askProcesses()
	if len(queue) != 1 {
		t.Fatalf("%d lists started while one was under way", len(queue))
	}
	queue[0]()
	src.askProcesses()
	if len(queue) != 2 {
		t.Fatal("a list once the last is done")
	}
	queue[1]()
	if lists != 2 {
		t.Fatalf("lists %d", lists)
	}
}

// hc can report a finished agy reply ending in a numbered list as blocked;
// CoreStatus must cross-check the screen and agy transcript and settle it back
// to done/idle only when the input box is ready and nothing asks or waits.
func TestCoreStatusAgyNumberedReplyNotBlocked(t *testing.T) {
	t.Setenv("ANTIGRAVITY_GEMINI_DIR", "")
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "")
	t.Setenv("JETSKI_APP_DATA_DIR", "")

	const sessID = "11111111-2222-3333-4444-555555555555"
	const startClock = 1_000_000_000.0
	readyScreen := "Here is the summary:\n1. Fixed the parser\n2. Added tests\n\n────────────────────\n> \n────────────────────\n? for shortcuts\n"
	quotaScreen := "Antigravity CLI\n\nYou have reached your quota limit.\n\n❯ Add AI credits\n  Switch model\n  Not now\n\nEnter to confirm · Esc to cancel\n"
	approvalScreen := "┃ ctrl+k approve · alt+j manage\n────────────────────\n> \n────────────────────\n? for shortcuts\n"
	workingScreen := "⣿ Working...\n────────────────────\n> \n──────────────────── esc to cancel\n"

	doneLine := `{"step_index":2,"type":"PLANNER_RESPONSE","tool_calls":[]}`
	askLine := `{"step_index":2,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"ask_question"}]}`
	pendingToolLine := `{"step_index":2,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command"}]}`
	workingLine := `{"step_index":2,"type":"USER_INPUT"}`

	cases := []struct {
		name       string
		transcript string
		mtime      float64
		screen     string
		statusJSON string
		wantState  string
		wantNoKind bool
	}{
		{
			name:       "finished numbered reply after start becomes done",
			transcript: doneLine,
			mtime:      startClock + 5_000,
			screen:     readyScreen,
			statusJSON: `{"app":"agy","state":"blocked","kind":"ask"}`,
			wantState:  "done",
			wantNoKind: true,
		},
		{
			name:       "finished numbered reply before start becomes idle",
			transcript: doneLine,
			mtime:      startClock - 5_000,
			screen:     readyScreen,
			statusJSON: `{"app":"agy","state":"blocked","kind":"approve"}`,
			wantState:  "idle",
			wantNoKind: true,
		},
		{
			name:       "quota dialog stays blocked",
			transcript: doneLine,
			mtime:      startClock + 5_000,
			screen:     quotaScreen,
			statusJSON: `{"app":"agy","state":"blocked"}`,
			wantState:  "blocked",
		},
		{
			name:       "subagent approval bar stays blocked",
			transcript: doneLine,
			mtime:      startClock + 5_000,
			screen:     approvalScreen,
			statusJSON: `{"app":"agy","state":"blocked"}`,
			wantState:  "blocked",
		},
		{
			name:       "unanswered ask_question stays blocked",
			transcript: askLine,
			mtime:      startClock + 5_000,
			screen:     readyScreen,
			statusJSON: `{"app":"agy","state":"blocked"}`,
			wantState:  "blocked",
		},
		{
			name:       "pending tool call stays blocked",
			transcript: pendingToolLine,
			mtime:      startClock + 5_000,
			screen:     readyScreen,
			statusJSON: `{"app":"agy","state":"blocked"}`,
			wantState:  "blocked",
		},
		{
			name:       "active working turn stays blocked instead of done",
			transcript: workingLine,
			mtime:      startClock + 5_000,
			screen:     workingScreen,
			statusJSON: `{"app":"agy","state":"blocked"}`,
			wantState:  "blocked",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			trFile := filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessID, ".system_generated", "logs", "transcript.jsonl")
			if err := os.MkdirAll(filepath.Dir(trFile), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(trFile, []byte(tc.transcript+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			mt := time.UnixMilli(int64(tc.mtime))
			if err := os.Chtimes(trFile, mt, mt); err != nil {
				t.Fatal(err)
			}

			clock := startClock
			now := func() float64 { return clock }
			cc := NewCoreClaude(CoreClaudeDeps{Home: home, Now: now})
			sessions := NewCoreSessions(CoreSessionsDeps{Home: home, Claude: cc, Now: now})
			reads := 0
			s := NewCoreStatus(CoreStatusDeps{
				Home:     home,
				Claude:   cc,
				Sessions: sessions,
				Now:      now,
				ReadScreen: func(address string) {
					reads++
				},
			})

			makeTerm := func() *jsonx.Object {
				raw := `{"address":"t1","state":"live","cwd":"/work","labels":{"alma.session":"agy:id:` + sessID + `"},"status":` + tc.statusJSON + `,"foreground":{"pid":7,"name":"agy","argv":["agy"],"cwd":"/work"}}`
				v, err := jsonx.Parse([]byte(raw))
				if err != nil {
					t.Fatal(err)
				}
				return v.(*jsonx.Object)
			}

			// First look requests the screen read and leaves hc's state alone.
			clock = startClock + 10_000
			t1 := makeTerm()
			s.InferStatus([]*jsonx.Object{t1})
			if reads != 1 {
				t.Fatalf("expected 1 screen read, got %d", reads)
			}
			if got, _ := strAt(objOf(t1.Val("status")), "state"); got != "blocked" {
				t.Fatalf("before screen read: state = %q, want blocked", got)
			}

			// Hand back the screen and check the next poll.
			s.ScreenRead("t1", tc.screen)
			t2 := makeTerm()
			s.InferStatus([]*jsonx.Object{t2})
			st := objOf(t2.Val("status"))
			got, _ := strAt(st, "state")
			if got != tc.wantState {
				t.Fatalf("after screen read: state = %q, want %q", got, tc.wantState)
			}
			if tc.wantNoKind && st.Has("kind") {
				t.Fatalf("stale kind should be cleared, got %v", st.Val("kind"))
			}
		})
	}
}

// AgyBoxOnScreen must inspect local hc:* terminals (Windows/Linux herdr-core)
// instead of short-circuiting on isCoreID, while still skipping remote panes.
func TestAgyBoxOnScreenCoreID(t *testing.T) {
	calls := []string{}
	r := &PaneReaders{
		Call: func(method string, params any, _ time.Duration) (any, error) {
			id := jsonx.ToString(routeField(params, "pane_id"))
			calls = append(calls, method+":"+id)
			return obj("read", obj("text", "1. One\n2. Two\n────────────────────\n> \n────────────────────\n? for shortcuts\n")), nil
		},
		RemoteAddress: func(id string) string {
			if strings.Contains(id, "/") {
				return id
			}
			return ""
		},
		Now:   func() float64 { return 10_000 },
		Spawn: func(f func()) { f() },
		After: func(float64, func()) {},
	}

	localPane := obj("pane_id", "hc:a1", "agent", "agy", "agent_status", "blocked")
	// First call starts the read; second call returns the cached true result.
	if got := r.AgyBoxOnScreen("hc:a1", localPane); got {
		t.Fatalf("first call should return false before read completes")
	}
	if !r.AgyBoxOnScreen("hc:a1", localPane) {
		t.Fatalf("expected AgyBoxOnScreen(hc:a1) to return true once input box was read")
	}
	if len(calls) != 1 || calls[0] != "pane.read:hc:a1" {
		t.Fatalf("unexpected calls for local hc pane: %v", calls)
	}

	calls = nil
	remotePane := obj("pane_id", "hc:box/a2", "agent", "agy", "agent_status", "blocked")
	if r.AgyBoxOnScreen("hc:box/a2", remotePane) {
		t.Fatalf("remote pane must return false")
	}
	if len(calls) != 0 {
		t.Fatalf("remote pane must not trigger pane.read, got %v", calls)
	}
}
