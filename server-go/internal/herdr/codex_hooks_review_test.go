package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	codexHooksReducedScreen = "Hooks\n1 hook needs review\nPreToolUse   active 0   review 1\n"
	codexHooksFooterScreen  = "Hooks\n2 hooks need review\n› PreToolUse   active 0   review 1\n  SessionStart active 0   review 1\n\n  ↑/↓ navigate · enter inspect · esc close\n"
	codexHooksBoxedScreen   = "╭──────────────────────────────────────╮\n│ Hooks                                │\n│ 1 hook needs review                  │\n│ › PreToolUse   active 0   review 1   │\n│                                      │\n│ Press enter to review · esc to close │\n╰──────────────────────────────────────╯\n"
	codexNumberedApproval   = "Would you like to run the following command?\n› 1. Yes, proceed\n  2. No, and tell Codex what to do differently\n\n  Press enter to confirm or esc to cancel\n"
	codexPlainComposer      = "› \n\n  gpt-5.4 · 100% left\n"
)

func TestCodexHooksReviewMatcher(t *testing.T) {
	positives := []struct {
		name   string
		screen string
	}{
		{"reduced", codexHooksReducedScreen},
		{"with interactive footer", codexHooksFooterScreen},
		{"boxed with footer", codexHooksBoxedScreen},
	}
	for _, tc := range positives {
		t.Run("match/"+tc.name, func(t *testing.T) {
			if !CodexHooksReview(tc.screen) {
				t.Fatalf("CodexHooksReview(%q) = false, want true", tc.name)
			}
			if !WaitsOnPerson(tc.screen) {
				t.Fatalf("WaitsOnPerson(%q) = false, want true", tc.name)
			}
			// Manual review only: must not expose automatic answer, trust action, or selectable permission choices.
			if p := ParsePermissionPrompt(tc.screen); p != nil {
				t.Fatalf("ParsePermissionPrompt(%q) = %+v, want nil", tc.name, p)
			}
			if c := ReadChoice(tc.screen); c != nil {
				t.Fatalf("ReadChoice(%q) = %+v, want nil", tc.name, c)
			}
			if q := trustPrompt(tc.screen); q != "" {
				t.Fatalf("trustPrompt(%q) = %q, want empty", tc.name, q)
			}
			if GoalPromptOpen(tc.screen) {
				t.Fatalf("GoalPromptOpen(%q) = true, want false", tc.name)
			}
			if LimitMenuOpen(tc.screen) {
				t.Fatalf("LimitMenuOpen(%q) = true, want false", tc.name)
			}
		})
	}

	negatives := []struct {
		name   string
		screen string
	}{
		{
			"inline quoted prose",
			"• The terminal showed: Hooks / 1 hook needs review / PreToolUse active 0 review 1\n› \n",
		},
		{
			"prose line immediately above Hooks",
			"• Output from the other pane:\n  Hooks\n  1 hook needs review\n  PreToolUse   active 0   review 1\n",
		},
		{
			"markdown blockquote",
			"> Hooks\n> 1 hook needs review\n> PreToolUse   active 0   review 1\n",
		},
		{
			"markdown fenced code block",
			"```text\nHooks\n1 hook needs review\nPreToolUse   active 0   review 1\n```\n",
		},
		{
			"hc note quoting another pane",
			"<hc from=\"t2\">\nHooks\n1 hook needs review\nPreToolUse   active 0   review 1\n</hc>\n",
		},
		{
			"passive overview zero review",
			"Hooks\n0 hooks need review\nPreToolUse   active 1   review 0\n",
		},
		{
			"passive overview active only",
			"Hooks\n1 hook active\nPreToolUse   active 1   review 0\n",
		},
		{
			"scrollback above plain composer",
			codexHooksReducedScreen + "\n• Ready to continue.\n" + codexPlainComposer,
		},
		{
			"scrollback above assistant output",
			codexHooksReducedScreen + "\n• Continuing with the requested edits.\nUpdated corestatus.go.\n",
		},
		{
			"running turn with esc to interrupt",
			codexHooksReducedScreen + "\n  Working… (esc to interrupt)\n",
		},
		{
			"plain composer",
			codexPlainComposer,
		},
		{
			"numbered approval is not hooks review",
			codexNumberedApproval,
		},
	}
	for _, tc := range negatives {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			if CodexHooksReview(tc.screen) {
				t.Fatalf("CodexHooksReview(%q) = true, want false", tc.name)
			}
		})
	}
}

func codexHooksTerm(pid float64, status *jsonx.Object) *jsonx.Object {
	t := obj(
		"address", "t1",
		"cwd", "/w/c",
		"foreground", obj("pid", pid, "name", "codex", "argv", []any{"codex"}, "cwd", "/w/c"),
	)
	if status != nil {
		t.Set("status", status)
	}
	return t
}

func cstReadCount(step *jsonx.Object) int {
	if ss, ok := step.Val("reads").([]string); ok {
		return len(ss)
	}
	return len(asList(step.Val("reads")))
}

func TestCodexHooksReviewCoreStatusMatrix(t *testing.T) {
	runTwoSteps := func(screen string, reportedState string) (step0Reads int, step1Reads int, step1Status *jsonx.Object, step1MS any) {
		mkStatus := func() *jsonx.Object {
			if reportedState == "" {
				return obj("app", "codex")
			}
			return obj("app", "codex", "state", reportedState)
		}
		c := obj(
			"steps", []any{
				obj("now", 1000000000000.0, "screens", obj("t1", screen), "terminals", []any{codexHooksTerm(200, mkStatus())}),
				obj("now", 1000000003000.0, "screens", obj("t1", screen), "terminals", []any{codexHooksTerm(200, mkStatus())}),
			},
		)
		out := asList(cstRun(t, t.TempDir(), c))
		s0 := out[0].(*jsonx.Object)
		s1 := out[1].(*jsonx.Object)
		t1 := asList(s1.Val("terminals"))[0].(*jsonx.Object)
		return cstReadCount(s0), cstReadCount(s1), objOf(t1.Val("status")), t1.Val("status_ms")
	}

	t.Run("hook review reduced + reported done -> blocked review", func(t *testing.T) {
		r0, _, st, ms := runTwoSteps(codexHooksReducedScreen, "done")
		if r0 != 1 {
			t.Fatalf("first screen reads = %d, want 1", r0)
		}
		if st == nil || st.Val("state") != "blocked" || st.Val("kind") != "review" || st.Val("screen") != true {
			t.Fatalf("second snapshot status = %s, want blocked/review/screen=true", jsonx.MarshalString(st))
		}
		if ms != 1000000003000.0 {
			t.Fatalf("status_ms = %v, want 1000000003000", ms)
		}
		// Verify CoreSnapshot maps kind=review to blocked_kind=review (distinct from approve/ask).
		term := codexHooksTerm(200, st)
		layout := obj("spaces", []any{obj("id", "s1", "folder", "/w/c", "tabs", []any{obj("id", "tab1", "root", obj("content", obj("terminal", "t1")))})})
		snap := CoreSnapshot([]any{term}, layout, nil, "/home/u", nil, nil)
		pane := snap.Panes[0].(*jsonx.Object)
		if pane.Val("agent_status") != "blocked" || pane.Val("blocked_kind") != "review" || pane.Val("screen_ask") != true {
			t.Fatalf("snapshot pane = %s, want blocked/review/screen_ask=true", jsonx.MarshalString(pane))
		}
	})

	t.Run("hook review with sanitized footer + reported done -> blocked review", func(t *testing.T) {
		r0, _, st, _ := runTwoSteps(codexHooksFooterScreen, "done")
		if r0 != 1 {
			t.Fatalf("first screen reads = %d, want 1", r0)
		}
		if st == nil || st.Val("state") != "blocked" || st.Val("kind") != "review" || st.Val("screen") != true {
			t.Fatalf("second snapshot status = %s, want blocked/review/screen=true", jsonx.MarshalString(st))
		}
	})

	t.Run("hook review + state absent -> blocked review", func(t *testing.T) {
		r0, _, st, _ := runTwoSteps(codexHooksReducedScreen, "")
		if r0 != 1 {
			t.Fatalf("first screen reads = %d, want 1", r0)
		}
		if st == nil || st.Val("state") != "blocked" || st.Val("kind") != "review" || st.Val("screen") != true {
			t.Fatalf("second snapshot status = %s, want blocked/review/screen=true", jsonx.MarshalString(st))
		}
	})

	t.Run("numbered approval + state absent -> blocked approve", func(t *testing.T) {
		r0, _, st, _ := runTwoSteps(codexNumberedApproval, "")
		if r0 != 1 {
			t.Fatalf("first screen reads = %d, want 1", r0)
		}
		if st == nil || st.Val("state") != "blocked" || st.Val("kind") != nil {
			t.Fatalf("second snapshot status = %s, want blocked without review kind", jsonx.MarshalString(st))
		}
	})

	t.Run("numbered approval + reported done -> stays done", func(t *testing.T) {
		_, r1, st, _ := runTwoSteps(codexNumberedApproval, "done")
		if st == nil || st.Val("state") != "done" {
			t.Fatalf("second snapshot status = %s, want done", jsonx.MarshalString(st))
		}
		if r1 != 0 {
			t.Fatalf("second snapshot reads = %d, want 0 (bounded)", r1)
		}
	})

	t.Run("plain composer + reported done -> stays done and stops polling", func(t *testing.T) {
		r0, r1, st, _ := runTwoSteps(codexPlainComposer, "done")
		if r0 != 1 {
			t.Fatalf("first screen reads = %d, want 1", r0)
		}
		if r1 != 0 {
			t.Fatalf("second screen reads = %d, want 0 (must not keep polling idle pane)", r1)
		}
		if st == nil || st.Val("state") != "done" {
			t.Fatalf("second snapshot status = %s, want done", jsonx.MarshalString(st))
		}
	})

	t.Run("quoted hooks words + reported done -> stays done and stops polling", func(t *testing.T) {
		quoted := "• Quoted output:\n  Hooks\n  1 hook needs review\n  PreToolUse   active 0   review 1\n" + codexPlainComposer
		r0, r1, st, _ := runTwoSteps(quoted, "done")
		if r0 != 1 || r1 != 0 {
			t.Fatalf("reads = (%d, %d), want (1, 0)", r0, r1)
		}
		if st == nil || st.Val("state") != "done" {
			t.Fatalf("second snapshot status = %s, want done", jsonx.MarshalString(st))
		}
	})

	t.Run("hook review + reported blocked -> stays blocked with 0 reads", func(t *testing.T) {
		r0, r1, st, _ := runTwoSteps(codexHooksReducedScreen, "blocked")
		if r0 != 0 || r1 != 0 {
			t.Fatalf("reads = (%d, %d), want (0, 0)", r0, r1)
		}
		if st == nil || st.Val("state") != "blocked" {
			t.Fatalf("second snapshot status = %s, want blocked", jsonx.MarshalString(st))
		}
	})
}

func TestCodexHooksReviewDismissalOneTransitionAndNoSyntheticCompletion(t *testing.T) {
	c := obj(
		"steps", []any{
			// Step 0: startup with Hooks review screen while hc reports done -> triggers 1 read.
			obj("now", 1000000000000.0, "screens", obj("t1", codexHooksFooterScreen), "terminals", []any{codexHooksTerm(200, obj("app", "codex", "state", "done"))}),
			// Step 1: blocked/review transition recorded at status_ms = 1000000003000.
			obj("now", 1000000003000.0, "screens", obj("t1", codexHooksFooterScreen), "terminals", []any{codexHooksTerm(200, obj("app", "codex", "state", "done"))}),
			// Step 2: still open -> remains blocked with identical status_ms (single transition); user dismisses to plain composer on this read.
			obj("now", 1000000006000.0, "screens", obj("t1", codexPlainComposer), "terminals", []any{codexHooksTerm(200, obj("app", "codex", "state", "done"))}),
			// Step 3: explicitly dismissed with hc still reporting stale done -> downgraded to idle (no synthetic done!), 0 reads.
			obj("now", 1000000009000.0, "screens", obj("t1", codexPlainComposer), "terminals", []any{codexHooksTerm(200, obj("app", "codex", "state", "done"))}),
			// Step 4: stays idle with 0 reads.
			obj("now", 1000000012000.0, "screens", obj("t1", codexPlainComposer), "terminals", []any{codexHooksTerm(200, obj("app", "codex", "state", "done"))}),
			// Step 5: a real turn starts.
			obj("now", 1000000015000.0, "terminals", []any{codexHooksTerm(200, obj("app", "codex", "state", "working"))}),
			// Step 6: the real turn finishes -> done is reported normally again.
			obj("now", 1000000018000.0, "screens", obj("t1", codexPlainComposer), "terminals", []any{codexHooksTerm(200, obj("app", "codex", "state", "done"))}),
		},
	)
	out := asList(cstRun(t, t.TempDir(), c))
	stepStatus := func(i int) (*jsonx.Object, any, int) {
		s := out[i].(*jsonx.Object)
		t1 := asList(s.Val("terminals"))[0].(*jsonx.Object)
		return objOf(t1.Val("status")), t1.Val("status_ms"), cstReadCount(s)
	}

	st1, ms1, _ := stepStatus(1)
	if st1.Val("state") != "blocked" || st1.Val("kind") != "review" {
		t.Fatalf("step 1 status = %s, want blocked/review", jsonx.MarshalString(st1))
	}
	st2, ms2, _ := stepStatus(2)
	if st2.Val("state") != "blocked" || st2.Val("kind") != "review" || ms2 != ms1 {
		t.Fatalf("step 2 status=%s ms=%v, want same blocked/review ms=%v (single transition)", jsonx.MarshalString(st2), ms2, ms1)
	}
	st3, _, r3 := stepStatus(3)
	if st3.Val("state") != "idle" || r3 != 0 {
		t.Fatalf("step 3 after dismissal: status=%s reads=%d, want idle and 0 reads (no synthetic completion)", jsonx.MarshalString(st3), r3)
	}
	st4, _, r4 := stepStatus(4)
	if st4.Val("state") != "idle" || r4 != 0 {
		t.Fatalf("step 4: status=%s reads=%d, want idle and 0 reads", jsonx.MarshalString(st4), r4)
	}
	st5, _, _ := stepStatus(5)
	if st5.Val("state") != "working" {
		t.Fatalf("step 5 status = %s, want working", jsonx.MarshalString(st5))
	}
	st6, _, _ := stepStatus(6)
	if st6.Val("state") != "done" {
		t.Fatalf("step 6 status = %s, want done after real turn", jsonx.MarshalString(st6))
	}
}

func TestCodexHooksReviewIdleNotPolledAndNotePromptRechecks(t *testing.T) {
	dir := t.TempDir()
	rollout := filepath.Join(dir, ".codex", "sessions", "2001", "09", "09", "rollout-2001-09-09T01-46-40-0199aaaa-bbbb-7ccc-8ddd-eeeeeeeeeeee.jsonl")
	if err := os.MkdirAll(filepath.Dir(rollout), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rollout, []byte("{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_started\"}}\n{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	nowVal := 1000000000000.0
	now := func() float64 { return nowVal }
	cc := NewCoreClaude(CoreClaudeDeps{Home: dir, ConfigDirs: func() []string { return nil }, Now: now})
	sessions := NewCoreSessions(CoreSessionsDeps{
		Home:     dir,
		Claude:   cc,
		Codex:    csCodex{answer: func() any { return []any{[]any{"t1", "0199aaaa-bbbb-7ccc-8ddd-eeeeeeeeeeee"}} }, calls: &[]any{}},
		Machines: func() []NamedMachine { return nil },
		Now:      now,
	})
	var readSeqs []uint64
	st := NewCoreStatus(CoreStatusDeps{
		Home:       dir,
		Claude:     cc,
		Sessions:   sessions,
		CodexHomes: func() []string { return []string{filepath.Join(dir, ".codex")} },
		ReadScreenSeq: func(_ string, seq uint64) {
			readSeqs = append(readSeqs, seq)
		},
		Now: now,
	})

	mkTerm := func() *jsonx.Object {
		term := codexHooksTerm(200, obj("app", "codex", "state", "done"))
		term.Set("labels", obj(SessionLabel, "codex:id:0199aaaa-bbbb-7ccc-8ddd-eeeeeeeeeeee", FoundByLabel, FoundBy))
		return term
	}

	// Existing completed transcript + reported done: idle pane must NOT be polled.
	for i := 0; i < 3; i++ {
		nowVal += 3000
		term := mkTerm()
		sessions.FindSessions([]*jsonx.Object{term})
		st.InferStatus([]*jsonx.Object{term})
		if len(readSeqs) != 0 {
			t.Fatalf("idle Codex pane with transcript triggered %d reads, want 0", len(readSeqs))
		}
	}

	// A prompt is sent that does not start a new turn: triggers one bounded check.
	nowVal += 3000
	st.NotePrompt("t1")
	term := mkTerm()
	sessions.FindSessions([]*jsonx.Object{term})
	st.InferStatus([]*jsonx.Object{term})
	if len(readSeqs) != 1 {
		t.Fatalf("after NotePrompt, reads = %d, want 1", len(readSeqs))
	}
	st.ScreenReadSeq("t1", readSeqs[0], codexHooksReducedScreen)

	nowVal += 3000
	term = mkTerm()
	sessions.FindSessions([]*jsonx.Object{term})
	st.InferStatus([]*jsonx.Object{term})
	got := objOf(term.Val("status"))
	if got == nil || got.Val("state") != "blocked" || got.Val("kind") != "review" {
		t.Fatalf("after NotePrompt + hooks review screen: status = %s, want blocked/review", jsonx.MarshalString(got))
	}
}

func TestCodexHooksReviewDiscardsStaleResultsOnForegroundOrSessionChange(t *testing.T) {
	dir := t.TempDir()
	nowVal := 1000000000000.0
	now := func() float64 { return nowVal }
	cc := NewCoreClaude(CoreClaudeDeps{Home: dir, ConfigDirs: func() []string { return nil }, Now: now})
	sessions := NewCoreSessions(CoreSessionsDeps{
		Home:     dir,
		Claude:   cc,
		Codex:    csCodex{answer: func() any { return nil }, calls: &[]any{}},
		Machines: func() []NamedMachine { return nil },
		Now:      now,
	})
	var readSeqs []uint64
	st := NewCoreStatus(CoreStatusDeps{
		Home:       dir,
		Claude:     cc,
		Sessions:   sessions,
		CodexHomes: func() []string { return []string{filepath.Join(dir, ".codex")} },
		ReadScreenSeq: func(_ string, seq uint64) {
			readSeqs = append(readSeqs, seq)
		},
		Now: now,
	})

	// Foreground pid 200 starts a read (seq1).
	t1 := codexHooksTerm(200, obj("app", "codex", "state", "done"))
	st.InferStatus([]*jsonx.Object{t1})
	if len(readSeqs) != 1 {
		t.Fatalf("expected 1 initial read, got %d", len(readSeqs))
	}
	staleSeq := readSeqs[0]

	// Foreground changes to pid 300 before stale read arrives.
	nowVal += 1000
	t2 := codexHooksTerm(300, obj("app", "codex", "state", "done"))
	st.InferStatus([]*jsonx.Object{t2})
	if len(readSeqs) != 2 {
		t.Fatalf("expected fresh read after foreground change, got %d total", len(readSeqs))
	}
	// Stale result from pid 200 arrives late and MUST be discarded.
	st.ScreenReadSeq("t1", staleSeq, codexHooksReducedScreen)

	nowVal += 1000
	t3 := codexHooksTerm(300, obj("app", "codex", "state", "done"))
	st.InferStatus([]*jsonx.Object{t3})
	if objOf(t3.Val("status")).Val("state") != "done" {
		t.Fatalf("stale result leaked across foreground change: %s", jsonx.MarshalString(t3.Val("status")))
	}

	// Session change before stale read arrives also discards the old result.
	freshSeq := readSeqs[1]
	nowVal += 1000
	t4 := codexHooksTerm(300, obj("app", "codex", "state", "done"))
	t4.Set("labels", obj(SessionLabel, "codex:id:0199aaaa-bbbb-7ccc-8ddd-eeeeeeeeeeee", FoundByLabel, FoundBy))
	st.InferStatus([]*jsonx.Object{t4})
	st.ScreenReadSeq("t1", freshSeq, codexHooksReducedScreen)

	nowVal += 1000
	t5 := codexHooksTerm(300, obj("app", "codex", "state", "done"))
	t5.Set("labels", obj(SessionLabel, "codex:id:0199aaaa-bbbb-7ccc-8ddd-eeeeeeeeeeee", FoundByLabel, FoundBy))
	st.InferStatus([]*jsonx.Object{t5})
	if objOf(t5.Val("status")).Val("state") != "done" {
		t.Fatalf("stale result leaked across session change: %s", jsonx.MarshalString(t5.Val("status")))
	}
}

func TestCodexHooksReviewAgentPromptRefusesWithoutSideEffects(t *testing.T) {
	hc := &ccall2HC{
		terminals: []any{obj(
			"address", "t1",
			"cols", 80.0,
			"rows", 24.0,
			"foreground", obj("pid", 200.0, "name", "codex", "argv", []any{"codex"}),
			"status", obj("app", "codex", "state", "done"),
		)},
		screens: obj("t1", []any{codexHooksFooterScreen}),
		gets:    map[string]int{},
	}
	src := NewCoreSource(hc, CoreSourceOptions{
		Home:  t.TempDir(),
		Codex: csCodex{answer: func() any { return nil }, calls: &[]any{}},
		Sleep: func(int) {},
	})
	_, err := src.Call("agent.prompt", obj("target", "hc:t1", "text", "start working"), time.Second)
	if err == nil {
		t.Fatal("agent.prompt succeeded on Codex Hooks review screen, want agent_blocked")
	}
	re, ok := asRPCError(err)
	if !ok || re.Code != "agent_blocked" {
		t.Fatalf("err = %v, want agent_blocked RPCError", err)
	}
	for _, c := range hc.calls {
		if arr, ok := c.([]any); ok && len(arr) >= 1 && (arr[0] == "type" || arr[0] == "send") {
			t.Fatalf("must not type or send on Hooks review screen: calls=%v", hc.calls)
		}
	}
	if !strings.Contains(re.Message, "hook review") {
		t.Fatalf("unexpected error message: %q", re.Message)
	}
}
