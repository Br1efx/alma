package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func agyFixtureScreen(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "desktop-native", "internal", "herdr", "testdata", "agy-screens", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func TestScreenShowsEmptyIdle(t *testing.T) {
	rule := strings.Repeat("─", 80)

	t.Run("agy real fixtures", func(t *testing.T) {
		for _, name := range []string{"startup-box.txt", "startup-ready.txt"} {
			if !ScreenShowsEmptyIdle("agy", agyFixtureScreen(t, name)) {
				t.Errorf("%s: want ScreenShowsEmptyIdle=true", name)
			}
		}
		for _, name := range []string{"idle-list.txt", "trust-folder.txt", "quota-limit.txt", "approval.txt", "subagent-approval.txt", "startup-shell.txt"} {
			if ScreenShowsEmptyIdle("agy", agyFixtureScreen(t, name)) {
				t.Errorf("%s: want ScreenShowsEmptyIdle=false", name)
			}
		}
	})

	t.Run("agy draft, paste, queue and short conversation", func(t *testing.T) {
		base := agyFixtureScreen(t, "startup-box.txt")
		withDraft := strings.Replace(base, "\n>\n", "\n> finish the refactor\n", 1)
		if withDraft == base {
			t.Fatal("draft fixture replacement did not match")
		}
		if ScreenShowsEmptyIdle("agy", withDraft) {
			t.Error("agy with unsent draft read as empty idle")
		}
		// CRLF line endings (Windows / ConPTY) must behave identically.
		if !ScreenShowsEmptyIdle("agy", strings.ReplaceAll(base, "\n", "\r\n")) {
			t.Error("agy CRLF empty screen: want true")
		}
		if ScreenShowsEmptyIdle("agy", strings.ReplaceAll(withDraft, "\n", "\r\n")) {
			t.Error("agy CRLF with draft: want false")
		}
		withPaste := strings.Replace(base, "\n>\n", "\n> [Pasted text #1 +12 lines]\n", 1)
		if withPaste == base {
			t.Fatal("paste fixture replacement did not match")
		}
		if ScreenShowsEmptyIdle("agy", withPaste) {
			t.Error("agy with pasted draft read as empty idle")
		}
		withQueue := strings.Join([]string{
			"      ▄▀▀▄        Antigravity CLI 1.5.30",
			"▸ queued prompt",
			rule, ">", rule,
			"Press up to edit queued messages",
		}, "\n")
		if ScreenShowsEmptyIdle("agy", withQueue) {
			t.Error("agy with queued prompt read as empty idle")
		}
		withTurn := strings.Join([]string{
			"      ▄▀▀▄        Antigravity CLI 1.5.30",
			"     ▀▀▀▀▀▀       Gemini 4 Neon (High)",
			strings.Repeat("─", 60),
			"> say hello",
			"● Hello!",
			rule,
			">",
			rule,
			"? for shortcuts",
		}, "\n")
		if ScreenShowsEmptyIdle("agy", withTurn) {
			t.Error("agy with conversation below banner read as empty idle")
		}
	})

	t.Run("claude empty vs draft vs conversation", func(t *testing.T) {
		boxed := strings.Join([]string{
			"❯ claude",
			"╭─── Claude Code v2.1.50 ────────────────────╮",
			"│  Welcome back!         │ Tips for getting  │",
			"│      ▐▛███▜▌           │ started           │",
			"│     ▝▜█████▛▘          │ Run /init         │",
			"│       ▘▘ ▝▝            │                   │",
			"│  Opus 4.6 · Claude Max │ ~/code/app        │",
			"╰────────────────────────────────────────────╯",
			rule,
			`❯ Try "fix typecheck errors"`,
			rule,
			"  ? for shortcuts",
		}, "\n")
		if !ScreenShowsEmptyIdle("claude", boxed) {
			t.Error("claude boxed welcome screen: want true")
		}
		compact := strings.Join([]string{
			" ▐▛███▜▌   Claude Code v2.1.50",
			"▝▜█████▛▘  Opus 4.6 · Claude Max",
			"  ▘▘ ▝▝    ~/code/app",
			rule,
			"❯ ",
			rule,
			"  ? for shortcuts",
		}, "\n")
		if !ScreenShowsEmptyIdle("claude", compact) {
			t.Error("claude compact mascot screen: want true")
		}
		blankAbove := strings.Join([]string{"", "", rule, "❯ ", rule, "  ? for shortcuts"}, "\n")
		if !ScreenShowsEmptyIdle("claude", blankAbove) {
			t.Error("claude blank above composer: want true")
		}
		withDraft := strings.Replace(compact, "❯ ", "❯ check the memory leak", 1)
		if ScreenShowsEmptyIdle("claude", withDraft) {
			t.Error("claude with draft: want false")
		}
		withPaste := strings.Replace(compact, "❯ ", "❯ [Pasted text #1 +5 lines]", 1)
		if ScreenShowsEmptyIdle("claude", withPaste) {
			t.Error("claude with pasted draft: want false")
		}
		withQueuedHint := strings.Replace(compact, "❯ ", "❯ Press up to edit queued messages", 1)
		if ScreenShowsEmptyIdle("claude", withQueuedHint) {
			t.Error("claude with queued messages hint: want false")
		}
		withTurnBelowBanner := strings.Join([]string{
			" ▐▛███▜▌   Claude Code v2.1.50",
			"▝▜█████▛▘  Opus 4.6 · Claude Max",
			"❯ explain sleep.go",
			"⏺ PickSleepable selects idle panes.",
			rule,
			"❯ ",
			rule,
			"  ? for shortcuts",
		}, "\n")
		if ScreenShowsEmptyIdle("claude", withTurnBelowBanner) {
			t.Error("claude with conversation below banner: want false")
		}
		// Lost session binding after a long reply whose ⏺ scrolled off-screen.
		scrolledReply := strings.Join([]string{
			"  return fmt.Errorf(\"failed: %w\", err)",
			"}",
			"",
			"Let me know if you want me to run the tests.",
			rule,
			"❯ ",
			rule,
			"  ? for shortcuts",
		}, "\n")
		if ScreenShowsEmptyIdle("claude", scrolledReply) {
			t.Error("claude with scrolled conversation tail (no banner): want false")
		}
		trustPrompt := "Do you trust the files in this folder?\n ❯ 1. Yes, proceed\n   2. No, exit\n Enter to confirm"
		if ScreenShowsEmptyIdle("claude", trustPrompt) {
			t.Error("claude trust dialog: want false")
		}
	})

	t.Run("codex empty vs draft vs conversation", func(t *testing.T) {
		fresh := strings.Join([]string{
			"OpenAI Codex (v0.172.0)",
			"model: gpt-5.4 · ~/work/app",
			"",
			"› Ask Codex to do anything",
			"",
			"  gpt-5.4 · 100% context left · ~/work/app",
		}, "\n")
		if !ScreenShowsEmptyIdle("codex", fresh) {
			t.Error("codex fresh screen: want true")
		}
		withDraft := strings.Replace(fresh, "› Ask Codex to do anything", "› fix auth.go", 1)
		if ScreenShowsEmptyIdle("codex", withDraft) {
			t.Error("codex with draft: want false")
		}
		withTurn := strings.Join([]string{
			"OpenAI Codex (v0.172.0)",
			"› fix the bug",
			"• Done.",
			"",
			"› ",
			"",
			"  gpt-5.4 · 95% left · ~/work/app",
		}, "\n")
		if ScreenShowsEmptyIdle("codex", withTurn) {
			t.Error("codex with conversation: want false")
		}
	})

	t.Run("pi empty vs draft vs conversation", func(t *testing.T) {
		fresh := strings.Join([]string{
			"New session started",
			rule,
			"",
			rule,
			"~/work/app",
		}, "\n")
		if !ScreenShowsEmptyIdle("pi", fresh) {
			t.Error("pi fresh screen: want true")
		}
		withDraft := strings.Join([]string{
			"New session started",
			rule,
			"half typed prompt",
			rule,
			"~/work/app",
		}, "\n")
		if ScreenShowsEmptyIdle("pi", withDraft) {
			t.Error("pi with draft: want false")
		}
		withHistory := strings.Join([]string{
			"Earlier reply line",
			rule,
			"",
			rule,
			"~/work/app",
		}, "\n")
		if ScreenShowsEmptyIdle("pi", withHistory) {
			t.Error("pi with history above composer: want false")
		}
	})

	t.Run("fail closed on empty, bare shell, sleeping, unsupported", func(t *testing.T) {
		if ScreenShowsEmptyIdle("claude", "") {
			t.Error("empty screen must fail closed")
		}
		if ScreenShowsEmptyIdle("claude", "me@mac proj % ") {
			t.Error("bare shell must fail closed")
		}
		if ScreenShowsEmptyIdle("claude", lzyleoScreen(80)) {
			t.Error("sleep notice screen must fail closed")
		}
		if ScreenShowsEmptyIdle("hermes", "anything") {
			t.Error("unsupported agent must fail closed")
		}
	})
}

func TestPickSleepableEmptyIdle(t *testing.T) {
	const now = 1_800_000_000_000.0
	const idleMS = 30 * 60_000.0

	snap := obj("panes", []any{
		// Empty idle pane (no agent_session): eligible when AllowEmpty confirms it.
		obj("pane_id", "p-empty", "tab_id", "t1", "agent", "claude", "agent_status", "idle"),
		// Normal bound-session pane: sleeps as before without calling AllowEmpty.
		obj("pane_id", "p-bound", "tab_id", "t2", "agent", "claude", "agent_status", "done",
			"agent_session", obj("agent", "claude", "kind", "id", "value", "sess-1")),
		// Lost-binding pane with conversation history: AllowEmpty returns false -> skipped.
		obj("pane_id", "p-lost-history", "tab_id", "t3", "agent", "agy", "agent_status", "idle"),
		// Lost-binding pane whose agent_status is "done": skipped before AllowEmpty.
		obj("pane_id", "p-lost-done", "tab_id", "t4", "agent", "agy", "agent_status", "done"),
		// Lost-binding pane with turn_title: skipped before AllowEmpty.
		obj("pane_id", "p-lost-titled", "tab_id", "t5", "agent", "claude", "agent_status", "idle", "turn_title", "Fix login"),
		// Empty idle pane with unsent draft: AllowEmpty returns false -> skipped.
		obj("pane_id", "p-draft", "tab_id", "t6", "agent", "claude", "agent_status", "idle"),
		// Fresh empty idle pane opened only 5 minutes ago -> skipped before AllowEmpty.
		obj("pane_id", "p-recent", "tab_id", "t7", "agent", "agy", "agent_status", "idle"),
	})

	last := map[string]float64{
		"p-empty":        now - 60*60_000,
		"p-bound":        now - 45*60_000,
		"p-lost-history": now - 90*60_000,
		"p-lost-done":    now - 90*60_000,
		"p-lost-titled":  now - 90*60_000,
		"p-draft":        now - 90*60_000,
		"p-recent":       now - 5*60_000,
	}

	// With AllowEmpty nil, original behavior is preserved: only p-bound is picked.
	nilPicks := PickSleepable(snap, SleepPolicy{
		IdleMS:   idleMS,
		Now:      now,
		PerSweep: 4,
		LastActive: func(p *jsonx.Object) (float64, bool) {
			at, ok := last[jsonx.ToString(p.Val("pane_id"))]
			return at, ok
		},
		Keep: func(*jsonx.Object) bool { return false },
	})
	if len(nilPicks) != 1 || nilPicks[0].Pane.Val("pane_id") != "p-bound" {
		t.Fatalf("with AllowEmpty=nil got %v, want [p-bound]", idsOfPicks(nilPicks))
	}

	// With AllowEmpty set, p-empty and p-bound are picked; lost-binding and draft panes are skipped.
	checked := map[string]bool{}
	picks := PickSleepable(snap, SleepPolicy{
		IdleMS:   idleMS,
		Now:      now,
		PerSweep: 4,
		LastActive: func(p *jsonx.Object) (float64, bool) {
			at, ok := last[jsonx.ToString(p.Val("pane_id"))]
			return at, ok
		},
		Keep: func(*jsonx.Object) bool { return false },
		AllowEmpty: func(p *jsonx.Object) bool {
			id := jsonx.ToString(p.Val("pane_id"))
			checked[id] = true
			return id == "p-empty"
		},
	})
	if len(picks) != 2 || picks[0].Pane.Val("pane_id") != "p-empty" || picks[1].Pane.Val("pane_id") != "p-bound" {
		t.Fatalf("got picks %v, want [p-empty p-bound]", idsOfPicks(picks))
	}
	for _, shouldNotCheck := range []string{"p-bound", "p-lost-done", "p-lost-titled", "p-recent"} {
		if checked[shouldNotCheck] {
			t.Errorf("AllowEmpty should not have been called for %s", shouldNotCheck)
		}
	}
}

func TestEmptyIdleSleepPersistWakeAndPtyRoom(t *testing.T) {
	dir := t.TempDir()
	sleepFile := filepath.Join(dir, "sleeping.json")
	clock := 1_800_000_000_000.0
	now := func() float64 { return clock }
	asleep := NewHerdrSleep(sleepFile, nil)
	asleep.Now = now

	rule := strings.Repeat("─", 80)
	screens := map[string]string{
		"p-empty": strings.Join([]string{
			" ▐▛███▜▌   Claude Code v2.1.50",
			"▝▜█████▛▘  Opus 4.6 · Claude Max",
			"  ▘▘ ▝▝    /code/app",
			rule, "❯ ", rule, "  ? for shortcuts",
		}, "\n"),
		"p-history": strings.Join([]string{
			"  Here is the summary of the changes we made earlier.",
			rule, "❯ ", rule, "  ? for shortcuts",
		}, "\n"),
		"p-draft": strings.Join([]string{
			" ▐▛███▜▌   Claude Code v2.1.50",
			"▝▜█████▛▘  Opus 4.6 · Claude Max",
			rule, "❯ refactor the parser", rule, "  ? for shortcuts",
		}, "\n"),
	}

	paneAlive := map[string]bool{
		"p-empty":   true,
		"p-bound":   true,
		"p-history": true,
		"p-draft":   true,
	}
	var startCalls []*jsonx.Object
	var prompts []*jsonx.Object

	snap := func() *jsonx.Object {
		mk := func(id, tab, agent, status string, sess *jsonx.Object) *jsonx.Object {
			p := obj("pane_id", id, "tab_id", tab, "workspace_id", "w1", "cwd", "/code/app", "foreground_cwd", "/code/app")
			if paneAlive[id] {
				p.Set("agent", agent)
				p.Set("agent_status", status)
				if sess != nil {
					p.Set("agent_session", sess)
				}
			}
			return p
		}
		return obj("workspaces", []any{obj("workspace_id", "w1", "label", "app")}, "panes", []any{
			mk("p-empty", "t1", "claude", "idle", nil),
			mk("p-bound", "t2", "claude", "done", obj("agent", "claude", "kind", "id", "value", "sess-bound")),
			mk("p-history", "t3", "claude", "idle", nil),
			mk("p-draft", "t4", "claude", "idle", nil),
		})
	}

	router := NewCallRouter(dir, func(method string, params any, _ time.Duration) (any, error) {
		p := objOf(params)
		id, _ := p.Val("pane_id").(string)
		switch method {
		case "pane.read":
			return obj("read", obj("text", screens[id])), nil
		case "pane.get":
			out := obj("pane_id", id, "cwd", "/code/app", "foreground_cwd", "/code/app")
			if paneAlive[id] {
				out.Set("agent", "claude")
				if id == "p-bound" {
					out.Set("agent_session", obj("agent", "claude", "kind", "id", "value", "sess-bound"))
				}
			}
			return obj("pane", out), nil
		case "pane.process_info":
			if !paneAlive[id] {
				return obj("process_info", obj("shell_pid", 10.0, "foreground_process_group_id", 10.0)), nil
			}
			return obj("process_info", obj(
				"shell_pid", 10.0,
				"foreground_process_group_id", 20.0,
				"foreground_processes", []any{obj("pid", 20.0, "argv", []any{"claude", "--model", "opus"}, "cwd", "/code/app")},
			)), nil
		case "pane.send_keys":
			paneAlive[id] = false
			return obj("ok", true), nil
		case "agent.start":
			startCalls = append(startCalls, p.Clone())
			paneAlive[id] = true
			return obj("ok", true), nil
		case "agent.prompt":
			prompts = append(prompts, p.Clone())
			return obj("ok", true), nil
		}
		return obj("ok", true), nil
	}, nil, func() (bool, bool) { return true, false }, snap, func() {})

	allowEmpty := func(id string, pane *jsonx.Object) bool {
		if !paneEligibleEmptyIdle(pane) {
			return false
		}
		return ScreenShowsEmptyIdle(resumableAgentOf(pane), screens[id])
	}

	calls := &SleepCalls{
		Router:     router,
		Asleep:     asleep,
		Now:        now,
		RandHex:    func() string { return "abcd1234" },
		Pause:      func(int) {},
		Logf:       func(string, ...any) {},
		Ps:         func() string { return "" },
		AllowEmpty: allowEmpty,
	}

	archived := []string{}
	sweep := &SleepSweep{
		Calls: calls,
		Prefs: func() SleepPrefs { return SleepPrefs{SleepEnabled: true, SleepMinutes: 30} },
		LastActive: func(p *jsonx.Object) (float64, bool) {
			return clock - 60*60_000, true
		},
		AllowEmpty: func(p *jsonx.Object) bool {
			return allowEmpty(jsonx.ToString(p.Val("pane_id")), p)
		},
		Archive: func(id string) error {
			archived = append(archived, id)
			return nil
		},
	}

	if n := sweep.Sweep(); n != 2 {
		t.Fatalf("Sweep slept %d panes, want 2 (p-empty and p-bound)", n)
	}
	if !asleep.Has("p-empty") || !asleep.Has("p-bound") {
		t.Fatalf("expected p-empty and p-bound asleep, got %v", asleep.List())
	}
	if asleep.Has("p-history") || asleep.Has("p-draft") {
		t.Fatalf("p-history or p-draft should stay awake, got %v", asleep.List())
	}
	if paneAlive["p-empty"] || paneAlive["p-bound"] {
		t.Fatal("slept panes should have quit their agent process")
	}
	if !paneAlive["p-history"] || !paneAlive["p-draft"] {
		t.Fatal("history and draft panes must remain alive")
	}

	// Direct SleepPane on lost-binding history or draft pane still fails with no_agent_session.
	for _, id := range []string{"p-history", "p-draft"} {
		err := calls.SleepPane(id)
		re, ok := asRPCError(err)
		if !ok || re.Code != "no_agent_session" {
			t.Fatalf("SleepPane(%s) = %v, want RPCError no_agent_session", id, err)
		}
	}

	// Overlay for empty sleeping pane reports sleeping=true, agent="claude", agent_session=nil.
	ov, woke := asleep.Overlay("p-empty", obj("pane_id", "p-empty"))
	if woke || ov == nil || ov.Val("sleeping") != true || ov.Val("agent") != "claude" || ov.Val("agent_session") != nil {
		t.Fatalf("empty sleeping overlay = %v (woke=%v)", jsonx.MarshalString(ov), woke)
	}

	// Reload from sleeping.json preserves the empty sleeping entry, while a
	// corrupt entry with empty session value and without empty=true is still dropped.
	raw, err := os.ReadFile(sleepFile)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	panesArr := asAnyList(objOf(parsed).Val("panes"))
	panesArr = append(panesArr, obj("pane_id", "p-corrupt", "agent", "claude", "agent_session", obj("value", ""), "asleep", true))
	objOf(parsed).Set("panes", panesArr)
	if err := os.WriteFile(sleepFile, jsonx.Marshal(parsed), 0o644); err != nil {
		t.Fatal(err)
	}
	reloaded := NewHerdrSleep(sleepFile, nil)
	if !reloaded.Has("p-empty") || !reloaded.Has("p-bound") {
		t.Fatalf("reloaded lost sleeping panes: %v", reloaded.List())
	}
	if reloaded.Has("p-corrupt") {
		t.Fatal("reloaded kept corrupt empty-value entry without empty=true")
	}

	// FreePtys skips empty sleeping panes (cannot archive without a session) and only archives p-bound.
	if freed := sweep.FreePtys(2, "test"); freed != 1 || len(archived) != 1 || archived[0] != "p-bound" {
		t.Fatalf("FreePtys freed=%d archived=%v, want 1 [p-bound]", freed, archived)
	}

	// Waking p-empty via agent.prompt starts a fresh agent with preserved flags and NO --resume.
	if _, err := calls.Call("agent.prompt", obj("target", "p-empty", "text", "hello"), 10*time.Second); err != nil {
		t.Fatalf("prompt sleeping empty pane: %v", err)
	}
	if asleep.Has("p-empty") {
		t.Fatal("p-empty should no longer be asleep after wake")
	}
	if len(startCalls) != 1 {
		t.Fatalf("agent.start calls = %d, want 1", len(startCalls))
	}
	gotArgs := stringsIn(startCalls[0].Val("args"))
	if strings.Join(gotArgs, " ") != "--model opus" {
		t.Fatalf("empty pane wake args = %v, want [--model opus] (no --resume)", gotArgs)
	}
	if len(prompts) != 1 || prompts[0].Val("text") != "hello" {
		t.Fatalf("prompts = %v, want hello", prompts)
	}

	// Waking p-bound still passes --resume sess-bound.
	if err := calls.WakePane("p-bound"); err != nil {
		t.Fatalf("WakePane(p-bound): %v", err)
	}
	if len(startCalls) != 2 {
		t.Fatalf("agent.start calls = %d, want 2", len(startCalls))
	}
	boundArgs := stringsIn(startCalls[1].Val("args"))
	if strings.Join(boundArgs, " ") != "--model opus --resume sess-bound" {
		t.Fatalf("bound pane wake args = %v, want [--model opus --resume sess-bound]", boundArgs)
	}
}

func TestRuntimeEmptyIdleSleepEndToEnd(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	conf := filepath.Join(home, ".claude")
	transcript := filepath.Join(conf, "projects", "-w", rtSession+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	const doneChat = `{"type":"user","uuid":"u1","timestamp":"2027-01-15T08:00:00.000Z","cwd":"/w","message":{"role":"user","content":"hi"}}
{"type":"assistant","uuid":"a1","timestamp":"2027-01-15T08:00:01.000Z","cwd":"/w","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"hello"}]}}
`
	if err := os.WriteFile(transcript, []byte(doneChat), 0o644); err != nil {
		t.Fatal(err)
	}
	now := 1_800_000_000_000.0
	oldTime := time.UnixMilli(int64(now) - 60*60_000)
	if err := os.Chtimes(transcript, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	agyEmpty := agyFixtureScreen(t, "startup-ready.txt")
	agyWithHistory := agyFixtureScreen(t, "idle-list.txt")
	agyWithDraft := strings.Replace(agyFixtureScreen(t, "startup-box.txt"), "\n>\n", "\n> draft prompt\n", 1)
	screens := map[string]string{
		"w1:p-empty":   agyEmpty,
		"w1:p-history": agyWithHistory,
		"w1:p-draft":   agyWithDraft,
	}
	alive := map[string]bool{
		"w1:p-empty":   true,
		"w1:p-bound":   true,
		"w1:p-history": true,
		"w1:p-draft":   true,
	}

	snap := jobj(t, `{"workspaces":[{"workspace_id":"w1","label":"w"}],"panes":[
		{"pane_id":"w1:p-empty","tab_id":"w1:t1","workspace_id":"w1","agent":"agy","agent_status":"idle","cwd":"/w"},
		{"pane_id":"w1:p-bound","tab_id":"w1:t2","workspace_id":"w1","agent":"claude","agent_status":"idle","cwd":"/w","agent_session":{"agent":"claude","kind":"id","value":"`+rtSession+`"}},
		{"pane_id":"w1:p-history","tab_id":"w1:t3","workspace_id":"w1","agent":"agy","agent_status":"idle","cwd":"/w"},
		{"pane_id":"w1:p-draft","tab_id":"w1:t4","workspace_id":"w1","agent":"agy","agent_status":"idle","cwd":"/w"}
	]}`)

	old := &rbOld{fakeBackend: snapsClient(snap)}
	old.answer = func(method string, params any) (any, error) {
		p := objOf(params)
		id, _ := p.Val("pane_id").(string)
		switch method {
		case "pane.read":
			return obj("read", obj("text", screens[id])), nil
		case "pane.get":
			out := obj("pane_id", id, "cwd", "/w", "foreground_cwd", "/w")
			if alive[id] {
				if id == "w1:p-bound" {
					out.Set("agent", "claude")
					out.Set("agent_session", obj("agent", "claude", "kind", "id", "value", rtSession))
				} else {
					out.Set("agent", "agy")
				}
			}
			return obj("pane", out), nil
		case "pane.process_info":
			if !alive[id] {
				return obj("process_info", obj("shell_pid", 10.0, "foreground_process_group_id", 10.0)), nil
			}
			argv := []any{"agy"}
			if id == "w1:p-bound" {
				argv = []any{"claude"}
			}
			return obj("process_info", obj(
				"shell_pid", 10.0,
				"foreground_process_group_id", 20.0,
				"foreground_processes", []any{obj("pid", 20.0, "argv", argv, "cwd", "/w")},
			)), nil
		case "pane.send_keys":
			alive[id] = false
			return obj("ok", true), nil
		}
		return obj("ok", true), nil
	}

	clock := newFakeClock()
	timers := &runtimeTimers{}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             old,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return now },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return []string{conf} },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Calls.Pause = func(int) {}
	r.Calls.Ps = func() string { return "" }
	r.Calls.Notice = nil
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2e9)
	r.Listener.Wait()

	// Right after first seeing the panes, empty pane is not idle long enough yet;
	// bound pane has an old transcript mtime so it sleeps immediately.
	if n := r.Sweeper.Sweep(); n != 1 {
		t.Fatalf("initial Sweep = %d, want 1 (only w1:p-bound)", n)
	}
	if !r.Sleep.Has("w1:p-bound") || r.Sleep.Has("w1:p-empty") {
		t.Fatalf("after initial sweep: bound=%v empty=%v", r.Sleep.Has("w1:p-bound"), r.Sleep.Has("w1:p-empty"))
	}

	// Advance clock past the 30-minute idle threshold: w1:p-empty sleeps,
	// while w1:p-history (lost binding with conversation) and w1:p-draft stay awake.
	now += 31 * 60_000
	if n := r.Sweeper.Sweep(); n != 1 {
		t.Fatalf("after 31m Sweep = %d, want 1 (only w1:p-empty)", n)
	}
	if !r.Sleep.Has("w1:p-empty") {
		t.Fatal("w1:p-empty should be asleep after 31m")
	}
	if r.Sleep.Has("w1:p-history") || r.Sleep.Has("w1:p-draft") {
		t.Fatalf("history/draft panes must not sleep: history=%v draft=%v", r.Sleep.Has("w1:p-history"), r.Sleep.Has("w1:p-draft"))
	}
}
