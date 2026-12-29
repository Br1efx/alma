package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestBotRoomCapsuleLiveProgressAndFallback(t *testing.T) {
	const thread = "th_room_live_progress"
	a := New()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	a.bots.rooms = []api.BotRoom{{
		ThreadID: thread,
		Title:    "Dev & Designer",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "dev", Slug: "dev", Name: "Dev", Color: "#60a5fa", Role: "member", Enabled: true},
			{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Role: "member", Enabled: true},
		},
	}}
	a.generating[thread] = true
	ux50Since[thread] = time.Now().Add(-5 * time.Second)
	t.Cleanup(func() { delete(ux50Since, thread) })

	p := theme.Light()
	ts := &threadState{id: thread}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Children(func() {
			a.botTypingBanner(c, p, ts)
		})
	}, 760, 120)

	// One member thinking with no activity → default thinking copy.
	a.botsOnEvent(api.Event{Type: "room_state_changed", Data: json.RawMessage(`{"threadId":"` + thread + `","thinkingBotIds":["dev"]}`)})
	a.bots.dirty = false
	tt.Frame()
	wantIdle := i18n.T("bots.thinking", "", "name", "Dev")
	if !tt.HasText(wantIdle) {
		t.Fatalf("fallback missing %q: %q", wantIdle, tt.Texts())
	}

	// room_activity shows live tool step without marking bots dirty / refreshing.
	a.botsOnEvent(api.Event{Type: "room_activity", Data: json.RawMessage(`{"threadId":"` + thread + `","botId":"dev","activity":{"type":"tool-Bash","state":"input-available","input":{"command":"git   status"}}}`)})
	if a.bots.dirty {
		t.Fatal("room_activity should not mark bots dirty / trigger HTTP refresh")
	}
	tt.Invalidate()
	tt.Frame()
	found := false
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, "Dev · ") && strings.Contains(s, "Running") && strings.Contains(s, "git status") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("capsule missing live tool step for Dev: %q", tt.Texts())
	}

	// Clearing activity falls back to default thinking text cleanly.
	a.botsOnEvent(api.Event{Type: "room_activity", Data: json.RawMessage(`{"threadId":"` + thread + `","botId":"dev","activity":null}`)})
	tt.Invalidate()
	tt.Frame()
	if !tt.HasText(wantIdle) {
		t.Fatalf("after clear missing fallback %q: %q", wantIdle, tt.Texts())
	}

	// Snapshot provides activity for Designer while room_activity updates only Dev.
	a.bots.rooms[0].Runtime.ThinkingActivities = map[string]api.BotRoomActivity{
		"designer": {Type: "tool-Read", State: "input-available", Input: json.RawMessage(`{"file_path":"/a/b/c/main.go"}`)},
	}
	a.botsOnEvent(api.Event{Type: "room_state_changed", Data: json.RawMessage(`{"threadId":"` + thread + `","thinkingBotIds":["designer","dev"]}`)})
	a.botsOnEvent(api.Event{Type: "room_activity", Data: json.RawMessage(`{"threadId":"` + thread + `","botId":"dev","activity":{"type":"tool-Bash","state":"input-available","input":{"command":"go test"}}}`)})
	room := a.botRoomFor(thread)
	if step := a.botRoomMemberStep(room, "designer"); !strings.Contains(step, "main.go") {
		t.Fatalf("partial room_activity clobbered designer snapshot step: %q", step)
	}
	if step := a.botRoomMemberStep(room, "dev"); !strings.Contains(step, "go test") {
		t.Fatalf("missing dev live step: %q", step)
	}
	tt.Invalidate()
	tt.Frame()
	wantGroup := i18n.T("bots.thinkingTwo", "", "a", "Designer", "b", "Dev")
	foundGroup := false
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, wantGroup+" · Designer: ") && strings.Contains(s, "main.go") {
			foundGroup = true
			break
		}
	}
	if !foundGroup {
		t.Fatalf("group capsule missing member activity: %q", tt.Texts())
	}

	// room_state_changed dropping designer prunes designer's activity.
	a.botsOnEvent(api.Event{Type: "room_state_changed", Data: json.RawMessage(`{"threadId":"` + thread + `","thinkingBotIds":["dev"]}`)})
	if step := a.botRoomMemberStep(room, "designer"); step != "" {
		t.Fatalf("expected non-thinking designer step cleared, got %q", step)
	}

	// End of round clears all remaining room activities.
	a.botsOnEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"` + thread + `","isGenerating":false}`)})
	if len(a.bots.roomActivity[thread]) != 0 {
		t.Fatalf("expected roomActivity cleared on turn end, got %+v", a.bots.roomActivity[thread])
	}
	if step := a.botRoomMemberStep(room, "dev"); step != "" {
		t.Fatalf("expected dev step cleared after turn end, got %q", step)
	}
}
