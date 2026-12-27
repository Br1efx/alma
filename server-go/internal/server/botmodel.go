package server

import (
	"context"
	"database/sql"
	"log"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// botModelToChat puts the model and effort a person just chose for a bot on
// the chat they have with it: its chat keeps a model of its own, from the
// day it was made, so the bot went on answering with the one before
// (Discord: aike888). A room asks the bot itself (botTurnModel).
func (s *Server) botModelToChat(ctx context.Context, before, after *bots.BotProfile) {
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	chat := str(after.DmThreadID)
	if after.IsDefault {
		if a := s.ensurePersonalAgentForBots(); a != nil {
			chat = a.MainThreadID(ctx)
		}
	}
	db := s.DB()
	if s.botThreads == nil || db == nil || chat == "" {
		return
	}
	modelOf := func(b *bots.BotProfile) string {
		if m := str(b.Model); m != "" {
			return qualifyBotModel(ctx, db, m)
		}
		return s.defaultModelForBots(ctx)
	}
	model := modelOf(after)
	if model == modelOf(before) {
		model = ""
	}
	beforeEffort := str(before.ReasoningEffort)
	afterEffort := str(after.ReasoningEffort)
	if beforeEffort != "" && afterEffort == "" {
		set := jsonx.NewObject()
		if model != "" {
			set.Set("model", model)
		}
		set.Set("reasoningEffort", nil)
		var row *jsonx.Object
		err := threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
			var err error
			row, err = threadshttp.UpdateThread(tx, chat, set, true)
			return err
		})
		if err != nil {
			log.Printf("[bots] %s: its chat stays on its effort: %v", after.Slug, err)
			return
		}
		if row != nil && s.botThreads.ThreadSync != nil {
			_ = s.botThreads.ThreadSync(ctx, "thread_updated", row)
		}
		return
	}
	effort := afterEffort
	if effort == beforeEffort {
		effort = ""
	}
	if err := s.botThreads.SetModel(ctx, chat, model, effort); err != nil {
		log.Printf("[bots] %s: its chat stays on its model: %v", after.Slug, err)
	}
}
