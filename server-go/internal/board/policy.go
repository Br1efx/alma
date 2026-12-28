package board

// policy.go decouples board background follow-up, chat reporting cadence, and
// system/push notifications across three layers:
//   1. Global defaults (Settings -> general.boardFollowMode/boardFollowBotId/boardReportMode/boardNotifyMode)
//   2. Per-board overrides (Board.FollowMode/FollowBotID/ReportMode/NotifyMode)
//   3. Per-card overrides (Card.FollowMode/FollowBotID/ReportMode/NotifyMode)
//
// Legacy Board.Follow (bool) stays supported: a board with Follow == true and
// no explicit FollowMode resolves as followMode="personal".

import (
	"fmt"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// Follow modes (background follow-up owner).
	FollowInherit  = ""
	FollowOff      = "off"
	FollowPersonal = "personal"
	FollowBot      = "bot"

	// Chat reporting modes (how/when the follower talks in the user's chat).
	ReportInherit = ""
	ReportPerCard = "per_card"
	ReportBatch   = "batch"
	ReportSilent  = "silent"

	// System / desktop & phone notification modes.
	NotifyInherit         = ""
	NotifyAll             = "all"
	NotifyBlockedAndBatch = "blocked_and_batch"
	NotifyOff             = "off"

	// Policy inheritance sources.
	SourceGlobal = "global"
	SourceBoard  = "board"
	SourceCard   = "card"
)

// Global settings keys under settings.general.
const (
	SettingBoardFollowMode  = "boardFollowMode"
	SettingBoardFollowBotID = "boardFollowBotId"
	SettingBoardReportMode  = "boardReportMode"
	SettingBoardNotifyMode  = "boardNotifyMode"
)

// Defaults is the global default board follow/report/notify policy.
type Defaults struct {
	FollowMode  string
	FollowBotID string
	ReportMode  string
	NotifyMode  string
}

// DefaultPolicy returns Alma's built-in defaults (backwards compatible).
func DefaultPolicy() Defaults {
	return Defaults{
		FollowMode: FollowOff,
		ReportMode: ReportPerCard,
		NotifyMode: NotifyAll,
	}
}

func validFollowMode(v string) bool {
	return v == FollowOff || v == FollowPersonal || v == FollowBot
}

func validReportMode(v string) bool {
	return v == ReportPerCard || v == ReportBatch || v == ReportSilent
}

func validNotifyMode(v string) bool {
	return v == NotifyAll || v == NotifyBlockedAndBatch || v == NotifyOff
}

// NormalizeDefaults sanitizes global defaults, falling back to DefaultPolicy.
func NormalizeDefaults(d Defaults) Defaults {
	out := DefaultPolicy()
	fm := strings.ToLower(trim(d.FollowMode))
	botID := trim(d.FollowBotID)
	if validFollowMode(fm) {
		if fm == FollowBot && botID == "" {
			// A bot mode with no bot id falls back to off rather than silently broken.
			out.FollowMode = FollowOff
		} else {
			out.FollowMode = fm
			if fm == FollowBot {
				out.FollowBotID = botID
			}
		}
	}
	if rm := strings.ToLower(trim(d.ReportMode)); validReportMode(rm) {
		out.ReportMode = rm
	}
	if nm := strings.ToLower(trim(d.NotifyMode)); validNotifyMode(nm) {
		out.NotifyMode = nm
	}
	return out
}

// DefaultsFromSettings extracts global board policy defaults from stored settings.
func DefaultsFromSettings(st *jsonx.Object) Defaults {
	if st == nil {
		return DefaultPolicy()
	}
	g, ok := jsonx.AsObject(st.Val("general"))
	if !ok {
		return DefaultPolicy()
	}
	return NormalizeDefaults(Defaults{
		FollowMode:  str(g, SettingBoardFollowMode),
		FollowBotID: str(g, SettingBoardFollowBotID),
		ReportMode:  str(g, SettingBoardReportMode),
		NotifyMode:  str(g, SettingBoardNotifyMode),
	})
}

// JSON renders Defaults for API responses.
func (d Defaults) JSON() *jsonx.Object {
	n := NormalizeDefaults(d)
	o := jsonx.NewRecord(4)
	o.Set("followMode", n.FollowMode)
	if n.FollowBotID != "" {
		o.Set("followBotId", n.FollowBotID)
	}
	o.Set("reportMode", n.ReportMode)
	o.Set("notifyMode", n.NotifyMode)
	return o
}

// EffectivePolicy is the resolved policy for a board or card after applying
// global defaults -> board override -> card override.
type EffectivePolicy struct {
	FollowMode   string
	FollowBotID  string
	ReportMode   string
	NotifyMode   string
	FollowSource string
	ReportSource string
	NotifySource string
}

// JSON renders EffectivePolicy for API / CLI consumption.
func (p EffectivePolicy) JSON() *jsonx.Object {
	o := jsonx.NewRecord(7)
	o.Set("followMode", p.FollowMode)
	if p.FollowBotID != "" {
		o.Set("followBotId", p.FollowBotID)
	}
	o.Set("reportMode", p.ReportMode)
	o.Set("notifyMode", p.NotifyMode)
	o.Set("followSource", p.FollowSource)
	o.Set("reportSource", p.ReportSource)
	o.Set("notifySource", p.NotifySource)
	return o
}

// FollowLabel returns "off", "personal", or "bot:<id>".
func (p EffectivePolicy) FollowLabel() string {
	if p.FollowMode == FollowBot && p.FollowBotID != "" {
		return "bot:" + p.FollowBotID
	}
	return p.FollowMode
}

// PromptSummary renders a compact single-line summary for agent/bot prompts.
func (p EffectivePolicy) PromptSummary() string {
	return fmt.Sprintf("follow=%s (%s), report=%s (%s), notify=%s (%s)",
		p.FollowLabel(), p.FollowSource,
		p.ReportMode, p.ReportSource,
		p.NotifyMode, p.NotifySource)
}

// NotifyAllowed implements the hard gate for desktop & phone notifications.
//   - "all": always allowed
//   - "blocked_and_batch": allowed only when the card needs user attention or the board batch settled
//   - "off": always suppressed
func (p EffectivePolicy) NotifyAllowed(needsYou, batchSettled bool) bool {
	return NotifyAllowed(p.NotifyMode, needsYou, batchSettled)
}

// NotifyAllowed evaluates a notifyMode string against needsYou and batchSettled.
func NotifyAllowed(notifyMode string, needsYou, batchSettled bool) bool {
	switch strings.ToLower(trim(notifyMode)) {
	case NotifyOff:
		return false
	case NotifyBlockedAndBatch:
		return needsYou || batchSettled
	default:
		return true
	}
}

// ResolveBoardPolicy merges global defaults with a board's overrides.
func ResolveBoardPolicy(global Defaults, b *Board) EffectivePolicy {
	g := NormalizeDefaults(global)
	p := EffectivePolicy{
		FollowMode:   g.FollowMode,
		FollowBotID:  g.FollowBotID,
		ReportMode:   g.ReportMode,
		NotifyMode:   g.NotifyMode,
		FollowSource: SourceGlobal,
		ReportSource: SourceGlobal,
		NotifySource: SourceGlobal,
	}
	if b == nil {
		return p
	}
	fm := strings.ToLower(trim(b.FollowMode))
	switch {
	case fm == FollowBot && trim(b.FollowBotID) != "":
		p.FollowMode = FollowBot
		p.FollowBotID = trim(b.FollowBotID)
		p.FollowSource = SourceBoard
	case fm == FollowPersonal:
		p.FollowMode = FollowPersonal
		p.FollowBotID = ""
		p.FollowSource = SourceBoard
	case fm == FollowOff:
		p.FollowMode = FollowOff
		p.FollowBotID = ""
		p.FollowSource = SourceBoard
	case fm == "" && b.Follow:
		// Legacy board with follow: true and no explicit followMode.
		p.FollowMode = FollowPersonal
		p.FollowBotID = ""
		p.FollowSource = SourceBoard
	}
	if rm := strings.ToLower(trim(b.ReportMode)); validReportMode(rm) {
		p.ReportMode = rm
		p.ReportSource = SourceBoard
	}
	if nm := strings.ToLower(trim(b.NotifyMode)); validNotifyMode(nm) {
		p.NotifyMode = nm
		p.NotifySource = SourceBoard
	}
	return p
}

// ResolveCardPolicy merges global defaults -> board overrides -> card overrides.
func ResolveCardPolicy(global Defaults, b *Board, c *Card) EffectivePolicy {
	p := ResolveBoardPolicy(global, b)
	if c == nil {
		return p
	}
	fm := strings.ToLower(trim(c.FollowMode))
	switch {
	case fm == FollowBot:
		botID := trim(c.FollowBotID)
		if botID == "" && b != nil {
			botID = trim(b.FollowBotID)
		}
		if botID == "" {
			botID = p.FollowBotID
		}
		if botID != "" {
			p.FollowMode = FollowBot
			p.FollowBotID = botID
			p.FollowSource = SourceCard
		}
	case fm == FollowPersonal:
		p.FollowMode = FollowPersonal
		p.FollowBotID = ""
		p.FollowSource = SourceCard
	case fm == FollowOff:
		p.FollowMode = FollowOff
		p.FollowBotID = ""
		p.FollowSource = SourceCard
	case fm == "" && trim(c.FollowBotID) != "":
		// Card specified followBotId directly without repeating followMode="bot".
		p.FollowMode = FollowBot
		p.FollowBotID = trim(c.FollowBotID)
		p.FollowSource = SourceCard
	}
	if rm := strings.ToLower(trim(c.ReportMode)); validReportMode(rm) {
		p.ReportMode = rm
		p.ReportSource = SourceCard
	}
	if nm := strings.ToLower(trim(c.NotifyMode)); validNotifyMode(nm) {
		p.NotifyMode = nm
		p.NotifySource = SourceCard
	}
	return p
}

// BatchSummary describes whether a board's active batch of cards has settled.
type BatchSummary struct {
	BoardID   string
	BoardName string
	Todo      int
	Doing     int
	Review    int
	Done      int
	NeedsYou  int
	AutoRun   bool
	Settled   bool
}

// JSON renders BatchSummary.
func (bs BatchSummary) JSON() *jsonx.Object {
	o := jsonx.NewRecord(9)
	o.Set("boardId", bs.BoardID)
	o.Set("boardName", bs.BoardName)
	o.Set("todo", bs.Todo)
	o.Set("doing", bs.Doing)
	o.Set("review", bs.Review)
	o.Set("done", bs.Done)
	o.Set("needsYou", bs.NeedsYou)
	o.Set("autoRun", bs.AutoRun)
	o.Set("settled", bs.Settled)
	return o
}

// PanePolicy is the live resolved policy and batch state for a board card's pane.
type PanePolicy struct {
	BoardID    string
	BoardName  string
	CardID     string
	CardTitle  string
	CardColumn string
	Policy     EffectivePolicy
	Batch      BatchSummary
}

// FormatFollowPolicyBrief formats structured board policy + batch context for
// the personal agent or designated bot handling a herdr stop event.
func FormatFollowPolicyBrief(pp PanePolicy, blocked bool) string {
	lines := []string{
		"[Board follow-up policy]",
		fmt.Sprintf("Board: %q (%s) · Card: %s %q (column: %s)", pp.BoardName, pp.BoardID, pp.CardID, trim(collapse(pp.CardTitle)), pp.CardColumn),
		"Policy: " + pp.Policy.PromptSummary(),
		fmt.Sprintf("Batch: settled=%t (todo=%d, doing=%d, review=%d, done=%d, needsYou=%d, autoRun=%t)",
			pp.Batch.Settled, pp.Batch.Todo, pp.Batch.Doing, pp.Batch.Review, pp.Batch.Done, pp.Batch.NeedsYou, pp.Batch.AutoRun),
	}
	switch pp.Policy.ReportMode {
	case ReportSilent:
		if blocked {
			lines = append(lines, "Reporting rule (silent, currently blocked): Handle the issue in the background if you can (`alma herdr answer`/`send`). Only message the user if a human decision or approval is strictly required; otherwise reply exactly \"(no output)\".")
		} else {
			lines = append(lines, "Reporting rule (silent): Background follow-up only. Verify/continue or move the card (`alma board move "+pp.CardID+" done`), then reply exactly \"(no output)\" — do not send a routine status message to the user's chat.")
		}
	case ReportBatch:
		if blocked {
			lines = append(lines, "Reporting rule (batch, currently blocked): Answer the agent yourself if it is routine; escalate to the user only if only they can decide. Avoid per-card progress chatter while the rest of the batch is still running.")
		} else if pp.Batch.Settled {
			lines = append(lines, "Reporting rule (batch, SETTLED): All active cards in this batch have finished. After finishing any card verification/moves, send ONE concise consolidated summary of the board batch to the user.")
		} else {
			lines = append(lines, "Reporting rule (batch, IN PROGRESS): Other cards on this board are still running or queued. Handle verification/follow-up or `alma board move "+pp.CardID+" done` in the background, then reply exactly \"(no output)\" — hold your chat report until the batch settles.")
		}
	default:
		lines = append(lines, "Reporting rule (per_card): Follow up on this card and report the outcome concisely to the user when ready.")
	}
	if pp.Policy.NotifyMode == NotifyOff {
		lines = append(lines, "Notification rule (off): System popups and phone pushes are suppressed for this card.")
	} else if pp.Policy.NotifyMode == NotifyBlockedAndBatch {
		lines = append(lines, "Notification rule (blocked_and_batch): System popups and phone pushes only fire when blocked/needs-user or when the batch settles.")
	}
	return strings.Join(lines, "\n")
}

// ── Input parsers for API fields ────────────────────────────────────

func policyOpt(in *jsonx.Object, field string) (opt, error) {
	o, err := optional(in, field)
	if err != nil {
		return o, err
	}
	if o.set {
		v := strings.ToLower(o.v)
		if v == "inherit" || v == "default" {
			return opt{clear: true}, nil
		}
		o.v = v
	}
	return o, nil
}

func followModeOf(in *jsonx.Object) (opt, error) {
	o, err := policyOpt(in, "followMode")
	if err == nil && o.set && !validFollowMode(o.v) {
		err = bad("followMode is off, personal, bot, or inherit")
	}
	return o, err
}

func followBotIDOf(in *jsonx.Object) (opt, error) {
	o, err := optional(in, "followBotId")
	if err == nil && o.set && (len16(o.v) > modelMax || hasSpace(o.v)) {
		err = bad("followBotId is a bot id or slug")
	}
	return o, err
}

func reportModeOf(in *jsonx.Object) (opt, error) {
	o, err := policyOpt(in, "reportMode")
	if err == nil && o.set && !validReportMode(o.v) {
		err = bad("reportMode is per_card, batch, silent, or inherit")
	}
	return o, err
}

func notifyModeOf(in *jsonx.Object) (opt, error) {
	o, err := policyOpt(in, "notifyMode")
	if err == nil && o.set && !validNotifyMode(o.v) {
		err = bad("notifyMode is all, blocked_and_batch, off, or inherit")
	}
	return o, err
}
