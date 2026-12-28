package herdr

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func TestCodexLaunchFromArgsAndArgv(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want AgentCurrent
	}{
		{
			name: "short -c and -m",
			argv: []string{"codex", "-m", "gpt-6.3-astra", "-c", "model_reasoning_effort=xhigh"},
			want: AgentCurrent{Model: "gpt-6.3-astra", Effort: "xhigh"},
		},
		{
			name: "quoted --config and --model",
			argv: []string{`C:\Users\me\AppData\Roaming\npm\codex.cmd`, "--model=gpt-6.3-astra", `--config=model_reasoning_effort="XHigh"`},
			want: AgentCurrent{Model: "gpt-6.3-astra", Effort: "xhigh"},
		},
		{
			name: "node wrapper with -c=",
			argv: []string{"node.exe", `C:\npm\node_modules\@openai\codex\bin\codex.js`, "-c=model=gpt-6.2-sol", "-c", "model_reasoning_effort='medium'", "-c", "model_reasoning_effort=xhigh"},
			want: AgentCurrent{Model: "gpt-6.2-sol", Effort: "xhigh"},
		},
		{
			name: "stops at --",
			argv: []string{"codex", "-c", "model_reasoning_effort=xhigh", "--", "-c", "model_reasoning_effort=low", "-m", "other"},
			want: AgentCurrent{Effort: "xhigh"},
		},
		{
			name: "no overrides",
			argv: []string{"codex", "--yolo", "resume", "sess-1"},
			want: AgentCurrent{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CodexLaunchFromArgv(tc.argv); got != tc.want {
				t.Fatalf("CodexLaunchFromArgv(%q) = %+v, want %+v", tc.argv, got, tc.want)
			}
		})
	}
}

func TestHasEffortArgHandlesCodexConfigVariants(t *testing.T) {
	for _, args := range [][]string{
		{"-c", "model_reasoning_effort=xhigh"},
		{"--config", "model_reasoning_effort=xhigh"},
		{"-c=model_reasoning_effort=xhigh"},
		{"--config=model_reasoning_effort=xhigh"},
	} {
		if !hasEffortArg(args) {
			t.Errorf("hasEffortArg(%q) = false, want true", args)
		}
	}
	if hasEffortArg([]string{"--", "-c", "model_reasoning_effort=xhigh"}) {
		t.Errorf("hasEffortArg after -- should be false")
	}
}

func TestCoreSourceTracksCodexLaunchAcrossStartAndSnapshot(t *testing.T) {
	now := 1000.0
	var listed []*jsonx.Object
	client := &stubCoreClient{call: func(method string, params any) (any, error) {
		switch method {
		case "terminal.list":
			arr := make([]any, len(listed))
			for i, tm := range listed {
				arr[i] = tm
			}
			return obj("terminals", arr), nil
		case "layout.get":
			return obj("value", nil), nil
		}
		return obj(), nil
	}}
	src := NewCoreSource(client, CoreSourceOptions{
		Home: t.TempDir(),
		Now:  func() float64 { return now },
		Processes: func() (*Processes, error) {
			return &Processes{}, nil
		},
	})

	// Immediately after agent.start, startedCodexLaunch supplies the pane's effort.
	src.SetStartedCodexLaunch("t1", CodexLaunchFromArgs([]string{"-c", "model_reasoning_effort=xhigh"}))
	if got := src.CodexLaunch("hc:t1"); got != (AgentCurrent{Effort: "xhigh"}) {
		t.Fatalf("started CodexLaunch = %+v, want xhigh", got)
	}

	// Snapshot observes live codex argv (even without startedCodexLaunch).
	listed = []*jsonx.Object{
		jobj(t, `{"address":"t1","status":"running","argv":["codex","-m","gpt-6.3-astra","-c","model_reasoning_effort=xhigh"],"foreground":{"pid":42,"argv":["codex","-m","gpt-6.3-astra","-c","model_reasoning_effort=xhigh"],"cwd":"/work"}}`),
		jobj(t, `{"address":"t2","status":"running","argv":["codex"],"foreground":{"pid":43,"argv":["codex"],"cwd":"/work"}}`),
	}
	src.notePermissionModes(listed)
	if got := src.CodexLaunch("hc:t1"); got != (AgentCurrent{Model: "gpt-6.3-astra", Effort: "xhigh"}) {
		t.Fatalf("live CodexLaunch(t1) = %+v, want gpt-6.3-astra/xhigh", got)
	}
	if got := src.CodexLaunch("hc:t2"); got != (AgentCurrent{}) {
		t.Fatalf("live CodexLaunch(t2) = %+v, want empty", got)
	}

	// Clearing on a fresh agent start with no flags removes stale effort.
	src.SetStartedCodexLaunch("t1", AgentCurrent{})
	if got := src.CodexLaunch("hc:t1"); got != (AgentCurrent{}) {
		t.Fatalf("cleared CodexLaunch(t1) = %+v, want empty", got)
	}
}

func TestChatPageUsesPaneCodexLaunchEffortInsteadOfGlobalDefault(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	homeDir := filepath.Join(root, "home")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)

	// Global Codex config starts on "ultra", then changes to "medium".
	codexCfg := filepath.Join(homeDir, ".codex", "config.toml")
	write(t, codexCfg, "model = \"gpt-6.3-astra\"\nmodel_reasoning_effort = \"ultra\"\n")

	// Rollout has a turn_context without effort (or before effort is written).
	rollout := filepath.Join(homeDir, ".codex", "sessions", "2026", "12", "27", "rollout-s1.jsonl")
	write(t, rollout, strings.Join([]string{
		`{"timestamp":"2026-12-27T19:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"/work"}}`,
		`{"timestamp":"2026-12-27T19:00:01Z","type":"turn_context","payload":{"cwd":"/work","model":"gpt-6.3-astra"}}`,
	}, "\n")+"\n")

	coreSrc := NewCoreSource(&stubCoreClient{}, CoreSourceOptions{Home: homeDir})
	coreSrc.SetStartedCodexLaunch("t1", CodexLaunchFromArgs([]string{"-c", "model_reasoning_effort=xhigh"}))

	s := &Service{
		DataDir: root,
		Runtime: &Runtime{CoreSource: coreSrc},
		Transcript: func(_ context.Context, pane string) (string, string, string, string, bool, error) {
			if pane == "hc:t1" {
				return rollout, "codex", "s1", "", true, nil
			}
			return "", "", "", "pane_not_found", true, nil
		},
	}
	reg := router.New("")
	s.Register(reg)

	// 1. Global default is "ultra", pane was launched with xhigh -> chat page reports xhigh.
	got := b83Get(t, reg, "/api/herdr/chat?pane=hc:t1")
	if !strings.Contains(got, `"effort":"xhigh"`) {
		t.Fatalf("want effort xhigh when global config is ultra, got: %s", got)
	}

	// 2. Changing global config.toml to "medium" does NOT change the task's effort.
	write(t, codexCfg, "model = \"gpt-6.3-astra\"\nmodel_reasoning_effort = \"medium\"\n")
	got = b83Get(t, reg, "/api/herdr/chat?pane=hc:t1")
	if !strings.Contains(got, `"effort":"xhigh"`) {
		t.Fatalf("want effort xhigh after global config changed to medium, got: %s", got)
	}

	// 3. Explicit mid-session switch in transcript wins over initial launch arg.
	write(t, rollout, strings.Join([]string{
		`{"timestamp":"2026-12-27T19:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"/work"}}`,
		`{"timestamp":"2026-12-27T19:00:01Z","type":"turn_context","payload":{"cwd":"/work","model":"gpt-6.3-astra"}}`,
		`{"timestamp":"2026-12-27T19:05:00Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"s1","thread_settings":{"model":"gpt-6.3-astra","cwd":"/work","reasoning_effort":"low"}}}`,
	}, "\n")+"\n")
	got = b83Get(t, reg, "/api/herdr/chat?pane=hc:t1")
	if !strings.Contains(got, `"effort":"low"`) {
		t.Fatalf("want mid-session switch effort low to win over launch xhigh, got: %s", got)
	}
}

func TestChatStreamUsesPaneCodexLaunchEffortAndSleepingArgs(t *testing.T) {
	homeDir := t.TempDir()
	sid := "0199a000-0000-7000-8000-000000000088"
	rollout := filepath.Join(homeDir, ".codex", "sessions", "2026", "12", "27", "rollout-2026-12-27T19-00-00-"+sid+".jsonl")
	write(t, rollout, strings.Join([]string{
		`{"timestamp":"2026-12-27T19:00:00Z","type":"session_meta","payload":{"id":"` + sid + `","cwd":"/work"}}`,
		`{"timestamp":"2026-12-27T19:00:01Z","type":"turn_context","payload":{"cwd":"/work","model":"gpt-6.3-astra"}}`,
	}, "\n")+"\n")

	g := newChatRig(t, homeDir, nil, jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"codex","agent_status":"idle","cwd":"/work","agent_session":{"agent":"codex","kind":"id","value":"`+sid+`"}}]}`))
	g.r.PaneProcess = func(paneID string) (*jsonx.Object, error) {
		return jobj(t, `{"foreground_process_group_id":77,"foreground_processes":[{"pid":77,"argv":["codex","-c","model_reasoning_effort=xhigh"],"cwd":"/work"}]}`), nil
	}

	c := g.open("w1:p1", "")
	g.want(`{"type":"tick","end":0}`)
	if c.Tick() != nil {
		t.Fatal("stream closed unexpectedly")
	}
	msgs := g.take()
	joined := strings.Join(msgs, "\n")
	if !strings.Contains(joined, `"type":"settings"`) || !strings.Contains(joined, `"effort":"xhigh"`) {
		t.Fatalf("expected chat stream settings with effort xhigh, got:\n%s", joined)
	}

	// Sleeping pane preserves launch effort from HerdrSleep args even without a live process.
	g.r.PaneProcess = nil
	g.r.Sleep.Add(jobj(t, `{"pane_id":"w1:p2","tab_id":"w1:t2","workspace_id":"w1","agent":"codex","agent_session":{"agent":"codex","kind":"id","value":"codex-2"},"args":["-m","gpt-6.3-astra","-c","model_reasoning_effort=xhigh"],"cwd":"/work","slept_at":1000}`))
	if got := g.r.PaneCodexLaunch("w1:p2"); got != (AgentCurrent{Model: "gpt-6.3-astra", Effort: "xhigh"}) {
		t.Fatalf("sleeping PaneCodexLaunch = %+v, want gpt-6.3-astra/xhigh", got)
	}
}

func TestWindowsCoreSourceReadsCodexLaunchUnderShell(t *testing.T) {
	now := 1_800_000_000_000.0
	const codex = `C:\Users\me\AppData\Local\Programs\codex\codex.exe`
	list := "500\t1\t1799999900000\tpwsh.exe -NoLogo\n" +
		"600\t500\t1799999900000\t" + codex + " -m gpt-6.3-astra -c model_reasoning_effort=xhigh\n"
	var queue []func()
	src := NewCoreSource(&ccNoClient{}, CoreSourceOptions{
		Home:    t.TempDir(),
		Windows: true,
		Now:     func() float64 { return now },
		Go:      func(f func()) { queue = append(queue, f) },
		Processes: func() (*Processes, error) {
			return ParseWindowsProcesses(list), nil
		},
	})
	pane := obj("address", "t1", "pid", 500.0,
		"argv", []any{"pwsh.exe", "-NoLogo"},
		"foreground", obj("pid", 500.0, "name", "pwsh.exe", "argv", []any{"pwsh.exe", "-NoLogo"}),
		"status", obj("app", "codex", "state", "working"))
	step := func() AgentCurrent {
		src.notePermissionModes([]*jsonx.Object{pane})
		for len(queue) > 0 {
			f := queue[0]
			queue = queue[1:]
			f()
		}
		return src.CodexLaunch("hc:t1")
	}

	// First pass triggers async process list; second pass reads child codex.exe argv.
	_ = step()
	now += 2_000
	if got := step(); got != (AgentCurrent{Model: "gpt-6.3-astra", Effort: "xhigh"}) {
		t.Fatalf("Windows CodexLaunch = %+v, want gpt-6.3-astra/xhigh", got)
	}
}

type stubCoreClient struct {
	call func(method string, params any) (any, error)
}

func (s *stubCoreClient) Call(method string, params any, _ time.Duration) (any, error) {
	if s.call != nil {
		return s.call(method, params)
	}
	return obj(), nil
}
