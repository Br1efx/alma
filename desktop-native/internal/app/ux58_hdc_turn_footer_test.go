package app

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestHdcRewindableAndBranchable(t *testing.T) {
	b := &herdr.ChatBackend{}
	// Remote computers are rewindable and branchable too: ChatBackend proxies /api/herdr/*.
	remoteClaude := &hdcSel{Backend: b, Remote: true, Pane: herdr.ChatPane{Agent: "claude"}}
	if !hdcRewindable(remoteClaude) {
		t.Fatal("remote claude pane should be rewindable")
	}
	if !hdcBranchable(remoteClaude) {
		t.Fatal("remote claude pane should be branchable")
	}
	// agy is rewindable but not file-branchable.
	agy := &hdcSel{Backend: b, Pane: herdr.ChatPane{Agent: "agy"}}
	if !hdcRewindable(agy) {
		t.Fatal("agy should be rewindable")
	}
	if hdcBranchable(agy) {
		t.Fatal("agy should not be branchable")
	}
	// Bare shell is neither.
	shell := &hdcSel{Backend: b, Pane: herdr.ChatPane{Agent: ""}}
	if hdcRewindable(shell) || hdcBranchable(shell) {
		t.Fatal("shell should be neither rewindable nor branchable")
	}
}

func TestUx58Ends(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	items := []herdr.ChatItem{
		{ID: "u1", Kind: herdr.KindUser, Text: "first", Time: t0},
		{ID: "a1", Kind: herdr.KindAssistant, Text: "checking...", Time: t0.Add(2 * time.Second)},
		{ID: "t1", Kind: herdr.KindTool, Time: t0.Add(5 * time.Second)},
		{ID: "a2", Kind: herdr.KindAssistant, Text: "all done", Time: t0.Add(15 * time.Second)},
		{ID: "u2", Kind: herdr.KindUser, Text: "second", Time: t0.Add(30 * time.Second)},
		{ID: "q1", Kind: herdr.KindUser, Text: "queued", Queued: true, Time: t0.Add(32 * time.Second)},
		{ID: "a3", Kind: herdr.KindAssistant, Text: "reply two", Time: t0.Add(45 * time.Second)},
		{ID: "r1", Kind: herdr.KindRecap, Time: t0.Add(45 * time.Minute)},
	}
	ends := ux58Ends(items, false)
	if len(ends) != 2 {
		t.Fatalf("ends = %d, want 2", len(ends))
	}
	if ends["a2"].user == nil || ends["a2"].user.ID != "u1" {
		t.Fatalf("a2 turn user = %+v, want u1", ends["a2"].user)
	}
	if ends["a3"].user == nil || ends["a3"].user.ID != "u2" {
		t.Fatalf("a3 turn user = %+v, want u2", ends["a3"].user)
	}
	if got := ends["a3"].worked; got != 15*time.Second {
		t.Fatalf("a3 worked = %v, want 15s", got)
	}
	// One turn, one message: its Copy takes every reply the tool calls split it into.
	if got := ends["a2"].text; got != "checking...\n\nall done" {
		t.Fatalf("a2 turn text = %q", got)
	}
	if _, ok := ends["a1"]; ok {
		t.Fatal("a reply before the turn's tool calls must not end it")
	}
}

// A turn is one message: any part of it under the pointer shows its footer,
// under its last reply; its user message, or the next turn's, does not.
func TestUx58TurnHover(t *testing.T) {
	u := []herdr.ChatItem{{ID: "u1", Kind: herdr.KindUser}}
	a1 := []herdr.ChatItem{{ID: "a1", Kind: herdr.KindAssistant}}
	steps := []herdr.ChatItem{{ID: "t1", Kind: herdr.KindTool}}
	a2 := []herdr.ChatItem{{ID: "a2", Kind: herdr.KindAssistant}}
	q := []herdr.ChatItem{{ID: "q1", Kind: herdr.KindUser, Queued: true}}
	u2 := []herdr.ChatItem{{ID: "u2", Kind: herdr.KindUser}}
	build := func(hovered string) (end bool, next bool) {
		var turn bool
		for _, g := range [][]herdr.ChatItem{u, a1, steps, q, a2} {
			h := ux58TurnHover(g, g[0].ID == hovered, &turn)
			if g[0].ID == "a2" {
				end = h
			}
		}
		ux58TurnHover(u2, false, &turn)
		next = ux58TurnHover([]herdr.ChatItem{{ID: "a3", Kind: herdr.KindAssistant}}, false, &turn)
		return
	}
	for _, id := range []string{"a1", "t1", "a2"} {
		if end, next := build(id); !end || next {
			t.Fatalf("hover %s: end footer %v, next turn's %v; want true, false", id, end, next)
		}
	}
	for _, id := range []string{"", "u1"} {
		if end, _ := build(id); end {
			t.Fatalf("hover %q: end footer shown", id)
		}
	}
}

func TestHdcCiteLocateUserMessage(t *testing.T) {
	items := []herdr.ChatItem{
		{ID: "u1", Kind: herdr.KindUser, Text: "Please align the Herdr message card actions"},
		{ID: "a1", Kind: herdr.KindAssistant, Text: "Sure, aligning Copy, Retry and Edit now."},
		{ID: "u2", Kind: herdr.KindUser, Text: "> Please align the Herdr message card actions\n\nAlso add Branch."},
	}
	idx, occ, ok := hdcCiteLocate(items, 2, "Please align the Herdr message card actions", nil)
	if !ok || idx != 0 || occ != 0 {
		t.Fatalf("locate user quote = (%d, %d, %v), want (0, 0, true)", idx, occ, ok)
	}
}

func TestUx58FormatTime(t *testing.T) {
	prevTag := i18n.Tag()
	prevLang := i18n.Language()
	t.Cleanup(func() {
		if prevTag != "" {
			i18n.SetLanguage(prevTag)
		} else {
			i18n.SetLanguage(prevLang)
		}
	})

	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 28, 17, 35, 0, 0, loc)
	sameDay := time.Date(2026, 12, 28, 18, 21, 0, 0, loc)
	prevDay := time.Date(2026, 12, 27, 18, 21, 0, 0, loc)
	prevYear := time.Date(2025, 12, 27, 18, 21, 0, 0, loc)
	// UTC time that is Dec 28 in UTC+8 (2026-12-27T16:30:00Z == 2026-12-28 00:30 UTC+8).
	utcSameLocalDay := time.Date(2026, 12, 27, 16, 30, 0, 0, time.UTC)

	if got := ux58FormatTime(time.Time{}, now); got != "" {
		t.Fatalf("zero time = %q, want empty", got)
	}

	cases := []struct {
		lang     string
		sameDay  string
		prevDay  string
		prevYear string
		utcLocal string
	}{
		{"en", "06:21 PM", "Dec 27, 06:21 PM", "Dec 27, 2025, 06:21 PM", "12:30 AM"},
		{"zh", "18:21", "12月27日 18:21", "2025年12月27日 18:21", "00:30"},
		{"zh-TW", "下午06:21", "12月27日 下午06:21", "2025年12月27日 下午06:21", "上午12:30"},
		{"ja", "18:21", "12月27日 18:21", "2025年12月27日 18:21", "00:30"},
		{"ko", "오후 06:21", "12월 27일 오후 06:21", "2025년 12월 27일 오후 06:21", "오전 12:30"},
	}
	for _, tc := range cases {
		i18n.SetLanguage(tc.lang)
		if got := ux58FormatTime(sameDay, now); got != tc.sameDay {
			t.Errorf("%s sameDay = %q, want %q", tc.lang, got, tc.sameDay)
		}
		if got := ux58FormatTime(prevDay, now); got != tc.prevDay {
			t.Errorf("%s prevDay = %q, want %q", tc.lang, got, tc.prevDay)
		}
		if got := ux58FormatTime(prevYear, now); got != tc.prevYear {
			t.Errorf("%s prevYear = %q, want %q", tc.lang, got, tc.prevYear)
		}
		if got := ux58FormatTime(utcSameLocalDay, now); got != tc.utcLocal {
			t.Errorf("%s utcSameLocalDay = %q, want %q", tc.lang, got, tc.utcLocal)
		}
	}
}

func TestUx58LastMessageTimeAndHoverTooltip(t *testing.T) {
	prevTag := i18n.Tag()
	prevLang := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() {
		if prevTag != "" {
			i18n.SetLanguage(prevTag)
		} else {
			i18n.SetLanguage(prevLang)
		}
	})

	now := time.Now()
	yesterday := now.AddDate(0, 0, -1).Truncate(time.Minute)
	today := now.Add(-5 * time.Minute).Truncate(time.Minute)
	if !cvTeamSameDay(today, now) {
		today = time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), now.Minute(), 0, 0, now.Location())
	}

	items := []map[string]any{
		{"id": "u1", "kind": "user", "text": "Yesterday user prompt", "time": yesterday.UTC().Format(time.RFC3339)},
		{"id": "a1", "kind": "assistant", "text": "Yesterday assistant reply.", "time": yesterday.Add(2 * time.Minute).UTC().Format(time.RFC3339)},
		{"id": "u2", "kind": "user", "text": "Last user prompt", "time": yesterday.Add(10 * time.Minute).UTC().Format(time.RFC3339)},
		{"id": "a2", "kind": "assistant", "text": "Last assistant reply.", "time": today.UTC().Format(time.RFC3339)},
	}

	h := newHdcLoadEarlierHarness(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session_id": "s1",
			"page": map[string]any{
				"start": 0,
				"end":   len(items),
				"items": items,
			},
		})
	}, 900, 700)
	h.sel.Pane.AgentStatus = "working"

	h.until(t, "last reply rendered", func() bool {
		return h.tt.HasText("Last assistant reply.")
	})
	if ps := h.ps(); ps != nil {
		ps.openedAt = time.Now().Add(-5 * time.Second)
	}
	// Transition from working to done so the last message footer reveals via hdcRevealGap.
	h.sel.Pane.AgentStatus = "done"
	h.step(60)

	// Non-today message shows short date + time (not clock-only) and full date on hover.
	oldReplyAt := yesterday.Add(2 * time.Minute)
	oldLabel := ux58FormatTime(oldReplyAt, time.Now())
	oldFull := fxSentAtFull(oldReplyAt.UTC().Format(time.RFC3339Nano))
	if oldLabel == czTimeHM(oldReplyAt.Local()) {
		t.Fatalf("non-today label %q should include short date", oldLabel)
	}
	oldBody, ok := h.tt.Find("Yesterday assistant reply.")
	if !ok {
		t.Fatal("yesterday assistant reply not found")
	}
	h.tt.Move(oldBody.X+10, oldBody.Y+oldBody.H/2)
	h.step(20)
	oldBox, ok := h.tt.Find(oldLabel)
	if !ok {
		t.Fatalf("non-today timestamp %q not found in %v", oldLabel, h.tt.Texts())
	}
	h.tt.Move(oldBox.X+oldBox.W/2, oldBox.Y+oldBox.H/2)
	h.step(20)
	if !h.tt.HasText(oldFull) {
		t.Fatalf("non-today message hover tooltip %q not shown", oldFull)
	}

	// Last message shows clock-only for today, and hovering its row edge shows full date tooltip.
	lastLabel := ux58FormatTime(today, time.Now())
	lastFull := fxSentAtFull(today.UTC().Format(time.RFC3339Nano))
	lastBody, ok := h.tt.Find("Last assistant reply.")
	if !ok {
		t.Fatal("last assistant reply not found")
	}
	h.tt.Move(lastBody.X+10, lastBody.Y+lastBody.H/2)
	h.step(20)
	lastBox, ok := h.tt.Find(lastLabel)
	if !ok {
		t.Fatalf("last message timestamp %q not found in %v", lastLabel, h.tt.Texts())
	}
	// Hover slightly below the glyphs (within the iconBtn row padding) to verify full-row hit target.
	h.tt.Move(lastBox.X+lastBox.W/2, lastBox.Y+lastBox.H+1)
	h.step(20)
	if !h.tt.HasText(lastFull) {
		t.Fatalf("last message hover tooltip %q not shown when hovering timestamp row", lastFull)
	}
}
