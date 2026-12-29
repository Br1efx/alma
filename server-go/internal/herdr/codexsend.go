package herdr

import (
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// First prompt reliability for a freshly started Codex TUI (GitHub: yetone/alma#1317).
//
// On Windows, agent.start detects codex.exe via the process list and returns
// after 2.5 s if herdr-core has not reported status yet, often before Codex's
// TUI has finished initializing raw mode and drawing its › composer. A first
// prompt sent into that window can be discarded before the TUI starts reading
// input, while EnsureSubmitted treats an empty or missing composer as
// "submitted" and herdr-core omits started when no rollout exists yet.

const (
	// codexFreshMS is how long after agent.start the first message waits for
	// Codex's composer; codexReadyMS at most, codexStillMS with nothing moving.
	codexFreshMS = 15_000
	codexReadyMS = 8_000
	codexStillMS = 800
	// codexDropMS is how long a first message is given to leave a trace on
	// Codex's screen before it counts as dropped; codexPollMS between looks.
	codexDropMS = 1_500
	codexPollMS = 300
)

// CodexDroppedMessage is not_submitted's message when a freshly started Codex
// never received the first prompt.
const CodexDroppedMessage = "Codex did not receive the first message. Send it again."

// codexTalk splits a Codex screen into the non-empty rows above its composer
// (bottom row first), whether its composer is empty or showing a dimmed
// placeholder, and whether a composer is visible at all.
func codexTalk(screen string) (rows []string, emptyBox bool, ok bool) {
	split := crlf.Split(screen, -1)
	lines := make([]string, len(split))
	for i, l := range split {
		lines[i] = trimEndJS(l)
	}
	for i := len(lines) - 1; i >= 0; i-- {
		first := codexRow.FindStringSubmatch(lines[i])
		if first == nil {
			continue
		}
		ruleEnd := -1
		for j := len(lines) - 1; j > i; j-- {
			if ruleRow.MatchString(lines[j]) {
				ruleEnd = j
				break
			}
		}
		end := ruleEnd
		footerStart := ruleEnd + 1
		if end < 0 {
			end = i + 1
			for end < len(lines) && lines[end] != "" {
				end++
			}
			footerStart = end
		}
		for _, l := range lines[footerStart:] {
			if l != "" && !codexLead.MatchString(l) {
				return nil, false, false
			}
		}
		parts := []string{first[1]}
		for _, l := range lines[i+1 : end] {
			parts = append(parts, jsonx.TrimJS(l))
		}
		box := jsonx.TrimJS(strings.Join(parts, "\n"))
		emptyBox = box == "" || codexPlaceholder.MatchString(box)
		top := i
		if top > 0 && ruleRow.MatchString(lines[top-1]) {
			top--
		}
		for j := top - 1; j >= 0; j-- {
			if row := jsonx.TrimJS(lines[j]); row != "" {
				rows = append(rows, row)
			}
		}
		return rows, emptyBox, true
	}
	return nil, false, false
}

func codexRowsUnchanged(before, after []string) bool {
	n := min(len(before), len(after))
	if n == 0 {
		return len(before) == len(after)
	}
	return strings.Join(before[:n], "\n") == strings.Join(after[:n], "\n")
}

func codexHasTurnRow(rows []string) bool {
	for _, r := range rows {
		if reCodexTurnRow.MatchString(r) {
			return true
		}
	}
	return false
}

// codexPromptDropped reports whether a first prompt sent to a freshly started
// Codex left no trace on screen: no working indicator, no new occurrence of
// the prompt's opening words, and either an untouched screen above an empty
// composer or a still-unready/freshly-booted screen with no turns.
func codexPromptDropped(before, after, text string) bool {
	if turnRuns.MatchString(after) {
		return false
	}
	if mark := piMark(text); mark != "" {
		if strings.Count(string(piLetters(after)), mark) > strings.Count(string(piLetters(before)), mark) {
			return false
		}
	}
	beforeRows, _, beforeHasBox := codexTalk(before)
	afterRows, afterEmptyBox, afterHasBox := codexTalk(after)
	if beforeHasBox {
		return afterHasBox && afterEmptyBox && codexRowsUnchanged(beforeRows, afterRows)
	}
	if !afterHasBox {
		return true
	}
	return afterEmptyBox && !codexHasTurnRow(afterRows)
}

// codexReady waits, before the first message to a Codex agent.start just
// brought up, for its composer to render and settle (or for a blocking dialog
// to appear).
func (s *CoreSource) codexReady(address string, timeout time.Duration) (screen string, hasScreen bool, fresh bool) {
	s.typing.mu.Lock()
	at, ok := s.typing.startedAt[address]
	delete(s.typing.startedAt, address)
	s.typing.mu.Unlock()
	if !ok || s.now()-at > codexFreshMS {
		return "", false, false
	}
	from := s.now()
	last, since := "", from
	for {
		cur, readOK := s.readText(address, timeout)
		if !readOK {
			return "", false, true
		}
		if cur != last {
			last, since = cur, s.now()
		}
		if WaitsOnPerson(cur) || PickerOpen(cur) || HeldElsewhere(cur) || GoalPromptOpen(cur) {
			return cur, true, true
		}
		if _, box := CodexComposer(cur); box && s.now()-since >= codexStillMS {
			return cur, true, true
		}
		if s.now()-from >= codexReadyMS {
			return cur, true, true
		}
		s.sleep(enterPollMS)
	}
}

type codexSend struct {
	s       *CoreSource
	address string
	text    string
	timeout time.Duration
	io      SubmitIO
	before  string
}

func (s *CoreSource) codexSending(address, text, before string, io SubmitIO, timeout time.Duration) *codexSend {
	return &codexSend{s: s, address: address, text: text, timeout: timeout, io: io, before: before}
}

// watchDropped polls Codex's screen for up to codexDropMS to tell whether the
// prompt was dropped. blocked is true when a blocking dialog appeared instead.
func (m *codexSend) watchDropped(before string) (last string, dropped, blocked bool) {
	for waited := 0; ; waited += codexPollMS {
		screen, ok := m.s.readText(m.address, m.timeout)
		if !ok {
			return "", false, false
		}
		last = screen
		if WaitsOnPerson(screen) && !PickerOpen(screen) && !GoalPromptOpen(screen) {
			return screen, false, true
		}
		if !codexPromptDropped(before, screen, m.text) {
			return screen, false, false
		}
		if waited >= codexDropMS {
			return screen, true, false
		}
		m.s.sleep(codexPollMS)
	}
}

// went checks whether the first prompt to a freshly started Codex actually
// landed. When proof shows the screen stayed untouched and the composer is now
// ready and empty, it retries once; if it still does not land (or the composer
// never appeared), it returns not_submitted so callers like Board can surface
// an error and offer retry instead of falsely marking the task started.
func (m *codexSend) went(sent any, pressed bool) (any, error) {
	if val(objOf(sent), "started") == true || pressed {
		return sent, nil
	}
	after, dropped, blocked := m.watchDropped(m.before)
	if blocked {
		return nil, &RPCError{Code: "agent_blocked", Message: "The agent is waiting on a choice: answer the question on screen first."}
	}
	if !dropped {
		return sent, nil
	}
	errDropped := &RPCError{Code: "not_submitted", Message: CodexDroppedMessage}
	_, emptyBox, hasBox := codexTalk(after)
	if !hasBox || !emptyBox {
		return nil, errDropped
	}
	again, err := m.s.client.Call("terminal.send", obj("terminal", m.address, "text", m.text), m.timeout)
	if err != nil {
		return nil, err
	}
	if val(objOf(again), "started") == true {
		return again, nil
	}
	settle := SubmitSettleMS
	if val(objOf(again), "started") == false {
		settle = 0
	}
	pressed2, err := EnsureSubmitted(m.io, m.text, settle)
	if err != nil {
		return nil, err
	}
	if pressed2 {
		return withStarted(again), nil
	}
	_, dropped2, blocked2 := m.watchDropped(after)
	if blocked2 {
		return nil, &RPCError{Code: "agent_blocked", Message: "The agent is waiting on a choice: answer the question on screen first."}
	}
	if dropped2 {
		return nil, errDropped
	}
	return withStarted(again), nil
}
