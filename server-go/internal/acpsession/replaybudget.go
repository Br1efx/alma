package acpsession

import (
	"bytes"
	"encoding/json"
	"math"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/compaction"
)

// acp-replay-budget.ts: a fresh ACP session gets the whole thread flattened
// into one prompt, so the replay is kept within a token budget — the latest
// user message is never touched, older oversized parts are clipped, and if
// that is still too much the oldest turns are left out at a user boundary.
// agy also keeps only the first ~192 KB of any prompt, so its replay is held
// under a byte budget too, or the newest question is the part it cuts
// (Discord: watsonldac, tovelo). On Windows, CreateProcessW further caps the
// command line at 32,767 UTF-16 code units, so agy-acp prompts (system prompt
// + messages) are bounded to fit under that ceiling (GitHub: alma#545).

const (
	// ReplayWindowShare is ACP_REPLAY_WINDOW_SHARE: a quarter, so the first
	// turn of a fresh session has room for its own tools. The replay is one
	// prompt, so that whole turn is one group to Claude Code, and its
	// compaction has nothing to cut (too_few_groups) once the turn's tool
	// output fills the window (Discord: xiaoyumuxi).
	ReplayWindowShare   = 0.25
	ReplayDefaultWindow = 200_000
	ReplayPartCharCap   = 8_000
	// ReplayAgyPromptBytes is ACP_AGY_PROMPT_BYTES.
	ReplayAgyPromptBytes     = 160_000
	replayAgyMinHistoryBytes = 16_000
	// ReplayWin32CmdMaxChars is ACP_WIN32_CMD_MAX_CHARS: CreateProcessW's
	// lpCommandLine limit in UTF-16 code units.
	ReplayWin32CmdMaxChars = 32_767
	// ReplayWin32CmdOverheadChars is ACP_WIN32_CMD_OVERHEAD_CHARS: UTF-16
	// headroom reserved for flags, role prefixes, separators, and NUL.
	ReplayWin32CmdOverheadChars = 2_048
)

// IsAgyCommand is acp-launch.ts isAgyCommand: agy's own ACP server or the
// community agy-acp adapter.
func IsAgyCommand(command string) bool {
	base := shimExtRE.ReplaceAllString(lastPathSegment(command), "")
	return base == "agy" || base == "agy-acp"
}

// IsDshCommand reports whether command invokes DeepSeek Harness (`dsh`),
// whose ACP model option values are opaque JSON tuples `["provider","model"]`
// that must never be normalized as display names (X: @CNSA0422).
func IsDshCommand(command string) bool {
	base := shimExtRE.ReplaceAllString(lastPathSegment(command), "")
	return base == "dsh"
}

// IsPiCommand is acp-launch.ts isPiCommand: pi-acp, whose model ids are
// `provider/model` with case-sensitive provider ids (GitHub: alma#162).
func IsPiCommand(command string) bool {
	base := shimExtRE.ReplaceAllString(lastPathSegment(command), "")
	return base == "pi-acp"
}

// ReplayBudgetBytes is acpReplayBudgetBytes (0 = no byte limit).
func ReplayBudgetBytes(isAgy bool, systemPrompt string) int {
	if !isAgy {
		return 0
	}
	return max(replayAgyMinHistoryBytes, ReplayAgyPromptBytes-len(systemPrompt))
}

// Win32ArgChars is win32ArgChars: UTF-16 code units s occupies inside a
// Windows CreateProcessW quoted argument (CommandLineToArgvW / node-pty
// escaping rules).
func Win32ArgChars(s string) int {
	units := 0
	extra := 0
	backslashes := 0
	for _, r := range s {
		units += utf16.RuneLen(r)
		switch r {
		case '\\':
			backslashes++
		case '"':
			extra += backslashes + 1
			backslashes = 0
		default:
			backslashes = 0
		}
	}
	extra += backslashes
	return units + extra
}

// Win32PromptCharBudget is acpWin32PromptCharBudget for the current OS
// (0 = no Windows char limit).
func Win32PromptCharBudget(isAgy bool, command string, args []string, cwd string) int {
	return Win32PromptCharBudgetForOS(isAgy, runtime.GOOS, command, args, cwd)
}

// Win32PromptCharBudgetForOS is acpWin32PromptCharBudget with an explicit GOOS
// for cross-platform unit tests.
func Win32PromptCharBudgetForOS(isAgy bool, goos, command string, args []string, cwd string) int {
	if !isAgy || goos != "windows" {
		return 0
	}
	parts := make([]string, 0, 1+len(args))
	if command != "" {
		parts = append(parts, command)
	}
	for _, a := range args {
		if a != "" {
			parts = append(parts, a)
		}
	}
	cmdChars := Win32ArgChars(strings.Join(parts, " "))
	if cwd != "" {
		cmdChars += Win32ArgChars(cwd)
	}
	if rem := ReplayWin32CmdMaxChars - cmdChars - ReplayWin32CmdOverheadChars; rem > 0 {
		return rem
	}
	return max(1, ReplayWin32CmdMaxChars-cmdChars)
}

// ReplayBudget is AcpReplayBudget.
type ReplayBudget struct {
	MaxTokens    int
	MaxBytes     int
	MaxChars     int
	SystemPrompt string
	PartCharCap  int
}

// ReplayResult is AcpReplayResult; Changed is false when Messages and
// SystemPrompt are unchanged.
type ReplayResult struct {
	Messages            []ai.ModelMessage
	SystemPrompt        string
	SystemPromptClipped bool
	OmittedMessages     int
	ClippedParts        int
	Changed             bool
}

// ReplayBudgetTokens is acpReplayBudgetTokens (0 = unknown window).
func ReplayBudgetTokens(contextWindow int) int {
	w := contextWindow
	if w <= 0 {
		w = ReplayDefaultWindow
	}
	return int(float64(w) * ReplayWindowShare)
}

// EstimateTokens is token-counter's estimateTokensFromText.
func EstimateTokens(s string) int {
	return compaction.EstimateTokensFromText(s)
}

// jsStringify is JSON.stringify for these values (no HTML escaping).
func jsStringify(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return "null"
	}
	return string(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// jsLen is a JS string's length (UTF-16 units).
func jsLen(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func messageTokens(m ai.ModelMessage) int {
	if !m.HasParts() {
		return EstimateTokens(m.Content) + 4
	}
	return EstimateTokens(jsStringify(m.Parts)) + 4
}

func systemPromptWin32Chars(systemPrompt string) int {
	if systemPrompt == "" {
		return 0
	}
	return Win32ArgChars(systemPrompt) + 16
}

func partWin32Chars(p ai.ModelPart) int {
	switch p.Type {
	case "text", "reasoning":
		return Win32ArgChars(p.Text) + 4
	case "tool-call":
		return Win32ArgChars(p.ToolName) + Win32ArgChars(jsStringify(p.Input)) + 20
	case "tool-result":
		if p.Output == nil {
			return Win32ArgChars("null") + 4
		}
		return Win32ArgChars(jsStringify(p.Output)) + 4
	case "file", "image":
		return 0
	default:
		return Win32ArgChars(jsStringify(p)) + 4
	}
}

// MessageWin32Chars is messageWin32Chars: UTF-16 code units m contributes to a
// flattened Windows ACP command line.
func MessageWin32Chars(m ai.ModelMessage) int {
	if !m.HasParts() {
		return Win32ArgChars(m.Content) + 16
	}
	n := 16
	for _, p := range m.Parts {
		n += partWin32Chars(p)
	}
	return n
}

// messageBytes is acp-replay-budget.ts messageBytes: the message as the ACP
// flattening writes it, images and files left out.
func messageBytes(m ai.ModelMessage) int {
	if !m.HasParts() {
		return len(m.Content) + 16
	}
	n := 16
	for _, p := range m.Parts {
		switch p.Type {
		case "text", "reasoning":
			n += len(p.Text)
		case "tool-call":
			n += len(p.ToolName) + len(jsStringify(p.Input)) + 16
		case "tool-result":
			if p.Output == nil {
				n += len("null")
			} else {
				n += len(jsStringify(p.Output))
			}
		case "file", "image":
		default:
			n += len(jsStringify(p))
		}
	}
	return n
}

// clipText keeps 70% from the head and the rest from the tail, counted in
// UTF-16 units as JS slices.
func clipText(text string, capChars int) string {
	n := jsLen(text)
	if n <= capChars {
		return text
	}
	u := utf16.Encode([]rune(text))
	head := capChars * 7 / 10
	tail := capChars - head
	return string(utf16.Decode(u[:head])) + "\n…[" + strconv.Itoa(n-capChars) + " characters left out]…\n" + string(utf16.Decode(u[n-tail:]))
}

func takeWin32Prefix(text string, budget int) string {
	if budget <= 0 || text == "" {
		return ""
	}
	units := 0
	extra := 0
	backslashes := 0
	end := 0
	for i, r := range text {
		nextUnits := units + utf16.RuneLen(r)
		nextExtra := extra
		nextBs := backslashes
		switch r {
		case '\\':
			nextBs++
		case '"':
			nextExtra += nextBs + 1
			nextBs = 0
		default:
			nextBs = 0
		}
		if nextUnits+nextExtra+nextBs > budget {
			break
		}
		units = nextUnits
		extra = nextExtra
		backslashes = nextBs
		end = i + len(string(r))
	}
	return text[:end]
}

func takeWin32Suffix(text string, budget int) string {
	if budget <= 0 || text == "" {
		return ""
	}
	runes := []rune(text)
	units := 0
	extra := 0
	beforeQuote := true
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		r := runes[i]
		nextUnits := units + utf16.RuneLen(r)
		nextExtra := extra
		nextBeforeQuote := beforeQuote
		switch r {
		case '"':
			nextExtra++
			nextBeforeQuote = true
		case '\\':
			if beforeQuote {
				nextExtra++
			}
		default:
			nextBeforeQuote = false
		}
		if nextUnits+nextExtra > budget {
			break
		}
		units = nextUnits
		extra = nextExtra
		beforeQuote = nextBeforeQuote
		start = i
	}
	return string(runes[start:])
}

func clipToWin32Chars(text string, maxChars int, headRatio float64) string {
	if Win32ArgChars(text) <= maxChars {
		return text
	}
	if maxChars <= 0 {
		return ""
	}
	n := jsLen(text)
	markerMax := Win32ArgChars("\n…[" + strconv.Itoa(n) + " characters left out]…\n")
	contentBudget := maxChars - markerMax
	if maxChars <= 64 || contentBudget <= 0 {
		if headRatio < 0.5 {
			return takeWin32Suffix(text, maxChars)
		}
		return takeWin32Prefix(text, maxChars)
	}
	headBudget := int(float64(contentBudget) * headRatio)
	tailBudget := contentBudget - headBudget
	prefix := takeWin32Prefix(text, headBudget)
	suffix := takeWin32Suffix(text, tailBudget)
	omitted := n - jsLen(prefix) - jsLen(suffix)
	if omitted <= 0 {
		if headRatio < 0.5 {
			return takeWin32Suffix(text, maxChars)
		}
		return takeWin32Prefix(text, maxChars)
	}
	out := prefix + "\n…[" + strconv.Itoa(omitted) + " characters left out]…\n" + suffix
	if Win32ArgChars(out) <= maxChars {
		return out
	}
	if headRatio < 0.5 {
		return takeWin32Suffix(text, maxChars)
	}
	return takeWin32Prefix(text, maxChars)
}

func clipPart(p ai.ModelPart, capChars int, role string) (ai.ModelPart, bool) {
	switch p.Type {
	case "text", "reasoning":
		if jsLen(p.Text) > capChars {
			p.Text = clipText(p.Text, capChars)
			return p, true
		}
	case "tool-call":
		in := jsStringify(p.Input)
		if jsLen(in) > capChars {
			p.Input = map[string]any{"truncated": clipText(in, capChars)}
			return p, true
		}
	case "tool-result":
		var out any
		if p.Output != nil {
			out = p.Output
		}
		s := jsStringify(out)
		if jsLen(s) > capChars {
			p.Output = &provider.ToolResultOutput{Type: "text", Value: clipText(s, capChars)}
			return p, true
		}
	case "file", "image":
		if role == "tool" {
			return p, false
		}
		mt := p.MediaType
		if mt == "" {
			mt = "file"
		}
		return ai.ModelPart{Type: "text", Text: "[" + mt + " attachment left out of this replay]"}, true
	}
	return p, false
}

func clipPartToWin32Chars(p ai.ModelPart, budget int, headRatio float64) (ai.ModelPart, bool) {
	if partWin32Chars(p) <= budget {
		return p, false
	}
	switch p.Type {
	case "text", "reasoning":
		next := clipToWin32Chars(p.Text, max(0, budget-4), headRatio)
		if next == p.Text {
			return p, false
		}
		p.Text = next
		return p, true
	case "tool-call":
		raw := jsStringify(p.Input)
		c := max(0, budget-Win32ArgChars(p.ToolName)-44)
		out := p
		out.Input = map[string]any{"truncated": clipToWin32Chars(raw, c, headRatio)}
		for c > 0 && partWin32Chars(out) > budget {
			c /= 2
			out.Input = map[string]any{"truncated": clipToWin32Chars(raw, c, headRatio)}
		}
		return out, true
	case "tool-result":
		var v any
		if p.Output != nil {
			v = p.Output
		}
		raw := jsStringify(v)
		c := max(0, budget-40)
		out := p
		out.Output = &provider.ToolResultOutput{Type: "text", Value: clipToWin32Chars(raw, c, headRatio)}
		for c > 0 && partWin32Chars(out) > budget {
			c /= 2
			out.Output = &provider.ToolResultOutput{Type: "text", Value: clipToWin32Chars(raw, c, headRatio)}
		}
		return out, true
	}
	return p, false
}

func clipMessage(m ai.ModelMessage, capChars int) (ai.ModelMessage, int) {
	if !m.HasParts() {
		if jsLen(m.Content) <= capChars {
			return m, 0
		}
		m.Content = clipText(m.Content, capChars)
		return m, 1
	}
	clipped := 0
	next := make([]ai.ModelPart, len(m.Parts))
	for i, p := range m.Parts {
		out, changed := clipPart(p, capChars, m.Role)
		if changed {
			clipped++
		}
		next[i] = out
	}
	if clipped == 0 {
		return m, 0
	}
	m.Parts = next
	return m, clipped
}

func clipMessageToWin32Chars(m ai.ModelMessage, targetChars int, headRatio float64) (ai.ModelMessage, int) {
	if MessageWin32Chars(m) <= targetChars {
		return m, 0
	}
	if !m.HasParts() {
		next := clipToWin32Chars(m.Content, max(0, targetChars-16), headRatio)
		if next == m.Content {
			return m, 0
		}
		m.Content = next
		return m, 1
	}
	excess := MessageWin32Chars(m) - targetChars
	clipped := 0
	next := make([]ai.ModelPart, 0, len(m.Parts))
	for i, p := range m.Parts {
		if excess <= 0 {
			next = append(next, p)
			continue
		}
		cost := partWin32Chars(p)
		if cost == 0 {
			next = append(next, p)
			continue
		}
		isLast := i == len(m.Parts)-1
		if !isLast && (p.Type == "text" || p.Type == "reasoning") && cost <= excess {
			excess -= cost
			clipped++
			continue
		}
		desired := max(4, cost-excess)
		out, changed := clipPartToWin32Chars(p, desired, headRatio)
		if changed {
			clipped++
		}
		if saved := cost - partWin32Chars(out); saved > 0 {
			excess -= saved
		}
		next = append(next, out)
	}
	if clipped == 0 {
		return m, 0
	}
	m.Parts = next
	return m, clipped
}

func omittedNote(count int) ai.ModelMessage {
	return ai.UserMessage("[The " + strconv.Itoa(count) + " earliest messages of this conversation were left out to fit the context window.]")
}

// BoundReplayMessages is boundAcpReplayMessages; partCharCap 0 = default.
func BoundReplayMessages(messages []ai.ModelMessage, maxTokens, partCharCap int) ReplayResult {
	return BoundReplayMessagesWithin(messages, maxTokens, 0, partCharCap)
}

// BoundReplayMessagesWithin is boundAcpReplayMessages with maxBytes (0 = no
// byte limit).
func BoundReplayMessagesWithin(messages []ai.ModelMessage, maxTokens, maxBytes, partCharCap int) ReplayResult {
	return BoundReplayMessagesForTurn(messages, ReplayBudget{
		MaxTokens:   maxTokens,
		MaxBytes:    maxBytes,
		PartCharCap: partCharCap,
	})
}

// BoundReplayMessagesForTurn is boundAcpReplayMessages with full token, byte,
// and Windows CreateProcessW UTF-16 char budgets (covering SystemPrompt).
func BoundReplayMessagesForTurn(messages []ai.ModelMessage, budget ReplayBudget) ReplayResult {
	maxBytes := budget.MaxBytes
	if maxBytes <= 0 {
		maxBytes = math.MaxInt
	}
	hasCharLimit := budget.MaxChars > 0
	maxChars := budget.MaxChars
	if !hasCharLimit {
		maxChars = math.MaxInt
	}
	listChars := func(list []ai.ModelMessage) int {
		n := 0
		for _, m := range list {
			n += MessageWin32Chars(m)
		}
		return n
	}
	fits := func(list []ai.ModelMessage, sys string) bool {
		tokens, bytesCount, chars := 0, 0, 0
		for _, m := range list {
			tokens += messageTokens(m)
			bytesCount += messageBytes(m)
			if hasCharLimit {
				chars += MessageWin32Chars(m)
			}
		}
		if tokens > budget.MaxTokens || bytesCount > maxBytes {
			return false
		}
		return !hasCharLimit || systemPromptWin32Chars(sys)+chars <= maxChars
	}
	unchanged := ReplayResult{Messages: messages, SystemPrompt: budget.SystemPrompt}
	lastUser := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		if hasCharLimit && budget.SystemPrompt != "" && systemPromptWin32Chars(budget.SystemPrompt)+listChars(messages) > maxChars {
			avail := max(0, maxChars-listChars(messages)-16)
			if clippedSys := clipToWin32Chars(budget.SystemPrompt, avail, 0.7); clippedSys != budget.SystemPrompt {
				return ReplayResult{
					Messages:            messages,
					SystemPrompt:        clippedSys,
					SystemPromptClipped: true,
					ClippedParts:        1,
					Changed:             true,
				}
			}
		}
		return unchanged
	}
	if fits(messages, budget.SystemPrompt) {
		return unchanged
	}

	leadingSystem := 0
	for leadingSystem < lastUser && messages[leadingSystem].Role == "system" {
		leadingSystem++
	}
	hasOlderHistory := lastUser > leadingSystem

	capChars := budget.PartCharCap
	if capChars <= 0 {
		capChars = ReplayPartCharCap
	}
	clippedParts := 0
	clipped := make([]ai.ModelMessage, len(messages))
	for i, m := range messages {
		if i == lastUser {
			clipped[i] = m
			continue
		}
		out, n := clipMessage(m, capChars)
		clippedParts += n
		clipped[i] = out
	}

	currentSystem := budget.SystemPrompt
	systemClipped := false
	if hasCharLimit && currentSystem != "" && systemPromptWin32Chars(currentSystem)+listChars(clipped) > maxChars {
		fixedTailChars := listChars(clipped[lastUser:])
		minSys := min(systemPromptWin32Chars(currentSystem), int(float64(maxChars)*0.15))
		availWithTail := maxChars - fixedTailChars
		desiredSys := availWithTail
		if hasOlderHistory {
			desiredSys = max(maxChars/2, maxChars-listChars(clipped))
		}
		sysAllowance := max(minSys, min(desiredSys, availWithTail))
		if nextSys := clipToWin32Chars(currentSystem, max(0, sysAllowance-16), 0.7); nextSys != currentSystem {
			currentSystem = nextSys
			systemClipped = true
			clippedParts++
		}
	}

	resultWith := func(outMessages []ai.ModelMessage, omitted int) ReplayResult {
		return ReplayResult{
			Messages:            outMessages,
			SystemPrompt:        currentSystem,
			SystemPromptClipped: systemClipped,
			OmittedMessages:     omitted,
			ClippedParts:        clippedParts,
			Changed:             true,
		}
	}

	if fits(clipped, currentSystem) {
		onlySys := systemClipped && clippedParts == 1
		if onlySys {
			return resultWith(messages, 0)
		}
		return resultWith(clipped, 0)
	}

	sizes := make([]int, len(clipped))
	byteSizes := make([]int, len(clipped))
	var charSizes []int
	if hasCharLimit {
		charSizes = make([]int, len(clipped))
	}
	for i, m := range clipped {
		sizes[i] = messageTokens(m)
		byteSizes[i] = messageBytes(m)
		if hasCharLimit {
			charSizes[i] = MessageWin32Chars(m)
		}
	}
	fixed, fixedBytes, fixedChars := 0, 0, 0
	for i := range sizes {
		if i < leadingSystem || i >= lastUser {
			fixed += sizes[i]
			fixedBytes += byteSizes[i]
			if hasCharLimit {
				fixedChars += charSizes[i]
			}
		}
	}
	note := omittedNote(len(messages))
	remaining := budget.MaxTokens - fixed - messageTokens(note)
	remainingBytes := maxBytes - fixedBytes - messageBytes(note)
	remainingChars := math.MaxInt
	if hasCharLimit {
		remainingChars = maxChars - systemPromptWin32Chars(currentSystem) - fixedChars - MessageWin32Chars(note)
	}
	start, used, usedBytes, usedChars := lastUser, 0, 0, 0
	for i := lastUser - 1; i >= leadingSystem; i-- {
		used += sizes[i]
		usedBytes += byteSizes[i]
		if hasCharLimit {
			usedChars += charSizes[i]
		}
		if used > remaining || usedBytes > remainingBytes || usedChars > remainingChars {
			break
		}
		if clipped[i].Role == "user" {
			start = i
		}
	}
	omitted := start - leadingSystem
	var outMessages []ai.ModelMessage
	if omitted == 0 {
		outMessages = clipped
	} else {
		outMessages = append(append(append([]ai.ModelMessage{}, clipped[:leadingSystem]...), omittedNote(omitted)), clipped[start:]...)
	}

	if hasCharLimit && systemPromptWin32Chars(currentSystem)+listChars(outMessages) > maxChars {
		outMessages = append([]ai.ModelMessage(nil), outMessages...)
		totalOver := func() int {
			return systemPromptWin32Chars(currentSystem) + listChars(outMessages) - maxChars
		}
		for i := 0; i < leadingSystem && totalOver() > 0; i++ {
			cur := MessageWin32Chars(outMessages[i])
			out, n := clipMessageToWin32Chars(outMessages[i], max(16, cur-totalOver()), 0.7)
			if n > 0 {
				outMessages[i] = out
				clippedParts += n
			}
		}
		tailStart := leadingSystem
		if omitted > 0 {
			tailStart = leadingSystem + 1
		}
		for i := tailStart; i < len(outMessages) && totalOver() > 0; i++ {
			cur := MessageWin32Chars(outMessages[i])
			out, n := clipMessageToWin32Chars(outMessages[i], max(16, cur-totalOver()), 0.3)
			if n > 0 {
				outMessages[i] = out
				clippedParts += n
			}
		}
		if currentSystem != "" && totalOver() > 0 {
			avail := max(0, maxChars-listChars(outMessages)-16)
			if nextSys := clipToWin32Chars(currentSystem, avail, 0.7); nextSys != currentSystem {
				currentSystem = nextSys
				if !systemClipped {
					systemClipped = true
					clippedParts++
				}
			}
		}
	}

	return resultWith(outMessages, omitted)
}
