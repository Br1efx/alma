package bots

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }

func TestBotReasoningEffortValidation(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	if _, err := reg.EnsureDefaultBot(ctx, "th_main"); err != nil {
		t.Fatal(err)
	}

	valid := []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	for _, eff := range valid {
		b, err := reg.CreateBot(ctx, CreateBotInput{
			Name:            "Bot " + eff,
			Slug:            "bot-" + eff,
			ReasoningEffort: strPtr(" " + eff + " "),
		})
		if err != nil {
			t.Fatalf("CreateBot(%q): %v", eff, err)
		}
		if b.ReasoningEffort == nil || *b.ReasoningEffort != eff {
			t.Fatalf("CreateBot(%q) stored %v, want %q", eff, b.ReasoningEffort, eff)
		}
	}

	// Case-insensitive normalization on update and clear back to nil.
	b, err := reg.UpdateBot(ctx, "bot-high", UpdateBotInput{ReasoningEffort: strPtr("ULTRA")})
	if err != nil {
		t.Fatalf("UpdateBot(ULTRA): %v", err)
	}
	if b.ReasoningEffort == nil || *b.ReasoningEffort != "ultra" {
		t.Fatalf("UpdateBot(ULTRA) stored %v, want ultra", b.ReasoningEffort)
	}
	b, err = reg.UpdateBot(ctx, "bot-high", UpdateBotInput{ClearEffort: true})
	if err != nil {
		t.Fatalf("UpdateBot(ClearEffort): %v", err)
	}
	if b.ReasoningEffort != nil {
		t.Fatalf("UpdateBot(ClearEffort) stored %v, want nil", *b.ReasoningEffort)
	}

	// Invalid reasoningEffort returns HTTP 400 on both create and update.
	if _, err := reg.CreateBot(ctx, CreateBotInput{
		Name:            "Bad",
		Slug:            "bad-eff",
		ReasoningEffort: strPtr("bogus"),
	}); err == nil {
		t.Fatal("expected CreateBot to reject invalid reasoningEffort")
	} else {
		var be *Error
		if !errors.As(err, &be) || be.Status != 400 {
			t.Fatalf("CreateBot(bogus) error = %v, want 400 *Error", err)
		}
	}
	if _, err := reg.UpdateBot(ctx, "bot-low", UpdateBotInput{ReasoningEffort: strPtr("bogus")}); err == nil {
		t.Fatal("expected UpdateBot to reject invalid reasoningEffort")
	} else {
		var be *Error
		if !errors.As(err, &be) || be.Status != 400 {
			t.Fatalf("UpdateBot(bogus) error = %v, want 400 *Error", err)
		}
	}

	// CreateBotFromTemplate forwards overrides.ReasoningEffort.
	fromTpl, err := reg.CreateBotFromTemplate(ctx, "developer", CreateBotInput{
		Slug:            "dev-eff",
		ReasoningEffort: strPtr("minimal"),
	})
	if err != nil {
		t.Fatalf("CreateBotFromTemplate: %v", err)
	}
	if fromTpl.ReasoningEffort == nil || *fromTpl.ReasoningEffort != "minimal" {
		t.Fatalf("CreateBotFromTemplate stored %v, want minimal", fromTpl.ReasoningEffort)
	}
}

func TestBotRoomAndTeamTurnPropagateReasoningEffort(t *testing.T) {
	g := newGroupFixture(t)
	if _, err := g.orch.Registry.UpdateBot(g.ctx, g.des.ID, UpdateBotInput{ReasoningEffort: strPtr("xhigh")}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.orch.Registry.UpdateBot(g.ctx, g.dev.ID, UpdateBotInput{ReasoningEffort: strPtr("off")}); err != nil {
		t.Fatal(err)
	}

	g.host.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		return "done by " + opts.BotID, ""
	}
	g.owner(t, "@designer @developer check this")
	if !roomsIdle(g.orch, 3*time.Second) {
		t.Fatal("room did not settle")
	}

	got := map[string]string{}
	for _, turn := range g.turns() {
		got[turn.BotID] = turn.ReasoningEffort
	}
	if got[g.des.ID] != "xhigh" {
		t.Fatalf("designer room turn ReasoningEffort = %q, want xhigh (turns=%+v)", got[g.des.ID], g.turns())
	}
	if got[g.dev.ID] != "off" {
		t.Fatalf("developer room turn ReasoningEffort = %q, want off (turns=%+v)", got[g.dev.ID], g.turns())
	}

	// Team channel turns also carry the bot's reasoningEffort.
	teamThread := "team_eff_1"
	if _, err := g.orch.Registry.UpdateBot(g.ctx, g.des.ID, UpdateBotInput{ReasoningEffort: strPtr("ultra")}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.orch.Registry.JoinGroup(g.ctx, g.des.ID, JoinGroupInput{
		TargetKind: "team_channel",
		Platform:   "team",
		TargetID:   teamThread,
		Mode:       "on_mention",
	}); err != nil {
		t.Fatal(err)
	}
	g.host.mu.Lock()
	g.host.startedTurns = nil
	g.host.mu.Unlock()

	g.orch.HandleTeamChannelPost(g.ctx, TeamChannelPostOpts{
		ThreadID:   teamThread,
		Text:       "@designer review the team channel note",
		AuthorName: "Alice",
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(g.turns()) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	turns := g.turns()
	if len(turns) == 0 {
		t.Fatal("expected team channel turn to start")
	}
	if turns[0].Source != "team-bot" || turns[0].ReasoningEffort != "ultra" {
		t.Fatalf("team turn = %+v, want source=team-bot ReasoningEffort=ultra", turns[0])
	}
}

func TestBotGoalDispatchPropagatesReasoningEffort(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	orch := NewOrchestrator(reg)
	host := &fakeHost{db: db, orch: orch}
	orch.Attach(host)

	if _, err := reg.EnsureDefaultBot(ctx, "th_main"); err != nil {
		t.Fatal(err)
	}
	arch, err := reg.CreateBot(ctx, CreateBotInput{
		Name:            "Architect",
		Slug:            "architect",
		Model:           strPtr("openai:gpt-5"),
		ReasoningEffort: strPtr("persistent"),
	})
	if err != nil {
		t.Fatal(err)
	}
	scribe, err := reg.CreateBot(ctx, CreateBotInput{
		Name:            "Scribe",
		Slug:            "scribe",
		Model:           strPtr("openai:gpt-5-mini"),
		ReasoningEffort: strPtr("off"),
	})
	if err != nil {
		t.Fatal(err)
	}

	roomID := "room_goal_effort"
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES (?, 'Goal Room', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bot_rooms (thread_id, title, mode, created_at, updated_at) VALUES (?, 'Goal Room', 'group', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := orch.Goals.UpsertGoal(ctx, roomID, UpsertGoalInput{
		Title:     "Ship feature",
		Objective: "Design and document",
		Status:    "executing",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orch.Goals.AddTask(ctx, roomID, AddGoalTaskInput{Title: "Design", OwnerBotID: arch.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := orch.Goals.AddTask(ctx, roomID, AddGoalTaskInput{Title: "Notes", OwnerBotID: scribe.ID}); err != nil {
		t.Fatal(err)
	}

	dispatched := orch.DispatchReadyGoalTasks(ctx, roomID)
	if len(dispatched) != 2 {
		t.Fatalf("dispatched %d tasks, want 2", len(dispatched))
	}
	byBot := map[string]DispatchGoalTaskInput{}
	for _, d := range host.dispatched {
		byBot[d.BotID] = d
	}
	if byBot[arch.ID].ReasoningEffort != "persistent" {
		t.Fatalf("architect dispatch ReasoningEffort = %q, want persistent", byBot[arch.ID].ReasoningEffort)
	}
	if byBot[scribe.ID].ReasoningEffort != "off" {
		t.Fatalf("scribe dispatch ReasoningEffort = %q, want off", byBot[scribe.ID].ReasoningEffort)
	}
}
