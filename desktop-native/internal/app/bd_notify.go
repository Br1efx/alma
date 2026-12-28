package app

// bd_notify.go implements the three-layer board follow-up / chat reporting /
// system notification policy on desktop-native:
//   - global defaults in Settings -> General (general.boardFollowMode,
//     general.boardFollowBotId, general.boardReportMode, general.boardNotifyMode)
//   - board & card dialog controls splitting Follow-up Owner / Chat Reporting /
//     System Notifications
//   - hard desktop notification gate (bdMutesHerdr) wired into hdsAlert.

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	bdDefaultFollowModePath  = "general.boardFollowMode"
	bdDefaultFollowBotIDPath = "general.boardFollowBotId"
	bdDefaultReportModePath  = "general.boardReportMode"
	bdDefaultNotifyModePath  = "general.boardNotifyMode"

	bdFollowInherit  = ""
	bdFollowOff      = "off"
	bdFollowPersonal = "personal"
	bdFollowBot      = "bot"

	bdReportInherit = ""
	bdReportPerCard = "per_card"
	bdReportBatch   = "batch"
	bdReportSilent  = "silent"

	bdNotifyInherit         = ""
	bdNotifyAll             = "all"
	bdNotifyBlockedAndBatch = "blocked_and_batch"
	bdNotifyOff             = "off"
)

func init() {
	settingsDefaults[bdDefaultFollowModePath] = bdFollowOff
	settingsDefaults[bdDefaultFollowBotIDPath] = ""
	settingsDefaults[bdDefaultReportModePath] = bdReportPerCard
	settingsDefaults[bdDefaultNotifyModePath] = bdNotifyAll
}

type bdEffectivePolicy struct {
	FollowMode   string `json:"followMode"`
	FollowBotID  string `json:"followBotId,omitempty"`
	ReportMode   string `json:"reportMode"`
	NotifyMode   string `json:"notifyMode"`
	FollowSource string `json:"followSource,omitempty"`
	ReportSource string `json:"reportSource,omitempty"`
	NotifySource string `json:"notifySource,omitempty"`
}

type bdPanePolicy struct {
	CardID       string `json:"cardId"`
	FollowMode   string `json:"followMode"`
	ReportMode   string `json:"reportMode"`
	NotifyMode   string `json:"notifyMode"`
	BatchSettled bool   `json:"batchSettled"`
}

// bdNotifyMuted applies the desktop notification hard gate for a board card.
//   - "off": always muted
//   - "blocked_and_batch": muted unless the card needs user attention or the batch settled
//   - "all": never muted by board policy
func bdNotifyMuted(notifyMode string, needsYou, batchSettled bool) bool {
	switch strings.ToLower(strings.TrimSpace(notifyMode)) {
	case bdNotifyOff:
		return true
	case bdNotifyBlockedAndBatch:
		return !(needsYou || batchSettled)
	default:
		return false
	}
}

func (a *App) bdGlobalFollowMode() string {
	v, _ := a.settingAt(bdDefaultFollowModePath).(string)
	switch strings.ToLower(strings.TrimSpace(v)) {
	case bdFollowPersonal:
		return bdFollowPersonal
	case bdFollowBot:
		if a.bdGlobalFollowBotID() != "" {
			return bdFollowBot
		}
	}
	return bdFollowOff
}

func (a *App) bdGlobalFollowBotID() string {
	v, _ := a.settingAt(bdDefaultFollowBotIDPath).(string)
	return strings.TrimSpace(v)
}

func (a *App) bdGlobalReportMode() string {
	v, _ := a.settingAt(bdDefaultReportModePath).(string)
	switch strings.ToLower(strings.TrimSpace(v)) {
	case bdReportBatch, bdReportSilent:
		return strings.ToLower(strings.TrimSpace(v))
	default:
		return bdReportPerCard
	}
}

func (a *App) bdGlobalNotifyMode() string {
	v, _ := a.settingAt(bdDefaultNotifyModePath).(string)
	switch strings.ToLower(strings.TrimSpace(v)) {
	case bdNotifyBlockedAndBatch, bdNotifyOff:
		return strings.ToLower(strings.TrimSpace(v))
	default:
		return bdNotifyAll
	}
}

// bdMutesHerdr reports whether a desktop notification for a herdr pane owned
// by a board card is suppressed by its effective notifyMode policy.
func (a *App) bdMutesHerdr(hostID, paneID string, needsYou bool) bool {
	if paneID == "" {
		return false
	}
	if hostID == "" {
		hostID = herdr.LocalHostID
	}
	st := a.bd.by[hostID]
	if st == nil {
		return false
	}
	for i := range st.boards {
		if pp, ok := st.boards[i].PanePolicies[paneID]; ok {
			return bdNotifyMuted(pp.NotifyMode, needsYou, pp.BatchSettled)
		}
	}
	for i := range st.cards {
		cd := &st.cards[i]
		if cd.Chat == nil || cd.Chat.PaneID != paneID {
			continue
		}
		mode := ""
		if cd.EffectivePolicy != nil && cd.EffectivePolicy.NotifyMode != "" {
			mode = cd.EffectivePolicy.NotifyMode
		} else if cd.NotifyMode != "" {
			mode = cd.NotifyMode
		}
		var bd *bdBoard
		for j := range st.boards {
			if st.boards[j].ID == cd.BoardID {
				bd = &st.boards[j]
				break
			}
		}
		if mode == "" && bd != nil {
			if bd.EffectivePolicy != nil && bd.EffectivePolicy.NotifyMode != "" {
				mode = bd.EffectivePolicy.NotifyMode
			} else if bd.NotifyMode != "" {
				mode = bd.NotifyMode
			}
		}
		if mode == "" {
			mode = a.bdGlobalNotifyMode()
		}
		settled := true
		if bd != nil {
			settled = bd.Counts.Doing == 0 && !(bd.Parallel > 0 && bd.Counts.Todo > 0)
		}
		return bdNotifyMuted(mode, needsYou, settled)
	}
	return false
}

// ---- Labels & option helpers ----

func bdFollowModeLabel(mode string) string {
	switch mode {
	case bdFollowPersonal:
		return i18n.T("board.policy.followPersonal", "Personal agent")
	case bdFollowBot:
		return i18n.T("board.policy.followBot", "Bot")
	case bdFollowOff:
		return i18n.T("board.policy.followOff", "Off")
	default:
		return i18n.T("board.policy.inheritGlobal", "Global default")
	}
}

func bdReportModeLabel(mode string) string {
	switch mode {
	case bdReportBatch:
		return i18n.T("board.policy.reportBatch", "Batch summary")
	case bdReportSilent:
		return i18n.T("board.policy.reportSilent", "Background only")
	case bdReportPerCard:
		return i18n.T("board.policy.reportPerCard", "Per card")
	default:
		return i18n.T("board.policy.inheritGlobal", "Global default")
	}
}

func bdNotifyModeLabel(mode string) string {
	switch mode {
	case bdNotifyBlockedAndBatch:
		return i18n.T("board.policy.notifyBlockedAndBatch", "Blocked & batch")
	case bdNotifyOff:
		return i18n.T("board.policy.notifyOff", "Off")
	case bdNotifyAll:
		return i18n.T("board.policy.notifyAll", "On")
	default:
		return i18n.T("board.policy.inheritGlobal", "Global default")
	}
}

func (a *App) bdBotDisplayName(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	for _, b := range a.bots.bots {
		if b.ID == id || b.Slug == id {
			if strings.TrimSpace(b.Name) != "" {
				return b.Name
			}
			return b.ID
		}
	}
	return id
}

func (a *App) bdBotOptions(cur string) []selOpt {
	if !a.bots.loaded && !a.bots.loading {
		a.botsRefresh()
	}
	var opts []selOpt
	seen := map[string]bool{}
	for _, b := range a.bots.bots {
		if b.IsDefault || b.ID == "" {
			continue
		}
		label := strings.TrimSpace(b.Name)
		if label == "" {
			label = b.ID
		}
		opts = append(opts, selOpt{value: b.ID, label: label})
		seen[b.ID] = true
		if b.Slug != "" {
			seen[b.Slug] = true
		}
	}
	cur = strings.TrimSpace(cur)
	if cur != "" && !seen[cur] {
		opts = append(opts, selOpt{value: cur, label: cur})
	}
	if len(opts) == 0 {
		opts = append(opts, selOpt{value: "", label: i18n.T("board.policy.noBots", "No bots yet")})
	}
	return opts
}

// ---- Settings -> General: Global Board Default Policy Rows ----

func (a *App) bdGlobalPolicyRows(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T

	followOpts := []selOpt{
		{bdFollowOff, T("board.policy.followOff", "Off")},
		{bdFollowPersonal, T("board.policy.followPersonal", "Personal agent")},
		{bdFollowBot, T("board.policy.followBotSpecific", "Specific bot")},
	}
	followVal := s.str(bdDefaultFollowModePath)
	if followVal == "" {
		followVal = bdFollowOff
	}
	a2Mark(c, p, "settings-general-board-follow-mode", sRowOf(c.Key("board-follow-mode"), p, sRowSpec{
		title: T("herdr.notify.boardFollowMode", "Board default follow-up"),
		desc:  T("herdr.notify.boardFollowModeDesc", "Who watches board progress and accepts cards in the background"),
		reset: s.resetFor(bdDefaultFollowModePath),
		control: func() {
			if v, ok := s.rowSelect(c, p, "board-follow-mode", followVal, followOpts); ok {
				s.set(bdDefaultFollowModePath, v)
				if v != bdFollowBot {
					s.set(bdDefaultFollowBotIDPath, "")
				} else if s.str(bdDefaultFollowBotIDPath) == "" {
					if opts := a.bdBotOptions(""); len(opts) > 0 && opts[0].value != "" {
						s.set(bdDefaultFollowBotIDPath, opts[0].value)
					}
				}
			}
		},
	}))

	if followVal == bdFollowBot {
		botVal := s.str(bdDefaultFollowBotIDPath)
		botOpts := a.bdBotOptions(botVal)
		a2Mark(c, p, "settings-general-board-follow-bot", sRowOf(c.Key("board-follow-bot"), p, sRowSpec{
			title: T("herdr.notify.boardFollowBot", "Board follow-up bot"),
			desc:  T("herdr.notify.boardFollowBotDesc", "Bot that monitors boards and follows up on cards by default"),
			reset: s.resetFor(bdDefaultFollowBotIDPath),
			control: func() {
				if v, ok := s.rowSelect(c, p, "board-follow-bot", botVal, botOpts); ok {
					s.set(bdDefaultFollowBotIDPath, v)
				}
			},
		}))
	}

	reportOpts := []selOpt{
		{bdReportPerCard, T("board.policy.reportPerCard", "Per card")},
		{bdReportBatch, T("board.policy.reportBatch", "Batch summary")},
		{bdReportSilent, T("board.policy.reportSilent", "Background only")},
	}
	reportVal := s.str(bdDefaultReportModePath)
	if reportVal == "" {
		reportVal = bdReportPerCard
	}
	a2Mark(c, p, "settings-general-board-report-mode", sRowOf(c.Key("board-report-mode"), p, sRowSpec{
		title: T("herdr.notify.boardReportMode", "Board default chat reporting"),
		desc:  T("herdr.notify.boardReportModeDesc", "How often the follow-up agent or bot reports progress in chat"),
		reset: s.resetFor(bdDefaultReportModePath),
		control: func() {
			if v, ok := s.rowSelect(c, p, "board-report-mode", reportVal, reportOpts); ok {
				s.set(bdDefaultReportModePath, v)
			}
		},
	}))

	notifyOpts := []selOpt{
		{bdNotifyAll, T("board.policy.notifyAll", "On")},
		{bdNotifyBlockedAndBatch, T("board.policy.notifyBlockedAndBatch", "Blocked & batch")},
		{bdNotifyOff, T("board.policy.notifyOff", "Off")},
	}
	notifyVal := s.str(bdDefaultNotifyModePath)
	if notifyVal == "" {
		notifyVal = bdNotifyAll
	}
	a2Mark(c, p, "settings-general-board-notify-mode", sRowOf(c.Key("board-notify-mode"), p, sRowSpec{
		title: T("herdr.notify.boardNotifyMode", "Board default notifications"),
		desc:  T("herdr.notify.boardNotifyModeDesc", "System popups and phone pushes for board cards"),
		reset: s.resetFor(bdDefaultNotifyModePath),
		control: func() {
			if v, ok := s.rowSelect(c, p, "board-notify-mode", notifyVal, notifyOpts); ok {
				s.set(bdDefaultNotifyModePath, v)
			}
		},
	}))
}

// ---- Board & Card Dialog Policy Controls ----

type bdPolicyChip struct {
	val, label string
}

func bdPolicyChips(c *ui.Context, p *theme.Palette, key, title, hint string, v *string, chips []bdPolicyChip) {
	ui.Column(c.Key(key)).FillWidth().Gap(4.875).Children(func() {
		bdFieldLabel(c, p, title)
		ui.Row(c).Gap(4.875).Wrap().Children(func() {
			for _, ch := range chips {
				ch := ch
				on := *v == ch.val
				b := ui.ButtonBase(c.Key(key+":"+ch.val)).Height(22.75).Padding(0, 8.125).Radius(radiusMd).AlignItems(ui.Center).Label(ch.label)
				fg := p.MutedForeground
				if on {
					b.Border(1, p.Primary.Alpha(0.6)).Background(p.Primary.Alpha(0.1))
					fg = p.Foreground
				} else {
					b.Border(1, p.Border)
					if b.Hovered() {
						fg = p.Foreground
					}
				}
				b.Transition(colorFade(hoverDuration))
				fg = fadeColor(b, fgKey{}, fg, hoverDuration)
				b.Children(func() {
					ui.Text(c, ch.label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
				})
				if b.Clicked() {
					*v = ch.val
				}
			}
		})
		if hint != "" {
			ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Start)
		}
	})
}

func (a *App) bdPolicyFields(c *ui.Context, p *theme.Palette, keyPrefix string, f *bdForm, bd *bdBoard, card bool) {
	T := i18n.T
	inheritLabel := T("board.policy.inheritGlobal", "Global default")
	if card {
		inheritLabel = T("board.policy.inheritBoard", "Same as board")
	}

	// Inherited hint calculation
	parentFollow := a.bdGlobalFollowMode()
	parentFollowBot := a.bdGlobalFollowBotID()
	parentReport := a.bdGlobalReportMode()
	parentNotify := a.bdGlobalNotifyMode()
	if card && bd != nil {
		if bd.EffectivePolicy != nil {
			if bd.EffectivePolicy.FollowMode != "" {
				parentFollow = bd.EffectivePolicy.FollowMode
				parentFollowBot = bd.EffectivePolicy.FollowBotID
			}
			if bd.EffectivePolicy.ReportMode != "" {
				parentReport = bd.EffectivePolicy.ReportMode
			}
			if bd.EffectivePolicy.NotifyMode != "" {
				parentNotify = bd.EffectivePolicy.NotifyMode
			}
		} else {
			if bd.FollowMode != "" {
				parentFollow = bd.FollowMode
				parentFollowBot = bd.FollowBotID
			} else if bd.Follow {
				parentFollow = bdFollowPersonal
				parentFollowBot = ""
			}
			if bd.ReportMode != "" {
				parentReport = bd.ReportMode
			}
			if bd.NotifyMode != "" {
				parentNotify = bd.NotifyMode
			}
		}
	}

	followHint := ""
	if f.followMode == bdFollowInherit {
		resolved := bdFollowModeLabel(parentFollow)
		if parentFollow == bdFollowBot && parentFollowBot != "" {
			resolved = fmt.Sprintf("%s (%s)", resolved, a.bdBotDisplayName(parentFollowBot))
		}
		followHint = T("board.policy.currently", "Currently: {{value}}", "value", resolved)
	}
	prevFollow := f.followMode
	bdPolicyChips(c, p, keyPrefix+"-follow", T("board.policy.followOwner", "Follow-up owner"), followHint, &f.followMode, []bdPolicyChip{
		{bdFollowInherit, inheritLabel},
		{bdFollowOff, T("board.policy.followOff", "Off")},
		{bdFollowPersonal, T("board.policy.followPersonal", "Personal agent")},
		{bdFollowBot, T("board.policy.followBot", "Bot")},
	})
	if f.followMode != prevFollow {
		if f.followMode != bdFollowBot {
			f.followBotID = ""
		} else if f.followBotID == "" {
			if opts := a.bdBotOptions(""); len(opts) > 0 && opts[0].value != "" {
				f.followBotID = opts[0].value
			}
		}
	}

	if f.followMode == bdFollowBot {
		botOpts := a.bdBotOptions(f.followBotID)
		var botChips []bdPolicyChip
		for _, o := range botOpts {
			if o.value == "" {
				continue
			}
			botChips = append(botChips, bdPolicyChip{val: o.value, label: o.label})
		}
		if len(botChips) > 0 {
			bdPolicyChips(c, p, keyPrefix+"-follow-bot", T("board.policy.chooseBot", "Responsible bot"), "", &f.followBotID, botChips)
		} else {
			ui.Column(c.Key(keyPrefix + "-follow-bot-in")).FillWidth().Gap(4.875).Children(func() {
				bdFieldLabel(c, p, T("board.policy.chooseBot", "Responsible bot"))
				g3Input(c.Key(keyPrefix+"-follow-bot-txt"), p, &f.followBotID, T("board.policy.botIdPlaceholder", "Bot ID or slug"))
			})
		}
	}

	reportHint := ""
	if f.reportMode == bdReportInherit {
		reportHint = T("board.policy.currently", "Currently: {{value}}", "value", bdReportModeLabel(parentReport))
	}
	bdPolicyChips(c, p, keyPrefix+"-report", T("board.policy.chatReport", "Chat reporting"), reportHint, &f.reportMode, []bdPolicyChip{
		{bdReportInherit, inheritLabel},
		{bdReportPerCard, T("board.policy.reportPerCard", "Per card")},
		{bdReportBatch, T("board.policy.reportBatch", "Batch summary")},
		{bdReportSilent, T("board.policy.reportSilent", "Background only")},
	})

	notifyHint := ""
	if f.notifyMode == bdNotifyInherit {
		notifyHint = T("board.policy.currently", "Currently: {{value}}", "value", bdNotifyModeLabel(parentNotify))
	}
	bdPolicyChips(c, p, keyPrefix+"-notify", T("board.policy.systemNotify", "System notifications"), notifyHint, &f.notifyMode, []bdPolicyChip{
		{bdNotifyInherit, inheritLabel},
		{bdNotifyAll, T("board.policy.notifyAll", "On")},
		{bdNotifyBlockedAndBatch, T("board.policy.notifyBlockedAndBatch", "Blocked & batch")},
		{bdNotifyOff, T("board.policy.notifyOff", "Off")},
	})
}
