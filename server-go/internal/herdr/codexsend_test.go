package herdr

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const codexRule = "────────────────────────────────────────────────────────────"

// codexFake is a fake herdr-core terminal running Codex 0.180+.
type codexFake struct {
	ccall2HC
	banner   []string
	talk     []string
	box      string
	drops    int
	lost     int
	boxAfter int
	moving   int
	started  any
	working  bool
	blocked  bool
	sent     []string
	sentAt   []float64
	enters   int
	clock    float64
	cmu      sync.Mutex
}

func (f *codexFake) screen() string {
	if f.blocked {
		return strings.Join([]string{
			"Do you trust the contents of this directory?",
			"",
			"› 1. Yes, continue",
			"  2. No, quit",
			"",
			"  Press enter to continue",
		}, "\n")
	}
	if f.boxAfter > 0 {
		f.boxAfter--
		return "PS C:\\repo> codex --no-daemon\n"
	}
	rows := append([]string(nil), f.banner...)
	rows = append(rows, f.talk...)
	if f.moving > 0 {
		f.moving--
		rows = append(rows, "  loading"+strings.Repeat(".", f.moving+1))
	}
	if f.working {
		rows = append(rows, "• Working (1s • esc to interrupt)")
	}
	promptRow := "› Ask Codex to do anything"
	if f.box != "" {
		promptRow = "› " + f.box
	}
	rows = append(rows, codexRule, promptRow, codexRule, "  gpt-5.4 · 100% left · C:\\repo")
	return strings.Join(rows, "\n")
}

func (f *codexFake) take(text string) {
	f.box = ""
	if f.drops > 0 {
		f.drops--
		return
	}
	firstLine := strings.SplitN(text, "\n", 2)[0]
	f.talk = append(f.talk, "› "+firstLine)
	f.working = true
}

func (f *codexFake) Call(method string, params any, timeout time.Duration) (any, error) {
	p := objOf(params)
	switch method {
	case "terminal.read":
		if val(p, "format") == "ansi" {
			break
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		return obj("text", f.screen()), nil
	case "terminal.send":
		f.mu.Lock()
		defer f.mu.Unlock()
		text, _ := strAt(p, "text")
		f.sent = append(f.sent, text)
		f.sentAt = append(f.sentAt, f.clock)
		if f.boxAfter > 0 {
			// Sent before Codex's TUI mounted its composer: input is lost.
			return obj("ok", true, "started", f.started), nil
		}
		if f.lost > 0 {
			f.lost--
			f.box = text
		} else {
			f.take(text)
		}
		return obj("ok", true, "started", f.started), nil
	}
	return f.ccall2HC.Call(method, params, timeout)
}

func (f *codexFake) Type(terminal, data string, cols, rows int, timeout time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if data == "\r" {
		f.enters++
		if f.lost > 0 {
			f.lost--
		} else if f.box != "" {
			f.take(f.box)
		}
	}
	return nil
}

func (f *codexFake) source(t *testing.T) *CoreSource {
	t.Helper()
	if len(f.banner) == 0 {
		f.banner = []string{"╭────────────────────────╮", "│ >_ OpenAI Codex 0.180  │", "╰────────────────────────╯"}
	}
	f.gets, f.screens = map[string]int{}, jsonx.NewObject()
	f.terminals = []any{obj("address", "t1", "pid", 199.0, "argv", []any{"pwsh.exe"}, "cols", 120.0, "rows", 40.0,
		"foreground", obj("name", "codex.exe", "pid", 200.0, "argv", []any{"codex.exe"}, "cwd", "C:\\repo"))}
	f.clock = 1_000_000
	return NewCoreSource(f, CoreSourceOptions{
		Home: t.TempDir(),
		Now:  func() float64 { f.cmu.Lock(); defer f.cmu.Unlock(); return f.clock },
		Sleep: func(ms int) {
			f.cmu.Lock()
			f.clock += float64(ms)
			f.cmu.Unlock()
		},
	})
}

func codexPromptCall(s *CoreSource, text string) (any, error) {
	return s.Call("agent.prompt", obj("target", "hc:t1", "text", text), 7*time.Second)
}

// Codex 0.180+ frames its composer with horizontal rules right over the footer;
// CodexComposer must stop at the closing rule so empty boxes are not mistaken
// for drafts and multi-line board prompts with blank lines remain intact.
func TestCodexComposerBorderedAndMultiline(t *testing.T) {
	bordered := func(body string) string {
		return strings.Join([]string{
			"• Ready",
			codexRule,
			"› " + body,
			codexRule,
			"  GPT-5.4 · 100% left · C:\\repo",
		}, "\n")
	}
	if got, ok := CodexComposer(bordered("")); !ok || got != "" {
		t.Fatalf("empty bordered composer = (%q, %v), want (\"\", true)", got, ok)
	}
	if got := ComposerDraft("codex", bordered("")); got != "" {
		t.Fatalf("empty bordered draft = %q, want empty", got)
	}
	if got := ComposerDraft("codex", bordered("Ask Codex to do anything")); got != "" {
		t.Fatalf("placeholder bordered draft = %q, want empty", got)
	}
	boardPrompt := "大哥\n\n要叫我大哥\n\n---\n[Board context] You are the chat of card c_1"
	multiline := strings.Join([]string{
		codexRule,
		"› 大哥",
		"",
		"  要叫我大哥",
		"",
		"  ---",
		"  [Board context] You are the chat of card c_1",
		codexRule,
		"  GPT-5.4 · 100% left · C:\\repo",
	}, "\n")
	if got, ok := CodexComposer(multiline); !ok || !strings.Contains(got, "要叫我大哥") || strings.Contains(got, "GPT-5.4") {
		t.Fatalf("multiline bordered composer = (%q, %v)", got, ok)
	}
	if !ComposerHolds(multiline, boardPrompt) {
		t.Fatalf("ComposerHolds should match multi-line board prompt with blank lines inside bordered Codex composer")
	}
}

// First message to a freshly started Codex waits for its composer to appear and
// settle; subsequent messages do not wait, and a startup trust screen fails fast
// with agent_blocked instead of pasting the task into it.
func TestCodexJustStartedWaitsForComposer(t *testing.T) {
	f := &codexFake{boxAfter: 5, moving: 3}
	s := f.source(t)
	s.typing.startedAt["t1"] = f.clock
	from := f.clock
	if _, err := codexPromptCall(s, "大哥\n\n要叫我大哥"); err != nil {
		t.Fatal(err)
	}
	if f.boxAfter != 0 || f.moving != 0 || len(f.sent) != 1 || f.sentAt[0]-from < codexStillMS {
		t.Fatalf("sent %q at %v (from %v), boxAfter=%d moving=%d", f.sent, f.sentAt, from, f.boxAfter, f.moving)
	}
	// Second message does not wait.
	from = f.clock
	if _, err := codexPromptCall(s, "second message"); err != nil {
		t.Fatal(err)
	}
	if f.clock-from >= codexStillMS {
		t.Fatalf("second message waited %v ms", f.clock-from)
	}

	// Trust prompt on cold start returns agent_blocked without sending text.
	fb := &codexFake{blocked: true}
	sb := fb.source(t)
	sb.typing.startedAt["t1"] = fb.clock
	_, err := codexPromptCall(sb, "大哥\n\n要叫我大哥")
	e, ok := asRPCError(err)
	if !ok || e.Code != "agent_blocked" || len(fb.sent) != 0 {
		t.Fatalf("blocked cold start: err=%v sent=%q", err, fb.sent)
	}
}

// When a freshly started Codex silently drops the first prompt (started omitted
// or false and screen stays untouched), agent.prompt retries once when the
// composer is ready and fails with not_submitted if the retry is also dropped.
func TestCodexFirstPromptDroppedRetriesAndFails(t *testing.T) {
	for name, started := range map[string]any{"omitted": nil, "false": false} {
		f := &codexFake{drops: 1, started: started}
		s := f.source(t)
		s.typing.startedAt["t1"] = f.clock
		res, err := codexPromptCall(s, "大哥\n\n要叫我大哥\n\n---\n[Board context] card c_1")
		if err != nil {
			t.Fatalf("%s: unexpected err %v", name, err)
		}
		if val(objOf(res), "started") != true || len(f.sent) != 2 {
			t.Fatalf("%s: res=%v sent=%d", name, res, len(f.sent))
		}
	}

	// Dropped twice -> explicit not_submitted error instead of silent success.
	f2 := &codexFake{drops: 9, started: nil}
	s2 := f2.source(t)
	s2.typing.startedAt["t1"] = f2.clock
	_, err := codexPromptCall(s2, "大哥\n\n要叫我大哥")
	e, ok := asRPCError(err)
	if !ok || e.Code != "not_submitted" || e.Message != CodexDroppedMessage || len(f2.sent) != 2 {
		t.Fatalf("dropped twice: err=%v sent=%d", err, len(f2.sent))
	}

	// Composer never appears even past codexReadyMS + codexDropMS -> not_submitted without blind retry.
	f3 := &codexFake{boxAfter: 10_000, started: nil}
	s3 := f3.source(t)
	s3.typing.startedAt["t1"] = f3.clock
	_, err = codexPromptCall(s3, "大哥\n\n要叫我大哥")
	e, ok = asRPCError(err)
	if !ok || e.Code != "not_submitted" || len(f3.sent) != 1 {
		t.Fatalf("never ready: err=%v sent=%d", err, len(f3.sent))
	}
}

// Accepted prompts (immediate echo, started=true, or Enter-retried via
// EnsureSubmitted) are sent strictly once.
func TestCodexFirstPromptAcceptedSentOnce(t *testing.T) {
	t.Run("echoed with started omitted", func(t *testing.T) {
		f := &codexFake{started: nil}
		s := f.source(t)
		s.typing.startedAt["t1"] = f.clock
		if _, err := codexPromptCall(s, "大哥\n\n要叫我大哥"); err != nil {
			t.Fatal(err)
		}
		if len(f.sent) != 1 || f.enters != 0 {
			t.Fatalf("sent=%d enters=%d", len(f.sent), f.enters)
		}
	})
	t.Run("started true skips post-send drop check", func(t *testing.T) {
		f := &codexFake{drops: 1, started: true}
		s := f.source(t)
		s.typing.startedAt["t1"] = f.clock
		if _, err := codexPromptCall(s, "大哥\n\n要叫我大哥"); err != nil {
			t.Fatal(err)
		}
		if len(f.sent) != 1 {
			t.Fatalf("sent=%d, want 1", len(f.sent))
		}
	})
	t.Run("stuck multi-line board prompt gets Enter retried", func(t *testing.T) {
		f := &codexFake{lost: 1, started: nil}
		s := f.source(t)
		s.typing.startedAt["t1"] = f.clock
		res, err := codexPromptCall(s, "大哥\n\n要叫我大哥\n\n---\n[Board context] card c_1")
		if err != nil || val(objOf(res), "started") != true {
			t.Fatalf("res=%v err=%v", res, err)
		}
		if len(f.sent) != 1 || f.enters != 1 {
			t.Fatalf("sent=%d enters=%d", len(f.sent), f.enters)
		}
	})
}
