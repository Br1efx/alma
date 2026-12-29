package acpsession

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
)

func rbUser(text string) ai.ModelMessage {
	return ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{ai.TextPart(text)}}
}
func rbCall(id string, input any) ai.ModelMessage {
	return ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{{Type: "tool-call", ToolCallID: id, ToolName: "Read", Input: input}}}
}
func rbResult(id, value string) ai.ModelMessage {
	return ai.ModelMessage{Role: "tool", Parts: []ai.ModelPart{{Type: "tool-result", ToolCallID: id, ToolName: "Read", Output: &provider.ToolResultOutput{Type: "text", Value: value}}}}
}
func rbTokens(ms []ai.ModelMessage) int {
	n := 0
	for _, m := range ms {
		n += messageTokens(m)
	}
	return n
}
func rbThread(turns, resultChars int) []ai.ModelMessage {
	ms := []ai.ModelMessage{ai.SystemMessage("You are Alma.")}
	for i := range turns {
		s := strconv.Itoa(i)
		ms = append(ms, rbUser("step "+s), rbCall("c"+s, map[string]any{"file_path": "/f" + s}), rbResult("c"+s, strings.Repeat("x", resultChars)),
			ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{ai.TextPart("done " + s)}})
	}
	return append(ms, rbUser("and now the next thing"))
}

func TestReplayFits(t *testing.T) {
	ms := rbThread(3, 100)
	r := BoundReplayMessages(ms, 100_000, 0)
	if r.Changed || r.OmittedMessages != 0 || &r.Messages[0] != &ms[0] {
		t.Fatalf("%+v", r)
	}
	if ReplayBudgetTokens(0) != 50_000 || ReplayBudgetTokens(1_000_000) != 250_000 {
		t.Fatal("budget")
	}
}

func TestReplayClipsWithinBudget(t *testing.T) {
	ms := rbThread(60, 200_000)
	maxT := ReplayBudgetTokens(200_000)
	if rbTokens(ms) <= maxT*10 {
		t.Fatal("thread too small")
	}
	r := BoundReplayMessages(ms, maxT, 0)
	if rbTokens(r.Messages) > maxT || r.ClippedParts == 0 {
		t.Fatalf("tokens %d clipped %d", rbTokens(r.Messages), r.ClippedParts)
	}
	if !reflect.DeepEqual(r.Messages[0], ms[0]) || !reflect.DeepEqual(r.Messages[len(r.Messages)-1], ms[len(ms)-1]) {
		t.Fatal("ends changed")
	}
}

func TestReplayOmitsOldestAtUserBoundary(t *testing.T) {
	ms := rbThread(400, 50_000)
	r := BoundReplayMessages(ms, 20_000, 0)
	if r.OmittedMessages == 0 || rbTokens(r.Messages) > 20_000 || r.Messages[0].Role != "system" {
		t.Fatalf("%d %d", r.OmittedMessages, rbTokens(r.Messages))
	}
	if n := r.Messages[1]; n.Role != "user" || !strings.Contains(n.Content, strconv.Itoa(r.OmittedMessages)+" earliest messages") {
		t.Fatalf("note %+v", n)
	}
	if r.Messages[2].Role != "user" {
		t.Fatal("kept history does not start at a user message")
	}
	calls := map[string]bool{}
	for _, m := range r.Messages {
		for _, p := range m.Parts {
			if p.Type == "tool-call" {
				calls[p.ToolCallID] = true
			}
			if p.Type == "tool-result" && !calls[p.ToolCallID] {
				t.Fatalf("orphan result %s", p.ToolCallID)
			}
		}
	}
	if !reflect.DeepEqual(r.Messages[len(r.Messages)-1], ms[len(ms)-1]) {
		t.Fatal("last changed")
	}
}

func TestReplayKeepsLatestUser(t *testing.T) {
	huge := strings.Repeat("y", 100_000)
	ms := []ai.ModelMessage{rbUser("old"), rbResult("c0", strings.Repeat("z", 100_000)), rbUser(huge)}
	r := BoundReplayMessages(ms, 1_000, 0)
	last := r.Messages[len(r.Messages)-1]
	if last.Parts[0].Text != huge {
		t.Fatal("latest user clipped")
	}
}

func TestReplayAttachmentNote(t *testing.T) {
	ms := []ai.ModelMessage{
		{Role: "user", Parts: []ai.ModelPart{{Type: "file", MediaType: "image/png", Data: strings.Repeat("A", 400_000)}}},
		{Role: "assistant", Parts: []ai.ModelPart{ai.TextPart("nice picture")}},
		rbUser("what next"),
	}
	r := BoundReplayMessages(ms, 10_000, 0)
	if want := []ai.ModelPart{ai.TextPart("[image/png attachment left out of this replay]")}; !reflect.DeepEqual(r.Messages[0].Parts, want) {
		t.Fatalf("%+v", r.Messages[0].Parts)
	}
}

func TestClipTextUTF16(t *testing.T) {
	s := strings.Repeat("长", 20)
	got := clipText(s, 10)
	if got != strings.Repeat("长", 7)+"\n…[10 characters left out]…\n"+strings.Repeat("长", 3) {
		t.Fatal(got)
	}
	if EstimateTokens("hello world") != 3 || EstimateTokens("长长长") != 2 {
		t.Fatal("estimate")
	}
}

// agy keeps only the first ~192 KB of a prompt, whatever the window: a 481 KB
// replay lost its tail, the newest question (Discord: watsonldac, tovelo).
func TestReplayAgyByteBudget(t *testing.T) {
	var ms []ai.ModelMessage
	for i := range 40 {
		s := strconv.Itoa(i)
		ms = append(ms, rbUser("第 "+s+" 个问题"), rbCall("c"+s, map[string]any{"command": "qm status " + s}), rbResult("c"+s, strings.Repeat("日志输出", 1000)),
			ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{ai.TextPart("第 " + s + " 轮的结论")}})
	}
	ms = append(ms, rbUser("哪个插件好用？"))
	bytesOf := func(list []ai.ModelMessage) int {
		n := 0
		for _, m := range list {
			n += messageBytes(m)
		}
		return n
	}
	if bytesOf(ms) < 400_000 {
		t.Fatalf("thread too small: %d", bytesOf(ms))
	}
	maxT := ReplayBudgetTokens(1_000_000)
	if r := BoundReplayMessagesWithin(ms, maxT, 0, 0); r.Changed {
		t.Fatal("token budget alone should let it through")
	}
	sys := strings.Repeat("你是 Alma。", 2000)
	maxB := ReplayBudgetBytes(IsAgyCommand("/opt/homebrew/bin/agy"), sys)
	if maxB != ReplayAgyPromptBytes-len(sys) {
		t.Fatalf("maxBytes %d", maxB)
	}
	r := BoundReplayMessagesWithin(ms, maxT, maxB, 0)
	if bytesOf(r.Messages) > maxB || r.OmittedMessages == 0 {
		t.Fatalf("bytes %d omitted %d", bytesOf(r.Messages), r.OmittedMessages)
	}
	if !reflect.DeepEqual(r.Messages[len(r.Messages)-1], ms[len(ms)-1]) {
		t.Fatal("latest user message changed")
	}
	all := ""
	for _, m := range r.Messages {
		all += m.Content
		for _, p := range m.Parts {
			all += p.Text
		}
	}
	if !strings.Contains(all, "第 39 轮的结论") || strings.Contains(all, "第 0 个问题") {
		t.Fatal("kept the wrong end")
	}
	if ReplayBudgetBytes(false, "x") != 0 || ReplayBudgetBytes(true, strings.Repeat("x", 500_000)) != 16_000 {
		t.Fatal("budget bytes")
	}
	if !IsAgyCommand("agy-acp") || IsAgyCommand("claude-code-acp") {
		t.Fatal("IsAgyCommand")
	}
}

func TestWin32PromptCharBudget(t *testing.T) {
	if Win32PromptCharBudgetForOS(false, "windows", "claude-code-acp", nil, "") != 0 {
		t.Fatal("non-agy should have no win32 char limit")
	}
	if Win32PromptCharBudgetForOS(true, "darwin", "agy-acp", nil, "") != 0 {
		t.Fatal("darwin should have no win32 char limit")
	}
	if Win32PromptCharBudgetForOS(true, "linux", "agy-acp", nil, "") != 0 {
		t.Fatal("linux should have no win32 char limit")
	}
	bare := Win32PromptCharBudgetForOS(true, "windows", "agy-acp", nil, "")
	wantBare := ReplayWin32CmdMaxChars - len("agy-acp") - ReplayWin32CmdOverheadChars
	if bare != wantBare || bare >= ReplayWin32CmdMaxChars {
		t.Fatalf("bare=%d want=%d", bare, wantBare)
	}
	cmd := `C:\Users\dev\AppData\Roaming\npm\agy-acp.cmd`
	cwd := `C:\Users\dev\projects\alma`
	withPaths := Win32PromptCharBudgetForOS(true, "windows", cmd, []string{"--verbose"}, cwd)
	wantPaths := ReplayWin32CmdMaxChars - Win32ArgChars(cmd+" --verbose") - Win32ArgChars(cwd) - ReplayWin32CmdOverheadChars
	if withPaths != wantPaths || withPaths >= bare {
		t.Fatalf("withPaths=%d want=%d bare=%d", withPaths, wantPaths, bare)
	}
	if extreme := Win32PromptCharBudgetForOS(true, "windows", strings.Repeat("a", 32_000), nil, ""); extreme <= 0 || extreme > ReplayWin32CmdMaxChars-32_000 {
		t.Fatalf("extreme=%d", extreme)
	}
	if Win32ArgChars("你好世界") != 4 || Win32ArgChars("😀") != 2 || Win32ArgChars(`a"b`) != 4 || Win32ArgChars(`a\"b`) != 6 || Win32ArgChars(`C:\foo\`) != 8 {
		t.Fatal("Win32ArgChars")
	}
}

func TestReplayWin32FreshThreadBoundsSystemPrompt(t *testing.T) {
	sys := "SYSTEM INFO - Windows.\n" + strings.Repeat("skill-entry ", 2340) + "\nEND_CAPABILITIES"
	userAsk := "你好，帮我查一下"
	freshUser := rbUser("[Context: " + strings.Repeat("ctx ", 1765) + "]\n\n" + strings.Repeat("<reminder>note</reminder>\n", 280) + "\n" + userAsk)
	ms := []ai.ModelMessage{freshUser}
	maxChars := Win32PromptCharBudgetForOS(true, "windows", "agy-acp", nil, `C:\work\repo`)
	if Win32ArgChars(sys)+MessageWin32Chars(freshUser) <= ReplayWin32CmdMaxChars {
		t.Fatal("fixture too small")
	}
	r := BoundReplayMessagesForTurn(ms, ReplayBudget{
		MaxTokens:    ReplayBudgetTokens(1_000_000),
		MaxChars:     maxChars,
		SystemPrompt: sys,
	})
	if !r.Changed || !r.SystemPromptClipped || r.OmittedMessages != 0 || r.ClippedParts < 1 {
		t.Fatalf("%+v", r)
	}
	if !reflect.DeepEqual(r.Messages, ms) {
		t.Fatal("fresh user message should stay intact when clipping system prompt is enough")
	}
	if !strings.Contains(r.SystemPrompt, "SYSTEM INFO - Windows.") || !strings.Contains(r.SystemPrompt, "END_CAPABILITIES") {
		t.Fatal("system prompt head/tail lost")
	}
	total := systemPromptWin32Chars(r.SystemPrompt) + MessageWin32Chars(r.Messages[0])
	if total > maxChars || total >= ReplayWin32CmdMaxChars {
		t.Fatalf("total=%d maxChars=%d", total, maxChars)
	}
}

func TestReplayWin32MultiTurnAndHugeUser(t *testing.T) {
	sys := strings.Repeat("你是 Alma。", 4_000)
	var ms []ai.ModelMessage
	for i := range 20 {
		s := strconv.Itoa(i)
		ms = append(ms, rbUser("turn "+s+" ask"), rbCall("c"+s, map[string]any{"path": `C:\repo\file_` + s + `.ts`, "q": `a"b`}),
			rbResult("c"+s, strings.Repeat(`{"k":"v"}`, 500)),
			ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{ai.TextPart("turn " + s + " answer")}})
	}
	ms = append(ms, rbUser("latest question"))
	maxChars := Win32PromptCharBudgetForOS(true, "windows", "agy-acp", nil, "")
	r := BoundReplayMessagesForTurn(ms, ReplayBudget{
		MaxTokens:    ReplayBudgetTokens(1_000_000),
		MaxChars:     maxChars,
		SystemPrompt: sys,
	})
	if !r.Changed || !r.SystemPromptClipped || r.OmittedMessages == 0 {
		t.Fatalf("%+v", r)
	}
	if !reflect.DeepEqual(r.Messages[len(r.Messages)-1], ms[len(ms)-1]) {
		t.Fatal("latest user changed")
	}
	total := systemPromptWin32Chars(r.SystemPrompt)
	for _, m := range r.Messages {
		total += MessageWin32Chars(m)
	}
	if total > maxChars || total >= ReplayWin32CmdMaxChars {
		t.Fatalf("multi-turn total=%d maxChars=%d", total, maxChars)
	}

	// Extreme case: latest user message alone exceeds 32,767 chars; tail question must survive.
	question := "FINAL_USER_QUESTION_MUST_SURVIVE"
	huge := []ai.ModelMessage{{
		Role: "user",
		Parts: []ai.ModelPart{
			ai.TextPart("<memories>" + strings.Repeat("m", 15_000) + "</memories>"),
			ai.TextPart("[Context: " + strings.Repeat("c", 30_000) + "]\n\n" + question),
		},
	}}
	r2 := BoundReplayMessagesForTurn(huge, ReplayBudget{
		MaxTokens:    ReplayBudgetTokens(1_000_000),
		MaxChars:     maxChars,
		SystemPrompt: "System rules.\n" + strings.Repeat("s", 28_000),
	})
	total2 := systemPromptWin32Chars(r2.SystemPrompt)
	allText := ""
	for _, m := range r2.Messages {
		total2 += MessageWin32Chars(m)
		allText += m.Content
		for _, p := range m.Parts {
			allText += p.Text
		}
	}
	if total2 > maxChars || total2 >= ReplayWin32CmdMaxChars {
		t.Fatalf("huge user total=%d maxChars=%d", total2, maxChars)
	}
	if !strings.Contains(allText, question) {
		t.Fatal("tail user question was lost")
	}
}
