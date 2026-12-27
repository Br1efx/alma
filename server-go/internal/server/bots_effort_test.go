package server

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/settings"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

func TestBotModelToChatClearsReasoningEffort(t *testing.T) {
	ctx := context.Background()
	s, db, sent := botChatServer(t)
	str := func(v string) *string { return &v }
	bot, err := s.Bots.Registry.CreateBot(ctx, bots.CreateBotInput{
		Name:            "Architect",
		Slug:            "architect",
		Model:           str("openai:gpt-5"),
		ReasoningEffort: str("high"),
	})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.ensureBotDMThread(ctx, bot)
	if err != nil {
		t.Fatal(err)
	}

	// Newly created DM thread picks up the bot's configured reasoningEffort.
	var initial sql.NullString
	if err := db.QueryRow(`SELECT reasoning_effort FROM chat_threads WHERE id = ?`, chat).Scan(&initial); err != nil {
		t.Fatal(err)
	}
	if !initial.Valid || initial.String != "high" {
		t.Fatalf("initial DM reasoning_effort = %+v, want high", initial)
	}

	// Clearing the bot's reasoningEffort clears chat_threads.reasoning_effort to NULL and broadcasts thread_updated.
	before, err := s.Bots.Registry.GetBot(ctx, bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	after, err := s.Bots.Registry.UpdateBot(ctx, bot.ID, bots.UpdateBotInput{ClearEffort: true})
	if err != nil {
		t.Fatal(err)
	}
	*sent = nil
	s.botModelToChat(ctx, before, after)

	var cleared sql.NullString
	if err := db.QueryRow(`SELECT reasoning_effort FROM chat_threads WHERE id = ?`, chat).Scan(&cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Valid {
		t.Fatalf("cleared DM reasoning_effort = %q, want NULL", cleared.String)
	}
	if got := strings.Join(*sent, ","); got != "thread_updated "+chat {
		t.Fatalf("broadcasts after clear = %q, want thread_updated %s", got, chat)
	}

	// Unrelated edits while effort remains nil do not clobber a chat-level effort chosen manually.
	if _, err := db.Exec(`UPDATE chat_threads SET reasoning_effort = 'low' WHERE id = ?`, chat); err != nil {
		t.Fatal(err)
	}
	before2, _ := s.Bots.Registry.GetBot(ctx, bot.ID)
	after2, _ := s.Bots.Registry.UpdateBot(ctx, bot.ID, bots.UpdateBotInput{Name: str("Lead Architect")})
	*sent = nil
	s.botModelToChat(ctx, before2, after2)
	var kept sql.NullString
	if err := db.QueryRow(`SELECT reasoning_effort FROM chat_threads WHERE id = ?`, chat).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if !kept.Valid || kept.String != "low" {
		t.Fatalf("unrelated edit changed chat reasoning_effort to %+v, want low", kept)
	}
	if len(*sent) != 0 {
		t.Fatalf("unrelated edit unexpectedly broadcast: %v", *sent)
	}
}

func TestBotTurnFrameCarriesReasoningEffort(t *testing.T) {
	withEffort := botTurnFrame(bots.StartBotTurnOpts{
		ThreadID:        "th_lane",
		BotID:           "bot_1",
		RoomThreadID:    "th_room",
		Source:          "bot-room",
		ReasoningEffort: "xhigh",
		UserText:        "hello",
	}, "openai:gpt-5")
	data, ok := jsonx.AsObject(withEffort.Val("data"))
	if !ok || data == nil {
		t.Fatalf("missing data object: %s", jsonx.Marshal(withEffort))
	}
	if got := data.Val("reasoningEffort"); got != "xhigh" {
		t.Fatalf("frame reasoningEffort = %v, want xhigh", got)
	}

	withoutEffort := botTurnFrame(bots.StartBotTurnOpts{
		ThreadID: "th_lane",
		BotID:    "bot_1",
		Source:   "team-bot",
	}, "openai:gpt-5")
	data2, _ := jsonx.AsObject(withoutEffort.Val("data"))
	if data2.Has("reasoningEffort") {
		t.Fatalf("empty effort should omit reasoningEffort, got %s", jsonx.Marshal(withoutEffort))
	}
}

func TestChannelBoundBotEffortPrecedence(t *testing.T) {
	ctx := context.Background()
	db, dir := openBotsServerTestDB(t)
	if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', '{"telegram":{"reasoningEffort":"low"},"feishu":{"reasoningEffort":"medium"}}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	reg := bots.NewRegistry(func() *sql.DB { return db }, dir)
	orch := bots.NewOrchestrator(reg)
	s := &Server{
		cfg:      Config{DataDir: dir},
		db:       db,
		Bots:     orch,
		Settings: &settings.Service{DB: func() *sql.DB { return db }},
	}

	str := func(v string) *string { return &v }
	if _, err := reg.EnsureDefaultBot(ctx, "th_main"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.UpdateBot(ctx, bots.DefaultBotID, bots.UpdateBotInput{ReasoningEffort: str("high")}); err != nil {
		t.Fatal(err)
	}
	arch, err := reg.CreateBot(ctx, bots.CreateBotInput{
		Name:            "Architect",
		Slug:            "architect",
		ReasoningEffort: str("xhigh"),
	})
	if err != nil {
		t.Fatal(err)
	}
	helper, err := reg.CreateBot(ctx, bots.CreateBotInput{
		Name: "Helper",
		Slug: "helper",
	})
	if err != nil {
		t.Fatal(err)
	}
	archDM := "th_arch_dm"
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, 'Architect', ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		archDM, `{"botDm":{"botId":"`+arch.ID+`","slug":"architect"}}`); err != nil {
		t.Fatal(err)
	}

	send := func(src, botID string, effort any) turnprep.EnteredSend {
		return turnprep.EnteredSend{
			Model:  "openai:gpt-5",
			Effort: effort,
			BotID:  botID,
			Facts:  nodebridge.TurnEnteredFacts{Source: src, HasSource: true},
		}
	}

	// 1. Explicit per-turn effort always wins.
	e := send("telegram", arch.ID, "off")
	if set, why := s.idleChannelEffort(ctx, &e); why != "" || set || e.Effort != "off" {
		t.Fatalf("explicit effort: set=%v effort=%v why=%q", set, e.Effort, why)
	}

	// 2. Dedicated bound bot (by e.BotID) beats global channel effort.
	e = send("telegram", arch.ID, nil)
	if set, why := s.idleChannelEffort(ctx, &e); why != "" || !set || e.Effort != "xhigh" {
		t.Fatalf("bound bot by BotID: set=%v effort=%v why=%q, want xhigh", set, e.Effort, why)
	}

	// 3. Dedicated bound bot resolved via DM threadID (no BotID on frame) beats global channel effort.
	e = send("feishu", "", nil)
	if set, why := s.idleChannelEffort(ctx, &e, archDM); why != "" || !set || e.Effort != "xhigh" {
		t.Fatalf("bound bot by threadID: set=%v effort=%v why=%q, want xhigh", set, e.Effort, why)
	}

	// 4. Dedicated bot with unset reasoningEffort falls back to channel global effort.
	e = send("telegram", helper.ID, nil)
	if set, why := s.idleChannelEffort(ctx, &e); why != "" || !set || e.Effort != "low" {
		t.Fatalf("unset bot fallback: set=%v effort=%v why=%q, want low", set, e.Effort, why)
	}

	// 5. Default Alma bot still respects Settings -> Channels -> Reasoning effort.
	e = send("telegram", bots.DefaultBotID, nil)
	if set, why := s.idleChannelEffort(ctx, &e); why != "" || !set || e.Effort != "low" {
		t.Fatalf("default Alma channel turn: set=%v effort=%v why=%q, want low", set, e.Effort, why)
	}

	// 6. Dedicated bot works even when s.Settings is nil.
	sNoSettings := &Server{cfg: Config{DataDir: dir}, db: db, Bots: orch}
	e = send("feishu", arch.ID, nil)
	if set, why := sNoSettings.idleChannelEffort(ctx, &e); why != "" || !set || e.Effort != "xhigh" {
		t.Fatalf("bound bot without settings: set=%v effort=%v why=%q, want xhigh", set, e.Effort, why)
	}
}

func TestPersonalDispatchEffort(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"off":        "off",
		"minimal":    "low",
		"MINIMAL":    "low",
		"low":        "low",
		"medium":     "medium",
		"high":       "high",
		"xhigh":      "xhigh",
		"max":        "max",
		"ultra":      "ultra",
		"persistent": "persistent",
	}
	for in, want := range cases {
		if got := personalDispatchEffort(in); got != want {
			t.Errorf("personalDispatchEffort(%q) = %q, want %q", in, got, want)
		}
	}
}
