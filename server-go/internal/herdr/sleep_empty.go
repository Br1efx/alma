package herdr

// Confirming that a resumable agent pane with no agent_session is genuinely a
// fresh, unprompted idle shell (zero conversation history, no unsent draft, no
// dialog/picker) so idle sleep can free its process memory without weakening
// the missing-session safeguard for panes that already have a conversation
// (GitHub: #1176).

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	// Claude Code's empty-composer suggestion hint (unlike "Press up to edit
	// queued messages", which indicates queued prompts waiting to run).
	reClaudeTryPlaceholder = lazyre.New(`(?i)^try\s+["'“]`)

	// Claude Code startup banner markers that do not appear in ordinary replies.
	reClaudeBanner = lazyre.New(`(?i)(?:(?:^|[╭│\s▐▛▝▜▘])claude code\s+v\d|welcome to claude code\b|▐▛███▜▌|▝▜█████▛▘|(?:^|│\s*)welcome back\b.*│)`)

	// Conversation turn or tool-result rows above Claude's composer.
	reClaudeTurnRow = lazyre.New(`^(?:[⏺●⎿❯>]\s*\S|[✻✶✽✳]\s+\S.*\bfor\s+\d)`)

	// Antigravity CLI startup banner header.
	reAgyBanner = lazyre.New(`(?i)\bantigravity cli\b`)

	// Antigravity CLI empty-composer mode hint / placeholder.
	reAgyPlaceholder = lazyre.New(`(?i)(?:\(shift\+tab to cycle\)\s*$|^(?:type (?:a|your) message|ask anything)\b)`)

	// Conversation turn, thought, tool or error markers above agy's composer.
	reAgyTurnRow = lazyre.New(`^(?:[>❯›●⏺▸⎿✓✗⚠■]\s*\S|[>❯›]$)`)

	// agy's prompt line inside its composer box.
	reAgyComposerRow = lazyre.New(`^[` + jsSpace + `]*>[` + jsSpace + `]?([^\n\r\x{2028}\x{2029}]*)$`)
)

// paneEligibleEmptyIdle is the cheap snapshot check before reading a pane's
// screen: a resumable agent pane with no agent_session, in idle status (never
// done/working/blocked), and with no turn title.
func paneEligibleEmptyIdle(p *jsonx.Object) bool {
	if p == nil || !jsonx.Truthy(p.Val("agent")) || resumableAgentOf(p) == "" {
		return false
	}
	if jsonx.Truthy(routeField(p, "agent_session", "value")) {
		return false
	}
	if st := p.Val("agent_status"); st != nil && st != "" && st != "idle" {
		return false
	}
	if jsonx.Truthy(p.Val("turn_title")) {
		return false
	}
	return true
}

// ScreenShowsEmptyIdle reports whether screen positively confirms that agent
// is sitting idle at an empty composer with zero conversation history, no
// unsent draft, and no dialog/picker open. It fails closed (returns false)
// whenever the screen is empty, unrecognized, or shows any non-banner content
// that could be a scrolled conversation whose session binding was lost.
func ScreenShowsEmptyIdle(agent, screen string) bool {
	if screen == "" {
		return false
	}
	clean := stripHealthAnsi(screen)
	if WaitsOnPerson(clean) || PickerOpen(clean) || DialogShows(clean) || ParsePermissionPrompt(clean) != nil || ScreenShowsAsleep(clean) || IsBareShellScreen(clean) {
		return false
	}
	switch agent {
	case "claude":
		return claudeScreenShowsEmptyIdle(clean)
	case "agy":
		return agyScreenShowsEmptyIdle(clean)
	case "codex":
		return codexScreenShowsEmptyIdle(clean)
	case "pi", "omp":
		return piScreenShowsEmptyIdle(clean)
	default:
		return false
	}
}

// claudeComposerBounds locates Claude Code's composer box, returning its
// trimmed text and the row index of the top horizontal rule.
func claudeComposerBounds(clean string) (text string, top int, ok bool) {
	split := crlf.Split(clean, -1)
	rows := make([]string, len(split))
	for i, l := range split {
		rows[i] = trimEndJS(l)
	}
	for end := len(rows) - 1; end > 0; end-- {
		if !ruleRow.MatchString(rows[end]) {
			continue
		}
		start := end - 1
		for start >= 0 && !ruleRow.MatchString(rows[start]) {
			start--
		}
		if start < 0 {
			return "", -1, false
		}
		box := rows[start+1 : end]
		var first []string
		if len(box) > 0 {
			first = composerRow.FindStringSubmatch(box[0])
		}
		if first == nil {
			end = start + 1
			continue
		}
		parts := []string{first[1]}
		for _, l := range box[1:] {
			parts = append(parts, jsonx.TrimJS(l))
		}
		return jsonx.TrimJS(strings.Join(parts, "\n")), start, true
	}
	return "", -1, false
}

func claudeScreenShowsEmptyIdle(clean string) bool {
	if ComposerHoldsPaste(clean) {
		return false
	}
	box, top, ok := claudeComposerBounds(clean)
	if !ok {
		return false
	}
	if box != "" && (strings.Contains(box, "\n") || !reClaudeTryPlaceholder.MatchString(box)) {
		return false
	}
	rows := crlf.Split(clean, -1)
	bannerIdx := -1
	for i := 0; i < top; i++ {
		if reClaudeBanner.MatchString(rows[i]) {
			bannerIdx = i
		}
	}
	if bannerIdx < 0 {
		// With no welcome banner visible, only a completely blank area above
		// the composer confirms zero conversation (guards against scrolled
		// assistant prose whose ⏺ marker left the viewport).
		for i := 0; i < top; i++ {
			if strings.TrimSpace(rows[i]) != "" {
				return false
			}
		}
		return true
	}
	nonEmptyAfter := 0
	for i := bannerIdx + 1; i < top; i++ {
		t := strings.TrimSpace(rows[i])
		if t == "" {
			continue
		}
		if reClaudeTurnRow.MatchString(t) {
			return false
		}
		nonEmptyAfter++
	}
	return nonEmptyAfter <= 16
}

func agyScreenShowsEmptyIdle(clean string) bool {
	if !InputBoxShows(clean) {
		return false
	}
	q, ok := AgyQueuedOn(clean, nil)
	if !ok || len(q) > 0 {
		return false
	}
	lines := BlankHcNotes(crlf.Split(clean, -1))
	end := len(lines) - 1
	for end >= 0 && strings.TrimSpace(lines[end]) == "" {
		end--
	}
	if end <= 0 {
		return false
	}
	// Reject if queued-messages footer is active.
	if agyQueuedFooter.MatchString(strings.TrimSpace(lines[end])) {
		return false
	}
	top, bottom := agyBoxEdges(lines[:end])
	if top < 0 || bottom <= top+1 {
		return false
	}
	box := lines[top+1 : bottom]
	first := reAgyComposerRow.FindStringSubmatch(trimEndJS(box[0]))
	if first == nil {
		return false
	}
	parts := []string{first[1]}
	for _, l := range box[1:] {
		parts = append(parts, jsonx.TrimJS(l))
	}
	draft := jsonx.TrimJS(strings.Join(parts, "\n"))
	if agyPasteMark.MatchString(draft) {
		return false
	}
	if draft != "" && !reAgyPlaceholder.MatchString(draft) {
		return false
	}
	bannerIdx := -1
	for i := 0; i < top; i++ {
		if reAgyBanner.MatchString(lines[i]) {
			bannerIdx = i
		}
	}
	if bannerIdx < 0 {
		for i := 0; i < top; i++ {
			if strings.TrimSpace(lines[i]) != "" {
				return false
			}
		}
		return true
	}
	nonEmptyAfter := 0
	for i := bannerIdx + 1; i < top; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if agyRule(lines[i]) || reAgyTurnRow.MatchString(t) {
			return false
		}
		nonEmptyAfter++
	}
	return nonEmptyAfter <= 8
}

func codexScreenShowsEmptyIdle(clean string) bool {
	if !CodexScreenShowsNewSession(clean) {
		return false
	}
	box, ok := CodexComposer(clean)
	if !ok {
		return false
	}
	if codexPasted.MatchString(box) {
		return false
	}
	return box == "" || codexPlaceholder.MatchString(box)
}

func piScreenShowsEmptyIdle(clean string) bool {
	box, ok := PiComposer(clean)
	if !ok {
		return false
	}
	if piPasted.MatchString(box) {
		return false
	}
	if box != "" && box != ">" && box != "❯" && box != "›" {
		return false
	}
	if herdrtranscript.PiScreenShowsNewSession(clean) {
		return true
	}
	// Otherwise require completely blank space above the composer's top rule.
	split := crlf.Split(clean, -1)
	rows := make([]string, len(split))
	for i, l := range split {
		rows[i] = trimEndJS(l)
	}
	for end := len(rows) - 1; end > 0; end-- {
		if !piRuleRow.MatchString(rows[end]) {
			continue
		}
		start := end - 1
		for start >= 0 && !piRuleRow.MatchString(rows[start]) {
			start--
		}
		if start < 0 || end-start > 16 {
			return false
		}
		for i := 0; i < start; i++ {
			if strings.TrimSpace(rows[i]) != "" {
				return false
			}
		}
		return true
	}
	return false
}
