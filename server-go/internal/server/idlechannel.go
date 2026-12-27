package server

import (
	"context"
	"strings"

	"github.com/yetone/alma/server-go/internal/turnprep"
)

// idleChannelEffort is the WS handler's reasoningEffort ??
// channelReasoningEffort(source, settings) for the idle driver's channel
// send (G220): a Telegram, Discord, WeChat, Feishu or Lark turn (G224)
// that names no effort runs on its bound non-default bot's reasoningEffort
// when set, else the channel's Settings → Channels → Reasoning effort.
// set: e.Effort was filled; why != "": the settings cannot be read.
func (s *Server) idleChannelEffort(ctx context.Context, e *turnprep.EnteredSend, threadID ...string) (set bool, why string) {
	if e.Effort != nil || !turnprep.ChannelEffortSource(e.Source()) {
		return false, ""
	}
	var tid string
	if len(threadID) > 0 {
		tid = threadID[0]
	}
	if s.Bots != nil && (tid != "" || e.BotID != "" || e.RoomThreadID != "") {
		if bot, _ := s.resolveTurnBot(ctx, tid, e.BotID, e.RoomThreadID); bot != nil && !bot.IsDefault && bot.ReasoningEffort != nil {
			if eff := strings.TrimSpace(*bot.ReasoningEffort); eff != "" {
				e.Effort = eff
				return true, ""
			}
		}
	}
	if s.Settings == nil {
		return false, ""
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return false, "settings: " + err.Error()
	}
	if eff := turnprep.ChannelEffort(e.Source(), st); eff != nil {
		e.Effort = eff
		return true, ""
	}
	return false, ""
}
