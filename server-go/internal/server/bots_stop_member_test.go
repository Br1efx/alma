package server

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

type stopMemberTestHost struct {
	mu      sync.Mutex
	orch    *bots.Orchestrator
	lanes   map[string]string
	stops   map[string]chan struct{}
	entered chan bots.StartBotTurnOpts
	stopped chan string
	release chan struct{}
	logs    []bots.RoomLine
	seq     int64
}

func (h *stopMemberTestHost) CreateRoomThread(context.Context, string, string, string) (string, error) {
	return "room-ws-stop", nil
}
func (h *stopMemberTestHost) RenameThread(context.Context, string, string) error { return nil }
func (h *stopMemberTestHost) DeleteThread(context.Context, string) error         { return nil }
func (h *stopMemberTestHost) ThreadModel(context.Context, string) string         { return "p:m" }
func (h *stopMemberTestHost) DefaultModel(context.Context) string                { return "p:m" }
func (h *stopMemberTestHost) IsGenerating(string) bool                           { return false }
func (h *stopMemberTestHost) StopGeneration(lane string) {
	h.mu.Lock()
	ch := h.stops[lane]
	delete(h.stops, lane)
	h.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}
func (h *stopMemberTestHost) StartBotTurn(_ context.Context, opts bots.StartBotTurnOpts) error {
	stop := make(chan struct{})
	h.mu.Lock()
	h.stops[opts.ThreadID] = stop
	h.mu.Unlock()
	go func() {
		h.entered <- opts
		select {
		case <-stop:
			h.stopped <- opts.BotID
			frame := jsonx.Marshal(map[string]any{
				"type": "generation_stopped",
				"data": map[string]any{"threadId": opts.ThreadID},
			})
			h.orch.ObserveThreadEvent(frame)
		case <-h.release:
			frame := jsonx.Marshal(map[string]any{
				"type": "generation_completed",
				"data": map[string]any{"threadId": opts.ThreadID, "assistantMessageId": "m-" + opts.BotID},
			})
			h.orch.ObserveThreadEvent(frame)
		}
	}()
	return nil
}
func (h *stopMemberTestHost) PostRoomMessage(_ context.Context, _ string, text string, botAuthor *bots.BotAuthorMeta, _ map[string]any, _ string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	line := bots.RoomLine{ID: "p", Kind: "bot", Text: text, Seq: h.seq, At: time.Now()}
	if botAuthor != nil {
		line.BotID, line.Name, line.Slug = botAuthor.BotID, botAuthor.Name, botAuthor.Slug
	}
	h.logs = append(h.logs, line)
	return "posted"
}
func (h *stopMemberTestHost) MessageText(context.Context, string) string { return "done" }
func (h *stopMemberTestHost) RecentTranscript(context.Context, string, int) string {
	return ""
}
func (h *stopMemberTestHost) RoomLog(context.Context, string, int) []bots.RoomLine {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bots.RoomLine(nil), h.logs...)
}
func (h *stopMemberTestHost) RepeatOf(context.Context, string, string) string { return "" }
func (h *stopMemberTestHost) HideMessage(context.Context, string, string)     {}
func (h *stopMemberTestHost) SmallText(context.Context, string, string, string) string {
	return `{"actionable": false, "reason": "chatter"}`
}
func (h *stopMemberTestHost) CostOf(context.Context, string, map[string]any) float64 { return 0 }
func (h *stopMemberTestHost) Broadcast(context.Context, string, any)                 {}
func (h *stopMemberTestHost) DispatchTask(context.Context, bots.DispatchGoalTaskInput) (*bots.DispatchedRunInfo, error) {
	return nil, nil
}
func (h *stopMemberTestHost) RoomLanes(context.Context, string) map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]string, len(h.lanes))
	for k, v := range h.lanes {
		out[k] = v
	}
	return out
}
func (h *stopMemberTestHost) CreateRoomLane(_ context.Context, _, botID, _, _ string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lane := "lane-" + botID
	h.lanes[botID] = lane
	return lane, nil
}
func (h *stopMemberTestHost) ThreadMessageCount(context.Context, string) int { return 1 }
func (h *stopMemberTestHost) NotifyRoomReply(context.Context, string, string) {
}

// WebSocket stop_generation with botId stops only that room member and
// consumes the frame; without botId it stops the whole room and lets the
// frame pass through as before.
func TestHandleBotRoomSendStopSingleMember(t *testing.T) {
	db, dir := openBotsServerTestDB(t)
	t.Setenv("ALMA_USER_DATA_DIR", dir)
	s := &Server{cfg: Config{DataDir: dir}, db: db, Registry: router.New(""), Cron: &cron.Service{}}
	s.Threads = threads.New(func() string { return "" }, "", nil, nil, nil)
	s.Threads.EnableControls(&threads.Controls{Gen: &genreg.Registry{}, DB: s.DB})
	s.Threads.UserSave = func(context.Context, *jsonx.Object, func(context.Context, string, any) error, func(string, string, string)) *jsonx.Object {
		return jsonx.NewObject()
	}
	ths := &threadshttp.Service{DB: s.DB}
	s.initBots(ths, nil)

	ctx := context.Background()
	_, err := s.Bots.Registry.EnsureDefaultBot(ctx, "th_main")
	if err != nil {
		t.Fatal(err)
	}
	des, err := s.Bots.Registry.CreateBotFromTemplate(ctx, "designer", bots.CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := s.Bots.Registry.CreateBotFromTemplate(ctx, "developer", bots.CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}

	// Create the room with the real serverBotHost first so chat_threads row
	// satisfies the bot_rooms foreign key, then attach the fake turn host.
	room, err := s.Bots.CreateRoom(ctx, bots.CreateRoomInput{Title: "Stop Test", MemberBotIDs: []string{des.ID, dev.ID}})
	if err != nil {
		t.Fatal(err)
	}
	host := &stopMemberTestHost{
		orch:    s.Bots,
		lanes:   map[string]string{},
		stops:   map[string]chan struct{}{},
		entered: make(chan bots.StartBotTurnOpts, 4),
		stopped: make(chan string, 4),
		release: make(chan struct{}),
	}
	s.Bots.Attach(host)
	t.Cleanup(func() { s.Bots.StopRoom(room.ThreadID) })

	host.mu.Lock()
	host.seq++
	host.logs = append(host.logs, bots.RoomLine{ID: "u1", Kind: "human", Text: "start", Seq: host.seq, At: time.Now()})
	host.mu.Unlock()
	if err := s.Bots.OnUserMessage(ctx, room.ThreadID, "u1", "start"); err != nil {
		t.Fatal(err)
	}

	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case o := <-host.entered:
			seen[o.BotID] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d/2 members started: %v", len(seen), seen)
		}
	}

	// Targeted WS stop_generation stops only designer and returns true (intercepted).
	singleFrame, _ := json.Marshal(map[string]any{
		"type": "stop_generation",
		"data": map[string]any{"threadId": room.ThreadID, "botId": des.ID},
	})
	if !s.handleBotRoomSend(singleFrame) {
		t.Fatal("targeted stop_generation should be intercepted (return true)")
	}
	select {
	case id := <-host.stopped:
		if id != des.ID {
			t.Fatalf("stopped %q, want %q", id, des.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("designer was not stopped by targeted WS frame")
	}

	// Developer must still be running until a global stop arrives.
	select {
	case id := <-host.stopped:
		t.Fatalf("unexpectedly stopped %q", id)
	case <-time.After(100 * time.Millisecond):
	}

	// Global WS stop_generation (no botId) stops remaining members and returns false.
	globalFrame, _ := json.Marshal(map[string]any{
		"type": "stop_generation",
		"data": map[string]any{"threadId": room.ThreadID},
	})
	if s.handleBotRoomSend(globalFrame) {
		t.Fatal("global stop_generation should pass through (return false)")
	}
	select {
	case id := <-host.stopped:
		if id != dev.ID {
			t.Fatalf("stopped %q, want %q", id, dev.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("developer was not stopped by global WS frame")
	}
}
