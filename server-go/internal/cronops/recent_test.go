package cronops

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestG249RecentConversation: cronService.ts recentConversation(messages,
// 8, 400) — user/assistant text only, whitespace collapsed, routine
// prompts and empty rows skipped, last 8; over 400 UTF-16 units (1600 for
// the newest reply) the start and the end stay.
func TestG249RecentConversation(t *testing.T) {
	row := func(role string, parts ...string) any {
		var ps []any
		for _, p := range parts {
			v, _ := jsonx.Parse([]byte(p))
			ps = append(ps, v)
		}
		m := jsonx.NewObject()
		m.Set("role", role)
		m.Set("parts", ps)
		r := jsonx.NewObject()
		r.Set("message", m)
		return r
	}
	long := strings.Repeat("😀", 201) // 402 units
	rows := []any{
		row("user", `{"type":"text","text":"  a\n\tb  "}`, `{"type":"file","url":"x"}`, `{"type":"text","text":"c"}`),
		row("system", `{"type":"text","text":"s"}`),
		row("assistant", `{"type":"text","text":"[System Event - CronJob \"x\"] run"}`),
		row("assistant", `{"type":"text","text":3}`),
		row("user", `{"type":"text","text":`+jsonx.MarshalString(long)+`}`),
		row("assistant", `{"type":"text","text":`+jsonx.MarshalString(long)+`}`),
		"junk",
	}
	want := "user: a b c\nuser: " + strings.Repeat("😀", 50) + " … " + strings.Repeat("😀", 150) + "\nassistant: " + long
	if got := RecentConversation(rows); got != want {
		t.Errorf("got %q", got)
	}
	question := "x" + strings.Repeat("😀", 900) + "要哪个？"
	got := RecentConversation([]any{row("assistant", `{"type":"text","text":`+jsonx.MarshalString(question)+`}`)})
	if !strings.HasSuffix(got, "😀要哪个？") || !strings.HasPrefix(got, "assistant: x😀") || strings.Contains(got, "\uFFFD") {
		t.Errorf("the newest reply's end: %q", got)
	}
	var many []any
	for i := 0; i < 30; i++ {
		many = append(many, row("user", `{"type":"text","text":"m`+string(rune('a'+i%26))+`"}`))
	}
	if got := RecentConversation(many); got != "user: mw\nuser: mx\nuser: my\nuser: mz\nuser: ma\nuser: mb\nuser: mc\nuser: md" {
		t.Errorf("last 8: %q", got)
	}
}

func TestEarlierMatches(t *testing.T) {
	row := func(role, text string) any {
		p := jsonx.NewObject()
		p.Set("type", "text")
		p.Set("text", text)
		m := jsonx.NewObject()
		m.Set("role", role)
		m.Set("parts", []any{p})
		r := jsonx.NewObject()
		r.Set("message", m)
		return r
	}
	rows := []any{
		row("assistant", "提醒你一下：下午三点记得提交周报。"),
		row("assistant", `[System Event - CronJob "x"] 提醒`),
		row("assistant", "Deploy to TestFlight finished cleanly."),
	}
	for i := 0; i < 8; i++ {
		rows = append(rows, row("user", "闲聊消息"))
	}
	// CJK query finds the earlier reminder beyond the recent 8 window, skipping cron prompts.
	got := EarlierMatches(rows, "为啥你没提醒我？还是我没看到你的提醒？")
	if got != "assistant: 提醒你一下：下午三点记得提交周报。" {
		t.Fatalf("CJK earlier match: %q", got)
	}
	// English query finds the TestFlight message.
	got = EarlierMatches(rows, "Did TestFlight finish?")
	if got != "assistant: Deploy to TestFlight finished cleanly." {
		t.Fatalf("ASCII earlier match: %q", got)
	}
	// Matches inside the last 8 are already shown by RecentConversation.
	if got = EarlierMatches(rows, "闲聊消息"); got != "" {
		t.Fatalf("expected empty for recent-window-only term, got %q", got)
	}
	// No matches returns empty string.
	if got = EarlierMatches(rows, "完全无关的话题"); got != "" {
		t.Fatalf("expected empty for unmatched query, got %q", got)
	}
}
