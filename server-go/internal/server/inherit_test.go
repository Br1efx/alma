package server

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

func TestSavedTurnSettingsPreservesReasoningEffortAndFastMode(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "chat_threads.db")
	if _, err := schema.Migrate(ctx, dbPath); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := "2026-12-27T00:00:00Z"
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, tools, reasoning_effort, fast_mode, created_at, updated_at) VALUES
		('t_full', 'Full', '["Bash","Read"]', 'high', 1, ?, ?),
		('t_notools', 'NoTools', NULL, 'xhigh', 0, ?, ?),
		('t_empty', 'Empty', NULL, NULL, NULL, ?, ?)`,
		now, now, now, now, now, now); err != nil {
		t.Fatal(err)
	}

	// Fresh Server with empty in-memory interactive map (simulates post-restart).
	s := &Server{}

	// 1. Thread with tools, reasoning_effort, and fast_mode=1 restores all three.
	bg := turnprep.EnteredSend{}
	bg.Facts.HasSource, bg.Facts.Source = true, "background-resume"
	if inherited, why := s.inheritSettings(ctx, db, "t_full", &bg); !inherited || why != "" {
		t.Fatalf("t_full inheritSettings: inherited=%v why=%q", inherited, why)
	}
	if bg.Effort != "high" {
		t.Fatalf("t_full effort = %v, want high", bg.Effort)
	}
	if bg.FastMode != true {
		t.Fatalf("t_full fastMode = %v, want true", bg.FastMode)
	}
	if tools, ok := bg.ToolKeys.([]any); !ok || len(tools) != 2 {
		t.Fatalf("t_full tools = %#v, want [Bash Read]", bg.ToolKeys)
	}

	// interactiveTurnSettingsFor also surfaces effort and fastMode when tools are saved.
	got, found, why := s.interactiveTurnSettingsFor(ctx, db, "t_full")
	if !found || why != "" || got.effort != "high" || got.fast != true {
		t.Fatalf("interactiveTurnSettingsFor(t_full) = %+v found=%v why=%q", got, found, why)
	}

	// 2. Thread with NULL tools still restores reasoning_effort and fast_mode=false for server-started turns,
	//    while explicit values on the incoming turn take precedence.
	followup := turnprep.EnteredSend{}
	followup.Facts.HasSource, followup.Facts.Source = true, "personal-followup"
	if inherited, why := s.inheritSettings(ctx, db, "t_notools", &followup); !inherited || why != "" {
		t.Fatalf("t_notools inheritSettings: inherited=%v why=%q", inherited, why)
	}
	if followup.Effort != "xhigh" || followup.FastMode != false || followup.ToolKeys != nil {
		t.Fatalf("t_notools inherited = effort:%v fast:%v tools:%v", followup.Effort, followup.FastMode, followup.ToolKeys)
	}

	// interactiveTurnSettingsFor keeps found=false when toolKeys is absent so callers
	// that require a tool list (threadsend / lead) do not emit tools:null.
	if _, found, why := s.interactiveTurnSettingsFor(ctx, db, "t_notools"); found || why != "" {
		t.Fatalf("interactiveTurnSettingsFor(t_notools): found=%v why=%q, want false", found, why)
	}

	// Explicit effort/fastMode on the incoming turn are not overwritten.
	own := turnprep.EnteredSend{Effort: "low", FastMode: true}
	own.Facts.HasSource, own.Facts.Source = true, "recovery"
	if inherited, why := s.inheritSettings(ctx, db, "t_notools", &own); !inherited || why != "" {
		t.Fatalf("own inheritSettings: inherited=%v why=%q", inherited, why)
	}
	if own.Effort != "low" || own.FastMode != true {
		t.Fatalf("explicit settings overwritten: effort=%v fast=%v", own.Effort, own.FastMode)
	}

	// 3. Thread with nothing saved returns found=false.
	empty := turnprep.EnteredSend{}
	empty.Facts.HasSource, empty.Facts.Source = true, "goal"
	if inherited, why := s.inheritSettings(ctx, db, "t_empty", &empty); inherited || why != "" {
		t.Fatalf("t_empty inheritSettings: inherited=%v why=%q, want false", inherited, why)
	}
}
