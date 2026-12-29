package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type stopMemberMock struct {
	mu       sync.Mutex
	thread   string
	stopped  []string
	thinking []string
	srv      *httptest.Server
}

func newStopMemberMock(t *testing.T, thread string, initialThinking []string) *stopMemberMock {
	t.Helper()
	m := &stopMemberMock{
		thread:   thread,
		thinking: slices.Clone(initialThinking),
	}
	roomPayload := func() map[string]any {
		return map[string]any{
			"threadId": m.thread,
			"title":    "Squad",
			"mode":     "group",
			"members": []map[string]any{
				{"botId": "alma", "slug": "alma", "name": "Alma", "color": "#d97757", "role": "member", "enabled": true},
				{"botId": "designer", "slug": "designer", "name": "Designer", "color": "#c084fc", "role": "member", "enabled": true},
				{"botId": "product-manager", "slug": "product-manager", "name": "Product Manager", "color": "#60a5fa", "role": "member", "enabled": true},
			},
			"runtime": map[string]any{
				"thinkingBotIds": m.thinking,
				"speakingBotIds": m.thinking,
				"queuedBotIds":   []string{},
			},
		}
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		m.mu.Lock()
		defer m.mu.Unlock()
		switch {
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/api/rooms/"+m.thread+"/members/") && strings.HasSuffix(r.URL.Path, "/stop"):
			botID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/rooms/"+m.thread+"/members/"), "/stop")
			m.stopped = append(m.stopped, botID)
			m.thinking = slices.DeleteFunc(slices.Clone(m.thinking), func(id string) bool { return id == botID })
			_ = json.NewEncoder(w).Encode(roomPayload())
		case r.URL.Path == "/api/rooms":
			_ = json.NewEncoder(w).Encode(map[string]any{"rooms": []any{roomPayload()}})
		case r.URL.Path == "/api/bots":
			_ = json.NewEncoder(w).Encode(map[string]any{"bots": []any{}, "proposals": []any{}})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *stopMemberMock) stoppedIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.stopped)
}

func drainPosted(ch chan func()) {
	for {
		select {
		case fn := <-ch:
			fn()
		default:
			return
		}
	}
}

func TestBotRoomSingleMemberStopFromCapsule(t *testing.T) {
	fxWithLang(t, "en")
	const thread = "th_room_single_stop"
	mock := newStopMemberMock(t, thread, []string{"designer", "product-manager"})

	ch := make(chan func(), 128)
	a := New()
	t.Cleanup(a.Close)
	a.client = api.NewClient(mock.srv.URL)
	a.post = func(fn func()) { ch <- fn }
	a.botsEnsureMaps()
	a.bots.loaded = true
	a.bots.rooms = []api.BotRoom{{
		ThreadID: thread,
		Title:    "Squad",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Enabled: true},
			{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Enabled: true},
			{BotID: "product-manager", Slug: "product-manager", Name: "Product Manager", Color: "#60a5fa", Enabled: true},
		},
	}}
	a.bots.rooms[0].Runtime.ThinkingBotIDs = []string{"designer", "product-manager"}
	a.generating[thread] = true
	ux50Since[thread] = time.Now().Add(-5 * time.Second)
	t.Cleanup(func() { delete(ux50Since, thread) })

	p := theme.Light()
	ts := &threadState{id: thread}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Padding(12).Children(func() {
			a.botTypingBanner(c, p, ts)
		})
	}, 760, 140)
	tt.Frame()

	stopDes := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", "Designer")
	stopPM := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", "Product Manager")
	stopAlma := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", "Alma")

	desRects := tt.FindAll(stopDes)
	pmRects := tt.FindAll(stopPM)
	if len(desRects) != 1 || len(pmRects) != 1 {
		t.Fatalf("expected stop buttons for Designer (%d) and Product Manager (%d), texts=%q", len(desRects), len(pmRects), tt.Texts())
	}
	if almaRects := tt.FindAll(stopAlma); len(almaRects) != 0 {
		t.Fatalf("idle member Alma should not have a stop button, got %v", almaRects)
	}

	// Hover Designer's stop button and confirm its tooltip appears.
	r := desRects[0]
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	for i := 0; i < 16; i++ {
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText(stopDes) {
		t.Errorf("tooltip %q did not appear on hover: %q", stopDes, tt.Texts())
	}

	// Click only Designer's stop button.
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainPosted(ch)
		if cur := a.botRoomThinking(a.botRoomFor(thread)); slices.Equal(cur, []string{"product-manager"}) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	drainPosted(ch)
	if got := mock.stoppedIDs(); !slices.Equal(got, []string{"designer"}) {
		t.Fatalf("stopped requests = %v, want [designer]", got)
	}
	if got := a.botRoomThinking(a.botRoomFor(thread)); !slices.Equal(got, []string{"product-manager"}) {
		t.Fatalf("thinking after stopping designer = %v, want [product-manager]", got)
	}

	tt.Invalidate()
	tt.Frame()
	if len(tt.FindAll(stopDes)) != 0 {
		t.Fatalf("Designer stop button still visible after stopping")
	}
	if len(tt.FindAll(stopPM)) != 1 {
		t.Fatalf("Product Manager stop button should remain visible while still thinking")
	}
}

func TestBotRoomSingleMemberStopFromHeaderAndPopover(t *testing.T) {
	fxWithLang(t, "en")
	const thread = "th_room_header_stop"
	mock := newStopMemberMock(t, thread, []string{"designer", "product-manager"})

	ch := make(chan func(), 128)
	a := New()
	t.Cleanup(a.Close)
	a.client = api.NewClient(mock.srv.URL)
	a.post = func(fn func()) { ch <- fn }
	a.botsEnsureMaps()
	a.bots.loaded = true
	a.bots.rooms = []api.BotRoom{{
		ThreadID: thread,
		Title:    "Squad",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Enabled: true},
			{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Enabled: true},
			{BotID: "product-manager", Slug: "product-manager", Name: "Product Manager", Color: "#60a5fa", Enabled: true},
		},
	}}
	a.bots.rooms[0].Runtime.ThinkingBotIDs = []string{"designer", "product-manager"}
	a.bots.imW[thread] = 760

	p := theme.Light()
	ts := &threadState{id: thread}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Children(func() {
			a.botRoomBanner(c, p, ts)
		})
	}, 760, 420)
	tt.Frame()

	stopDes := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", "Designer")
	stopPM := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", "Product Manager")
	stopAlma := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", "Alma")

	if len(tt.FindAll(stopAlma)) != 0 {
		t.Fatal("idle member Alma should not have a stop button in header")
	}
	desBtns := tt.FindAll(stopDes)
	if len(desBtns) != 1 {
		t.Fatalf("expected 1 stop button for Designer in header, got %d", len(desBtns))
	}
	tt.ClickAt(desBtns[0].X+desBtns[0].W/2, desBtns[0].Y+desBtns[0].H/2)
	tt.Frame()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainPosted(ch)
		if cur := a.botRoomThinking(a.botRoomFor(thread)); slices.Equal(cur, []string{"product-manager"}) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cur := a.botRoomThinking(a.botRoomFor(thread)); !slices.Equal(cur, []string{"product-manager"}) {
		t.Fatalf("thinking after header stop = %v, want [product-manager]", cur)
	}

	// Open the Members popover and stop Product Manager from there.
	a.bots.roomMemberAddOpen = thread
	for i := 0; i < 12; i++ {
		drainPosted(ch)
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
	}
	pmBtns := tt.FindAll(stopPM)
	var popBtn ui.Rect
	for _, r := range pmBtns {
		if r.Y > roomBarH {
			popBtn = r
		}
	}
	if popBtn.W == 0 {
		t.Fatalf("expected stop button for Product Manager in members popover, got %v", pmBtns)
	}
	tt.ClickAt(popBtn.X+popBtn.W/2, popBtn.Y+popBtn.H/2)
	tt.Frame()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainPosted(ch)
		if cur := a.botRoomThinking(a.botRoomFor(thread)); len(cur) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := mock.stoppedIDs(); !slices.Equal(got, []string{"designer", "product-manager"}) {
		t.Fatalf("stopped sequence = %v, want [designer product-manager]", got)
	}
}

func TestBotDMHasNoSingleMemberStopButton(t *testing.T) {
	fxWithLang(t, "en")
	const dmThread = "th_bot_dm_nostop"
	a := New()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	a.generating[dmThread] = true
	a.bots.speaking[dmThread] = &api.BotAuthorMeta{BotID: "designer", Slug: "designer", Name: "Designer"}
	ux50Since[dmThread] = time.Now().Add(-3 * time.Second)
	t.Cleanup(func() { delete(ux50Since, dmThread) })

	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Children(func() {
			a.botTypingBanner(c, p, &threadState{id: dmThread})
		})
	}, 640, 120)
	tt.Frame()

	stopDes := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", "Designer")
	if got := tt.FindAll(stopDes); len(got) != 0 {
		t.Fatalf("1:1 bot DM should not render room single-member stop button, got %v", got)
	}
}
