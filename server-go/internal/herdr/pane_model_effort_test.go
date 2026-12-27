package herdr

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestPaneExtrasModelAndEffortMemoized(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	const (
		claudeSessID = "aaaaaaaa-1111-4222-8333-444444444444"
		codexSessID  = "bbbbbbbb-1111-4222-8333-444444444444"
		agySessID    = "11111111-2222-4333-8444-555555555555"
		agyOrchID    = "22222222-2222-4333-8444-555555555555"
		sleepSessID  = "cccccccc-1111-4222-8333-444444444444"
	)
	claudeDir := filepath.Join(home, ".claude", "projects", "-w-proj")
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "27")
	agyDir := filepath.Join(home, ".gemini", "antigravity", "brain", agySessID, ".system_generated", "logs")
	agyOrchDir := filepath.Join(home, ".gemini", "antigravity", "brain", agyOrchID, ".system_generated", "logs")
	for _, d := range []string{claudeDir, codexDir, agyDir, agyOrchDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	claudeFile := filepath.Join(claudeDir, claudeSessID+".jsonl")
	writeFileWithTime := func(path, content string, ts time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.UnixMilli(1_700_000_000_000)
	writeFileWithTime(claudeFile,
		`{"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"hi"}]}}`+"\n"+
			`{"type":"user","message":{"content":"<local-command-stdout>Set effort level to high</local-command-stdout>"}}`+"\n",
		t0,
	)

	codexFile := filepath.Join(codexDir, "rollout-2026-12-27-"+codexSessID+".jsonl")
	writeFileWithTime(codexFile,
		`{"type":"session_meta","payload":{"id":"`+codexSessID+`","cwd":"/w/proj"}}`+"\n"+
			`{"type":"turn_context","payload":{"model":"gpt-6.3-astra","effort":"xhigh","cwd":"/w/proj"}}`+"\n",
		t0,
	)

	agyFile := filepath.Join(agyDir, "transcript.jsonl")
	writeFileWithTime(agyFile,
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-carbon-high","input_tokens":100}`+"\n",
		t0,
	)
	agyOrchFile := filepath.Join(agyOrchDir, "transcript.jsonl")
	writeFileWithTime(agyOrchFile,
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-pro-orchestrator-neon","input_tokens":100}`+"\n",
		t0,
	)

	// Sleeping pane without a transcript falls back to Sleep.Get(paneID) args.
	sleep := NewHerdrSleep("", nil)
	sleep.Add(obj(
		"pane_id", "p-sleep",
		"tab_id", "t-sleep",
		"workspace_id", "w1",
		"agent", "codex",
		"agent_session", obj("agent", "codex", "kind", "id", "value", sleepSessID),
		"args", []any{"-m", "gpt-5.5-codex", "-c", "model_reasoning_effort=medium"},
		"cwd", "/w/proj",
		"terminal_title", "Sleeper",
		"slept_at", float64(1_700_000_000_000),
		"asleep", true,
	))

	// Brand-new pane without a transcript falls back to LaunchOf (async) and AgentCurrent.
	claudeSettingsDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeSettingsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeSettingsDir, "settings.json"), []byte(`{"model":"sonnet","effortLevel":"medium"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var queue []func()
	redecorates := 0
	clock := 1_700_000_010_000.0
	src := NewPaneSources(PaneSourcesOptions{
		Home:         home,
		Getenv:       func(string) string { return "" },
		GOOS:         "linux",
		Sleep:        sleep,
		EnableHealth: true,
		Now:          func() float64 { return clock },
		Spawn:        func(f func()) { queue = append(queue, f) },
		After:        func(float64, func()) func() { return func() {} },
		Redecorate:   func() { redecorates++ },
		CallDirect: func(method string, params any, _ time.Duration) (any, error) {
			if method == "pane.process_info" && routeField(params, "pane_id") == "p-new" {
				return obj("process_info", obj(
					"foreground_process_group_id", float64(101),
					"foreground_processes", []any{
						obj("pid", float64(101), "argv", []any{"agy", "--model", "gemini-4-neon-xhigh"}, "cwd", "/w/proj"),
					},
				)), nil
			}
			return nil, nil
		},
	})

	readCounts := map[string]int{}
	src.Readers.modelReadHit = func(file string) {
		readCounts[file]++
	}

	claudePane := obj(
		"pane_id", "p-claude", "workspace_id", "w1", "tab_id", "t1", "cwd", "/w/proj",
		"agent", "claude", "agent_status", "idle",
		"agent_session", obj("agent", "claude", "kind", "id", "value", claudeSessID),
	)
	codexPane := obj(
		"pane_id", "p-codex", "workspace_id", "w1", "tab_id", "t2", "cwd", "/w/proj",
		"agent", "codex", "agent_status", "working",
		"agent_session", obj("agent", "codex", "kind", "id", "value", codexSessID),
	)
	agyPane := obj(
		"pane_id", "p-agy", "workspace_id", "w1", "tab_id", "t3", "cwd", "/w/proj",
		"agent", "agy", "agent_status", "idle",
		"agent_session", obj("agent", "agy", "kind", "id", "value", agySessID),
	)
	agyOrchPane := obj(
		"pane_id", "p-orch", "workspace_id", "w1", "tab_id", "t4", "cwd", "/w/proj",
		"agent", "agy", "agent_status", "idle",
		"agent_session", obj("agent", "agy", "kind", "id", "value", agyOrchID),
	)
	sleepPane := obj(
		"pane_id", "p-sleep", "workspace_id", "w1", "tab_id", "t-sleep", "cwd", "/w/proj",
	)
	newPane := obj(
		"pane_id", "p-new", "workspace_id", "w1", "tab_id", "t-new", "cwd", "/w/proj",
		"agent", "agy", "agent_status", "idle",
	)

	// 1. Transcript-backed panes populate agent_model and agent_effort.
	exClaude := src.Extras("p-claude", claudePane)
	if exClaude == nil || exClaude.Val("agent_model") != "claude-opus-5-5" || exClaude.Val("agent_effort") != "high" {
		t.Fatalf("claude extras = %v, want model=claude-opus-5-5 effort=high", exClaude)
	}
	exCodex := src.Extras("p-codex", codexPane)
	if exCodex == nil || exCodex.Val("agent_model") != "gpt-6.3-astra" || exCodex.Val("agent_effort") != "xhigh" {
		t.Fatalf("codex extras = %v, want model=gpt-6.3-astra effort=xhigh", exCodex)
	}
	exAgy := src.Extras("p-agy", agyPane)
	if exAgy == nil || exAgy.Val("agent_model") != "gemini-4-carbon" || exAgy.Val("agent_effort") != "high" {
		t.Fatalf("agy extras = %v, want model=gemini-4-carbon effort=high", exAgy)
	}
	exOrch := src.Extras("p-orch", agyOrchPane)
	if exOrch == nil || exOrch.Val("agent_model") != "gemini-pro-orchestrator-neon" || exOrch.Has("agent_effort") {
		t.Fatalf("agy orchestrator extras = %v, want model=gemini-pro-orchestrator-neon and no agent_effort", exOrch)
	}

	// 2. Sleeping pane falls back to Sleep args without transcript.
	exSleep := src.Extras("p-sleep", sleepPane)
	if exSleep == nil || exSleep.Val("agent_model") != "gpt-5.5-codex" || exSleep.Val("agent_effort") != "medium" {
		t.Fatalf("sleeping extras = %v, want model=gpt-5.5-codex effort=medium", exSleep)
	}

	// 3. Brand-new pane triggers async LaunchOf and redecorates with parsed model+effort.
	_ = src.Extras("p-new", newPane)
	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]
		fn()
	}
	if redecorates == 0 {
		t.Fatalf("expected LaunchOf probe to call Redecorate")
	}
	exNew := src.Extras("p-new", newPane)
	if exNew == nil || exNew.Val("agent_model") != "gemini-4-neon" || exNew.Val("agent_effort") != "xhigh" {
		t.Fatalf("new pane launch fallback extras = %v, want model=gemini-4-neon effort=xhigh", exNew)
	}

	// 4. Memoization: repeated Extras calls on unchanged (file, mtime, size) keep cached result
	//    with zero extra disk reads, and an appended change updates immediately.
	if readCounts[claudeFile] != 1 {
		t.Fatalf("initial claude reads = %d, want 1", readCounts[claudeFile])
	}
	for range 5 {
		exAgain := src.Extras("p-claude", claudePane)
		if exAgain == nil || exAgain.Val("agent_model") != "claude-opus-5-5" || exAgain.Val("agent_effort") != "high" {
			t.Fatalf("cached claude extras = %v", exAgain)
		}
	}
	if readCounts[claudeFile] != 1 {
		t.Fatalf("repeated unchanged poll re-read claude transcript: reads=%d, want 1", readCounts[claudeFile])
	}
	t1 := t0.Add(2 * time.Second)
	writeFileWithTime(claudeFile,
		`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"next"}]}}`+"\n"+
			`{"type":"user","message":{"content":"<local-command-stdout>Set effort level to low</local-command-stdout>"}}`+"\n",
		t1,
	)
	exClaude2 := src.Extras("p-claude", claudePane)
	if exClaude2 == nil || exClaude2.Val("agent_model") != "claude-sonnet-5-5" || exClaude2.Val("agent_effort") != "low" {
		t.Fatalf("updated claude extras = %v, want model=claude-sonnet-5-5 effort=low", exClaude2)
	}
	if readCounts[claudeFile] != 2 {
		t.Fatalf("claude reads after update = %d, want 2", readCounts[claudeFile])
	}

	// 4b. Brand-new pane with no transcript and no explicit launch flags falls back to AgentCurrent.
	defaultClaudePane := obj(
		"pane_id", "p-default", "workspace_id", "w1", "tab_id", "t-def", "cwd", "/w/proj",
		"agent", "claude", "agent_status", "idle",
	)
	exDefault := src.Extras("p-default", defaultClaudePane)
	if exDefault == nil || exDefault.Val("agent_model") != "sonnet" || exDefault.Val("agent_effort") != "medium" {
		t.Fatalf("AgentCurrent fallback extras = %v, want model=sonnet effort=medium", exDefault)
	}

	// 5. listWorkspaces / chatSummary.json exposes model and reasoning_effort for /api/herdr/workspaces.
	rawSnap := obj(
		"workspaces", []any{obj("workspace_id", "w1", "label", "alma", "folder", "/w/proj")},
		"tabs", []any{
			obj("tab_id", "t3", "workspace_id", "w1", "number", float64(1), "label", "Tab 1"),
			obj("tab_id", "t4", "workspace_id", "w1", "number", float64(2), "label", "Tab 2"),
		},
		"panes", []any{
			jsonx.Assign(agyPane, exAgy),
			jsonx.Assign(agyOrchPane, exOrch),
		},
	)
	snap, ok := parseSnap(rawSnap)
	if !ok {
		t.Fatalf("parseSnap failed")
	}
	wsList := listWorkspaces(snap)
	if len(wsList) != 1 || len(wsList[0].chats) != 2 {
		t.Fatalf("unexpected workspaces: %+v", wsList)
	}
	wsJSON := wsList[0].json(nil)
	chats := asList(wsJSON.Val("chats"))
	c0 := objOf(chats[0])
	c1 := objOf(chats[1])
	if c0.Val("model") != "gemini-4-carbon" || c0.Val("reasoning_effort") != "high" {
		t.Fatalf("chat 0 json = %s", jsonx.MarshalString(c0))
	}
	if c1.Val("model") != "gemini-pro-orchestrator-neon" || c1.Has("reasoning_effort") {
		t.Fatalf("chat 1 json = %s", jsonx.MarshalString(c1))
	}

	// 6. Pi transcript extraction, sleeping pane stat throttling, remote skip, and cache pruning.
	piDir := filepath.Join(home, ".pi", "agent", "sessions", "--w-proj--")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	piFile := filepath.Join(piDir, "2026-12-27_pi-sess-1.jsonl")
	writeFileWithTime(piFile,
		`{"type":"session","cwd":"/w/proj"}`+"\n"+
			`{"type":"model_change","modelId":"magpie/auto/gemini-4-neon"}`+"\n"+
			`{"type":"thinking_level_change","thinkingLevel":"xhigh"}`+"\n",
		t0,
	)
	piPane := obj(
		"pane_id", "p-pi", "workspace_id", "w1", "tab_id", "t-pi", "cwd", "/w/proj",
		"agent", "pi", "agent_status", "idle", "sleeping", true,
		"agent_session", obj("agent", "pi", "kind", "path", "value", piFile),
	)
	exPi := src.Extras("p-pi", piPane)
	if exPi == nil || exPi.Val("agent_model") != "magpie/auto/gemini-4-neon" || exPi.Val("agent_effort") != "xhigh" {
		t.Fatalf("pi sleeping extras = %v", exPi)
	}
	// While sleeping and within sleepingModelMS, even a modified file is not re-read on every 2s tick.
	writeFileWithTime(piFile,
		`{"type":"session","cwd":"/w/proj"}`+"\n"+
			`{"type":"model_change","modelId":"magpie/auto/claude-opus-5-5"}`+"\n"+
			`{"type":"thinking_level_change","thinkingLevel":"low"}`+"\n",
		t1,
	)
	clock += 2_000
	exPiThrottled := src.Extras("p-pi", piPane)
	if exPiThrottled == nil || exPiThrottled.Val("agent_model") != "magpie/auto/gemini-4-neon" || readCounts[piFile] != 1 {
		t.Fatalf("sleeping pane should throttle re-reads: extras=%v reads=%d", exPiThrottled, readCounts[piFile])
	}
	// Once woken, the updated file is read immediately.
	piPane.Set("sleeping", false)
	exPiWoken := src.Extras("p-pi", piPane)
	if exPiWoken == nil || exPiWoken.Val("agent_model") != "magpie/auto/claude-opus-5-5" || exPiWoken.Val("agent_effort") != "low" || readCounts[piFile] != 2 {
		t.Fatalf("woken pi pane did not refresh: extras=%v reads=%d", exPiWoken, readCounts[piFile])
	}

	// Snapshot prunes closed panes from modelSeen / launchSeen.
	src.Snapshot(obj("panes", []any{claudePane}))
	src.Readers.mu.Lock()
	_, hasClaude := src.Readers.modelSeen["p-claude"]
	_, hasPi := src.Readers.modelSeen["p-pi"]
	_, hasNew := src.Readers.launchSeen["p-new"]
	src.Readers.mu.Unlock()
	if !hasClaude || hasPi || hasNew {
		t.Fatalf("prune failed: hasClaude=%v hasPi=%v hasNew=%v", hasClaude, hasPi, hasNew)
	}
}
