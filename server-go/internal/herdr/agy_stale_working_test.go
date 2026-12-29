package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func agyScreenWithPanel(above, panel []string, footer string) string {
	rule := strings.Repeat("─", 56)
	lines := append([]string(nil), above...)
	lines = append(lines, rule, "> ", rule)
	if len(panel) > 0 {
		lines = append(lines, panel...)
		lines = append(lines, rule)
	}
	lines = append(lines, footer)
	return strings.Join(lines, "\n")
}

func TestAgyIdleScreen(t *testing.T) {
	cases := []struct {
		name       string
		screen     string
		idle       bool
		activeCron bool
		cronsKnown bool
	}{
		{
			name:       "stale background shell task at idle prompt",
			screen:     agyScreenWithPanel([]string{"● Done."}, []string{"  ● [17:30:03] bash ./dev-server.sh running"}, "? for shortcuts      auto · Gemini · high · 1 task(s) · /tasks"),
			idle:       true,
			activeCron: false,
			cronsKnown: true,
		},
		{
			name: "multiple stale background shell tasks",
			screen: agyScreenWithPanel(
				[]string{"● Finished."},
				[]string{"  ● [17:30:03] bash ./two.sh running", "  ● [17:29:06] npm run dev running"},
				"? for shortcuts      auto · Gemini · high · 2 task(s) · /tasks",
			),
			idle:       true,
			activeCron: false,
			cronsKnown: true,
		},
		{
			name: "framed idle prompt with stale background task",
			screen: strings.Join([]string{
				"│ ● Done. │",
				"────────────────────────────────────────",
				"> ",
				"────────────────────────────────────────",
				"│  ● [17:30:03] npm run dev running │",
				"────────────────────────────────────────",
				"│ ? for shortcuts      auto · 1 task(s) · /tasks │",
			}, "\n"),
			idle:       true,
			activeCron: false,
			cronsKnown: true,
		},
		{
			name:       "idle prompt with no background tasks",
			screen:     agyScreenWithPanel([]string{"● Done."}, nil, "? for shortcuts      auto · Gemini 4 Neon · high"),
			idle:       true,
			activeCron: false,
			cronsKnown: true,
		},
		{
			name:       "idle prompt with completed cron",
			screen:     agyScreenWithPanel([]string{"● Done."}, []string{"  ● [08:52:06] cron (every minute) completed"}, "? for shortcuts      auto · Gemini · low"),
			idle:       true,
			activeCron: false,
			cronsKnown: true,
		},
		{
			name:       "active cron job running",
			screen:     agyScreenWithPanel([]string{"● Scheduled."}, []string{"  ● [08:59:24] cron (daily at 10:00) running"}, "? for shortcuts      auto · Gemini · low · 1 task(s) · /tasks"),
			idle:       true,
			activeCron: true,
			cronsKnown: true,
		},
		{
			name: "active cron alongside shell task",
			screen: agyScreenWithPanel(
				[]string{"● Scheduled."},
				[]string{"  ● [08:51:36] cron (every 30 minutes) running", "  ● [08:53:00] npm test running"},
				"? for shortcuts      auto · Gemini · low · 2 task(s) · /tasks",
			),
			idle:       true,
			activeCron: true,
			cronsKnown: true,
		},
		{
			name: "overflow panel with visible running cron",
			screen: agyScreenWithPanel(
				[]string{"● Done."},
				[]string{"  ● [08:59:24] cron (daily at 10:00) running", "  ● [08:53:00] npm test running", "  ↓ 2 more"},
				"? for shortcuts      auto · Gemini · low · 4 task(s) · /tasks",
			),
			idle:       true,
			activeCron: true,
			cronsKnown: true,
		},
		{
			name: "overflow panel with only shell tasks visible needs transcript check",
			screen: agyScreenWithPanel(
				[]string{"● Done."},
				[]string{"  ● [08:51:36] npm run dev running", "  ● [08:53:00] sleep 600 running", "  ↓ 2 more"},
				"? for shortcuts      auto · Gemini · low · 4 task(s) · /tasks",
			),
			idle:       true,
			activeCron: false,
			cronsKnown: false,
		},
		{
			name: "cron text mentioned in conversation above box is ignored",
			screen: agyScreenWithPanel(
				[]string{"● Quoted log:", "  ● [08:59:24] cron (daily at 10:00) running"},
				[]string{"  ● [17:30:03] npm run dev running"},
				"? for shortcuts      auto · Gemini · high · 1 task(s) · /tasks",
			),
			idle:       true,
			activeCron: false,
			cronsKnown: true,
		},
		{
			name:       "actively working tool footer esc to cancel",
			screen:     agyScreenWithPanel([]string{"● Bash(sleep 40)", "", "⣽ Running command..."}, []string{"  ● [17:30:03] npm run dev running"}, "  esc to cancel      accept-edits · Gemini 4 Neon · 1 task(s) · /tasks"),
			idle:       false,
			activeCron: false,
			cronsKnown: false,
		},
		{
			name:       "queued message waiting footer",
			screen:     agyScreenWithPanel([]string{"▸ Next prompt"}, []string{"  ● [17:30:03] npm run dev running"}, "  Press up to edit queued messages     accept-edits · 1 task(s) · /tasks"),
			idle:       false,
			activeCron: false,
			cronsKnown: false,
		},
		{
			name: "subagent approval bar above input box",
			screen: agyScreenWithPanel(
				[]string{"┃ Requesting approval for subagent", "┃ ctrl+k approve · alt+j manage"},
				[]string{"  ● [17:30:03] npm run dev running"},
				"? for shortcuts      auto · Gemini · high · 1 task(s) · /tasks",
			),
			idle:       false,
			activeCron: false,
			cronsKnown: false,
		},
		{
			name:       "permission dialog without input box",
			screen:     "Run this command?\n> 1. Yes, run command\n  2. No, cancel\n\nesc to cancel",
			idle:       false,
			activeCron: false,
			cronsKnown: false,
		},
		{
			name:       "tasks overlay view",
			screen:     "  /tasks\n  Tasks\n  › task-1 bash ./dev-server.sh running",
			idle:       false,
			activeCron: false,
			cronsKnown: false,
		},
		{
			name:       "hc quoted idle prompt is blanked",
			screen:     "<hc>\n" + agyScreenWithPanel([]string{"● Done."}, nil, "? for shortcuts") + "\n</hc>",
			idle:       false,
			activeCron: false,
			cronsKnown: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idle, activeCron, cronsKnown := agyIdleScreen(tc.screen)
			if idle != tc.idle || activeCron != tc.activeCron || cronsKnown != tc.cronsKnown {
				t.Fatalf("agyIdleScreen() = (idle=%v, activeCron=%v, cronsKnown=%v), want (%v, %v, %v)",
					idle, activeCron, cronsKnown, tc.idle, tc.activeCron, tc.cronsKnown)
			}
		})
	}
}

func TestAgyStaleBackgroundTaskSettlesToDone(t *testing.T) {
	dir := t.TempDir()
	agyDir := filepath.Join(dir, "agydata")
	const sessID = "aaaa1111-1111-4111-8111-111111111111"
	const subID = "aaaa2222-2222-4222-8222-222222222222"
	trFile := filepath.Join(agyDir, "brain", sessID, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(trFile), 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	clock := float64(now.UnixMilli())
	ts := func(delta time.Duration) string { return now.Add(delta).Format(time.RFC3339Nano) }
	writeTr := func(lines []string, mt time.Time) {
		t.Helper()
		if err := os.WriteFile(trFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(trFile, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	screen := agyScreenWithPanel(
		[]string{"● Done. Server started in background."},
		[]string{"  ● [08:00:01] npm run dev running"},
		"? for shortcuts      auto · Gemini 4 Neon · high · 1 task(s) · /tasks",
	)
	reads := 0
	redecorates := 0
	readers := &PaneReaders{
		Home: dir,
		Getenv: func(k string) string {
			if k == "ANTIGRAVITY_APP_DATA_DIR" {
				return agyDir
			}
			return ""
		},
		Now:   func() float64 { return clock },
		Spawn: func(f func()) { f() },
		After: func(float64, func()) {},
		Redecorate: func() {
			redecorates++
		},
		Call: func(method string, params any, _ time.Duration) (any, error) {
			if method != "pane.read" {
				t.Errorf("unexpected method %s", method)
			}
			reads++
			return obj("read", obj("text", screen)), nil
		},
	}
	extras := &PaneExtras{
		Asleep:           NewHerdrSleep("", nil),
		AgyTurnOf:        readers.AgyTurnOf,
		AgyBoxOnScreen:   readers.AgyBoxOnScreen,
		AgyIdleOnScreen:  readers.AgyIdleOnScreen,
		SubagentsRunning: readers.SubagentsRunning,
	}
	makePane := func(id, status string) *jsonx.Object {
		return obj(
			"pane_id", id,
			"tab_id", "t1",
			"workspace_id", "w1",
			"agent", "agy",
			"agent_status", status,
			"agent_session", obj("agent", "agy", "kind", "id", "value", sessID),
		)
	}

	// 1. Active tool execution: AgyTurn is working (ToolPending) -> must stay working and not read screen.
	writeTr([]string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"` + ts(-10*time.Second) + `","content":"start server"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts(-8*time.Second) + `","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"npm run dev\""}}]}`,
	}, now.Add(-8*time.Second))
	if out := extras.Extras("hc:t1", makePane("hc:t1", "working")); out != nil && out.Val("agent_status") != nil {
		t.Fatalf("pending tool call should stay working, got %s", jsonx.MarshalString(out))
	}
	if reads != 0 {
		t.Fatalf("expected 0 screen reads while tool is pending, got %d", reads)
	}

	// 2. Backgrounded command returned GENERIC, model still thinking -> stays working.
	writeTr([]string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"` + ts(-10*time.Second) + `","content":"start server"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts(-8*time.Second) + `","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"npm run dev\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"RUNNING","created_at":"` + ts(-6*time.Second) + `","content":"Tool is running as a background task with task id: ` + sessID + `/task-1"}`,
	}, now.Add(-6*time.Second))
	if out := extras.Extras("hc:t1", makePane("hc:t1", "working")); out != nil && out.Val("agent_status") != nil {
		t.Fatalf("model thinking after tool result should stay working, got %s", jsonx.MarshalString(out))
	}
	if reads != 0 {
		t.Fatalf("expected 0 screen reads while model is thinking, got %d", reads)
	}

	// 3. Model completes turn (PLANNER_RESPONSE with no tool calls) while stale bg shell task stays on screen.
	//    Verify HubState.Apply emits a working -> done transition once screen confirms idle prompt.
	hub := &HubState{PaneExtras: extras.Extras}
	rawSnap := obj("panes", []any{makePane("hc:t1", "working")})
	hub.Apply(rawSnap, clock) // prime initial working state

	writeTr([]string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"` + ts(-10*time.Second) + `","content":"start server"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts(-8*time.Second) + `","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"npm run dev\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"RUNNING","created_at":"` + ts(-6*time.Second) + `","content":"Tool is running as a background task with task id: ` + sessID + `/task-1"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"` + ts(-4*time.Second) + `","content":"Done. Server started in background."}`,
	}, now.Add(-4*time.Second))

	// First Apply kicks off async screen read (synchronous in test via Spawn) and calls Redecorate.
	_, _, _ = hub.Apply(rawSnap, clock)
	if reads != 1 || redecorates != 1 {
		t.Fatalf("expected 1 screen read and 1 redecorate, got reads=%d redecorates=%d", reads, redecorates)
	}
	snap, _, changes := hub.Apply(rawSnap, clock)
	if st := objOf(asAnyList(snap.Val("panes"))[0]).Val("agent_status"); st != "done" {
		t.Fatalf("expected stale working agy pane to converge to done, got %v", st)
	}
	if len(changes) != 1 || changes[0].Val("from") != "working" || changes[0].Val("to") != "done" {
		t.Fatalf("expected working -> done status change, got %s", jsonx.MarshalString(changes))
	}

	// 4. Next turn starts (USER_INPUT written): immediately clears cached screen idle state and flips back to working.
	writeTr([]string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"` + ts(-10*time.Second) + `","content":"start server"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts(-8*time.Second) + `","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"npm run dev\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"RUNNING","created_at":"` + ts(-6*time.Second) + `","content":"Tool is running as a background task with task id: ` + sessID + `/task-1"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"` + ts(-4*time.Second) + `","content":"Done. Server started in background."}`,
		`{"step_index":4,"type":"USER_INPUT","created_at":"` + ts(-2*time.Second) + `","content":"now check logs"}`,
	}, now.Add(-2*time.Second))
	snap, _, changes = hub.Apply(rawSnap, clock)
	if st := objOf(asAnyList(snap.Val("panes"))[0]).Val("agent_status"); st != "working" {
		t.Fatalf("expected new turn to return to working, got %v", st)
	}
	if len(changes) != 1 || changes[0].Val("from") != "done" || changes[0].Val("to") != "working" {
		t.Fatalf("expected done -> working status change, got %s", jsonx.MarshalString(changes))
	}

	// 5. Next turn completes with an active cron job on screen -> must stay working (no stale cache leak).
	screen = agyScreenWithPanel(
		[]string{"● Scheduled cron."},
		[]string{"  ● [08:00:10] cron (*/5 * * * *) running"},
		"? for shortcuts      auto · Gemini 4 Neon · high · 1 task(s) · /tasks",
	)
	writeTr([]string{
		`{"step_index":4,"type":"USER_INPUT","created_at":"` + ts(-2*time.Second) + `","content":"schedule check"}`,
		`{"step_index":5,"type":"PLANNER_RESPONSE","created_at":"` + ts(-1*time.Second) + `","content":"Scheduled."}`,
	}, now.Add(-1*time.Second))
	clock += 3_000
	_, _, _ = hub.Apply(rawSnap, clock)
	snap, _, _ = hub.Apply(rawSnap, clock)
	if st := objOf(asAnyList(snap.Val("panes"))[0]).Val("agent_status"); st != "working" {
		t.Fatalf("active cron on screen must stay working, got %v", st)
	}

	// 6. Task panel overflow ("4 task(s)" with only shell rows visible):
	//    a) with an active cron in transcript -> stays working;
	//    b) with no active cron in transcript -> converges to done.
	screen = agyScreenWithPanel(
		[]string{"● Done."},
		[]string{"  ● [08:00:01] npm run dev running", "  ● [08:00:02] sleep 600 running", "  ↓ 2 more"},
		"? for shortcuts      auto · Gemini 4 Neon · high · 4 task(s) · /tasks",
	)
	writeTr([]string{
		`{"step_index":0,"type":"GENERIC","status":"RUNNING","created_at":"` + ts(-30*time.Second) + `","content":"Created At: ` + ts(-30*time.Second) + `\nTool is running as a background task with task id: ` + sessID + `/task-9\nTask Description: Cron: */15 * * * *, Prompt: check CI\nTask logs are available at: /tmp/t.log"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts(0) + `","content":"All set."}`,
	}, now)
	clock += 3_000
	_, _, _ = hub.Apply(rawSnap, clock)
	snap, _, _ = hub.Apply(rawSnap, clock)
	if st := objOf(asAnyList(snap.Val("panes"))[0]).Val("agent_status"); st != "working" {
		t.Fatalf("overflow panel with active transcript cron must stay working, got %v", st)
	}

	// Cancel that cron by appending to transcript -> overflow panel now has 0 active crons -> settles to done.
	writeTr([]string{
		`{"step_index":0,"type":"GENERIC","status":"RUNNING","created_at":"` + ts(-30*time.Second) + `","content":"Created At: ` + ts(-30*time.Second) + `\nTool is running as a background task with task id: ` + sessID + `/task-9\nTask Description: Cron: */15 * * * *, Prompt: check CI\nTask logs are available at: /tmp/t.log"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts(0) + `","content":"All set."}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"` + ts(1*time.Second) + `","content":"Task \"` + sessID + `/task-9\" cancelled."}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"` + ts(2*time.Second) + `","content":"Cron cancelled."}`,
	}, now.Add(2*time.Second))
	clock += 3_000
	_, _, _ = hub.Apply(rawSnap, clock)
	snap, _, _ = hub.Apply(rawSnap, clock)
	if st := objOf(asAnyList(snap.Val("panes"))[0]).Val("agent_status"); st != "done" {
		t.Fatalf("overflow panel with no active transcript cron should settle to done, got %v", st)
	}

	// 7. Active background subagent with AgyTurn == done and idle prompt -> SubagentsRunning keeps working.
	screen = agyScreenWithPanel(
		[]string{"● Waiting on subagent."},
		[]string{"  ● [08:00:01] npm run dev running"},
		"? for shortcuts      auto · Gemini 4 Neon · high · 1 task(s) · /tasks",
	)
	writeTr([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts(3*time.Second) + `","tool_calls":[{"name":"invoke_subagent","args":{"Role":"Worker"}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"` + ts(4*time.Second) + `","content":"{\"conversationId\":\"` + subID + `\"}"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"` + ts(5*time.Second) + `","content":"Waiting."}`,
	}, now.Add(5*time.Second))
	clock += 3_000
	_, _, _ = hub.Apply(rawSnap, clock)
	snap, _, _ = hub.Apply(rawSnap, clock)
	if st := objOf(asAnyList(snap.Val("panes"))[0]).Val("agent_status"); st != "working" {
		t.Fatalf("active agy subagent must keep pane working even at idle prompt, got %v", st)
	}

	// Subagent finishes -> pane settles back to done.
	subFile := filepath.Join(agyDir, "brain", subID, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(subFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subFile, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"`+ts(6*time.Second)+`","content":"Finished."}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clock += 3_000
	_, _, _ = hub.Apply(rawSnap, clock)
	snap, _, _ = hub.Apply(rawSnap, clock)
	if st := objOf(asAnyList(snap.Val("panes"))[0]).Val("agent_status"); st != "done" {
		t.Fatalf("pane should settle to done once subagent finishes, got %v", st)
	}
}

func TestPaneSourcesWiresAgyIdleOnScreen(t *testing.T) {
	dir := t.TempDir()
	agyDir := filepath.Join(dir, "agydata")
	const sessID = "bbbb1111-1111-4111-8111-111111111111"
	trFile := filepath.Join(agyDir, "brain", sessID, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(trFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trFile, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","content":"All done."}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	screen := agyScreenWithPanel(
		[]string{"● All done."},
		[]string{"  ● [10:12:34] python -m http.server running"},
		"? for shortcuts      auto · Gemini 4 Neon · high · 1 task(s) · /tasks",
	)
	clock := float64(time.Date(2026, 12, 29, 10, 15, 0, 0, time.UTC).UnixMilli())
	src := NewPaneSources(PaneSourcesOptions{
		Sleep: NewHerdrSleep("", nil),
		Home:  dir,
		Getenv: func(k string) string {
			if k == "ANTIGRAVITY_APP_DATA_DIR" {
				return agyDir
			}
			return ""
		},
		Now:   func() float64 { return clock },
		Spawn: func(f func()) { f() },
		After: func(float64, func()) func() { return func() {} },
		Call: func(method string, _ any, _ time.Duration) (any, error) {
			if method == "pane.read" {
				return obj("read", obj("text", screen)), nil
			}
			return nil, nil
		},
	})
	pane := obj(
		"pane_id", "hc:agy-bg",
		"agent", "agy",
		"agent_status", "working",
		"agent_session", obj("agent", "agy", "kind", "id", "value", sessID),
	)
	_ = src.Extras("hc:agy-bg", pane)
	got := src.Extras("hc:agy-bg", pane)
	if got == nil || got.Val("agent_status") != "done" {
		t.Fatalf("expected PaneSources.Extras to converge stale working agy pane to done, got %v", got)
	}
}
