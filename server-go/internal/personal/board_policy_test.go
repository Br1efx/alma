package personal

import (
	"context"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestHerdrStoppedBoardReportSilentHardGate(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	ctx := context.Background()
	w := HerdrWatch{
		ThreadID:    "main",
		PaneID:      "w1:p1",
		WorkspaceID: "w1",
		Workspace:   "proj",
		Task:        "Fix bug",
		StartedAt:   1000,
		BoardPolicy: &BoardWatchPolicy{
			BoardID:      "b_1",
			BoardName:    "Sprint",
			CardID:       "c_1",
			CardTitle:    "Fix bug",
			FollowMode:   "personal",
			ReportMode:   "silent",
			NotifyMode:   "off",
			BatchSettled: true,
			Blocked:      false,
		},
	}
	run := a.HerdrStopped(ctx, "Card stopped", w, "")
	if run == nil {
		t.Fatal("expected background follow-up run to start")
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })

	// Even if the model replies with text instead of "(no output)", the backend
	// hard gate suppresses the chat report and phone push.
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(run, "threadId"), "assistantMessageId", "m1"))
	got := a.GetRun(sv(run, "id"))
	if sv(got, "reportStatus") != "skipped" || sv(got, "reportSkipReason") != "board_report_silent" {
		t.Fatalf("expected board_report_silent skip, got %s", jsonx.MarshalString(got))
	}
	if len(h.notices) != 0 || len(h.pushes) != 0 {
		t.Fatalf("expected zero notices and pushes, got notices=%v pushes=%v", h.notices, h.pushes)
	}
}

func TestHerdrStoppedBoardReportBatchAndNotifyGate(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	ctx := context.Background()
	w1 := HerdrWatch{
		ThreadID:    "main",
		PaneID:      "w1:p2",
		WorkspaceID: "w1",
		Workspace:   "proj",
		Task:        "Card A",
		StartedAt:   1000,
		BoardPolicy: &BoardWatchPolicy{
			BoardID:      "b_1",
			CardID:       "c_a",
			FollowMode:   "personal",
			ReportMode:   "batch",
			NotifyMode:   "blocked_and_batch",
			BatchSettled: false,
			Blocked:      false,
		},
	}
	run := a.HerdrStopped(ctx, "Card A finished", w1, "")
	if run == nil {
		t.Fatal("expected run")
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })

	// Batch still in progress -> chat report and push are suppressed.
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(run, "threadId"), "assistantMessageId", "m1"))
	got := a.GetRun(sv(run, "id"))
	if sv(got, "reportSkipReason") != "board_report_batch_pending" {
		t.Fatalf("expected board_report_batch_pending, got %s", jsonx.MarshalString(got))
	}
	if len(h.notices) != 0 || len(h.pushes) != 0 {
		t.Fatalf("expected zero notices/pushes while batch pending, got notices=%v pushes=%v", h.notices, h.pushes)
	}

	// Subsequent stop arrives once the batch has settled -> reuses same thread,
	// updates boardPolicy to settled, and delivers ONE consolidated report + push.
	w2 := w1
	w2.BoardPolicy = &BoardWatchPolicy{
		BoardID:      "b_1",
		CardID:       "c_a",
		FollowMode:   "personal",
		ReportMode:   "batch",
		NotifyMode:   "blocked_and_batch",
		BatchSettled: true,
		Blocked:      false,
	}
	run2 := a.HerdrStopped(ctx, "Batch settled", w2, "")
	if run2 == nil || sv(run2, "threadId") != sv(run, "threadId") {
		t.Fatalf("expected reused follow-up thread, got %v vs %v", run2, run)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 2 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(run2, "threadId"), "assistantMessageId", "m2"))
	if len(h.notices) != 1 || len(h.pushes) != 1 {
		t.Fatalf("expected 1 consolidated notice and 1 push once batch settled, got notices=%v pushes=%v", h.notices, h.pushes)
	}
}

func TestHerdrStoppedBoardNotifyOffStillReportsToChatWithoutPush(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	ctx := context.Background()
	w := HerdrWatch{
		ThreadID:    "main",
		PaneID:      "w1:p3",
		WorkspaceID: "w1",
		Workspace:   "proj",
		Task:        "Card B",
		StartedAt:   1000,
		BoardPolicy: &BoardWatchPolicy{
			BoardID:      "b_1",
			CardID:       "c_b",
			FollowMode:   "personal",
			ReportMode:   "per_card",
			NotifyMode:   "off",
			BatchSettled: true,
		},
	}
	run := a.HerdrStopped(ctx, "Card B done", w, "")
	if run == nil {
		t.Fatal("expected run")
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(run, "threadId"), "assistantMessageId", "m1"))
	if len(h.notices) != 1 {
		t.Fatalf("expected chat report notice when reportMode=per_card, got %v", h.notices)
	}
	if !strings.Contains(h.notices[0], `"boardNotifyMuted":true`) {
		t.Fatalf("expected boardNotifyMuted metadata on notice: %s", h.notices[0])
	}
	if len(h.pushes) != 0 {
		t.Fatalf("expected NO phone push when notifyMode=off, got %v", h.pushes)
	}
}

func TestHerdrStoppedDesignatedBotRoutesToBotDM(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	h.threads["bot-dm-qa"] = true
	ctx := context.Background()
	w := HerdrWatch{
		ThreadID:       "bot-dm-qa",
		PaneID:         "w1:p4",
		WorkspaceID:    "w1",
		Workspace:      "proj",
		Task:           "QA check",
		StartedAt:      1000,
		BotID:          "qa",
		ReportThreadID: "bot-dm-qa",
		BoardPolicy: &BoardWatchPolicy{
			BoardID:      "b_1",
			CardID:       "c_qa",
			FollowMode:   "bot",
			FollowBotID:  "qa",
			ReportMode:   "per_card",
			NotifyMode:   "all",
			BatchSettled: true,
		},
	}
	run := a.HerdrStopped(ctx, "QA card stopped", w, "")
	if run == nil {
		t.Fatal("expected bot-owned HerdrStopped run")
	}
	if sv(run, "botId") != "qa" || sv(run, "reportThreadId") != "bot-dm-qa" {
		t.Fatalf("expected botId=qa and reportThreadId=bot-dm-qa, got %s", jsonx.MarshalString(run))
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(run, "threadId"), "assistantMessageId", "m1"))
	if len(h.notices) != 1 || !strings.HasPrefix(h.notices[0], "bot-dm-qa|") {
		t.Fatalf("expected notice posted to bot-dm-qa, got %v", h.notices)
	}
}
