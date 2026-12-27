package cronops

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// RecentConversation is cronService.ts recentConversation(messages, 8,
// 400): the last few things said in a conversation (the rows of
// getActivePathMessages), for a run that works beside it. G249: the busy
// main conversation's side reply reads it. A long one keeps its start and
// its end, where the question or the offer is; the newest reply gets the
// most room (Discord: fan, "she forgets what she just said").
func RecentConversation(messages []any) string {
	const max, clipAt, lastReplyAt = 8, 400, 1600
	if len(messages) > 24 {
		messages = messages[len(messages)-24:]
	}
	type said struct{ role, text string }
	var all []said
	for _, v := range messages {
		m, _ := jsonx.AsObject(v)
		if m == nil {
			continue
		}
		msg, _ := jsonx.AsObject(m.Val("message"))
		if msg == nil {
			continue
		}
		role, _ := msg.Val("role").(string)
		if role != "user" && role != "assistant" {
			continue
		}
		parts, _ := msg.Val("parts").([]any)
		var texts []string
		for _, p := range parts {
			po, _ := jsonx.AsObject(p)
			if po == nil || po.Val("type") != "text" {
				continue
			}
			if t, ok := po.Val("text").(string); ok {
				texts = append(texts, t)
			}
		}
		text := jsonx.TrimJS(collapseJSSpace(strings.Join(texts, " ")))
		// Earlier routine prompts are not the conversation.
		if text == "" || cronPromptRe.MatchString(text) {
			continue
		}
		all = append(all, said{role, text})
	}
	if len(all) > max {
		all = all[len(all)-max:]
	}
	last := -1
	for i, l := range all {
		if l.role == "assistant" {
			last = i
		}
	}
	lines := make([]string, len(all))
	for i, l := range all {
		at := clipAt
		if i == last {
			at = lastReplyAt
		}
		lines[i] = l.role + ": " + clipMiddle(l.text, at)
	}
	return strings.Join(lines, "\n")
}

// clipMiddle is clipMiddle(text, max): over max UTF-16 units, the first
// quarter and the last three, no surrogate pair cut in two.
func clipMiddle(text string, max int) string {
	u := utf16.Encode([]rune(text))
	if len(u) <= max {
		return text
	}
	head, tail := max/4, len(u)-(max-max/4)
	if u[head-1] >= 0xD800 && u[head-1] < 0xDC00 {
		head--
	}
	if u[tail] >= 0xDC00 && u[tail] < 0xE000 {
		tail++
	}
	return string(utf16.Decode(u[:head])) + " … " + string(utf16.Decode(u[tail:]))
}

// collapseJSSpace is s.replace(/\s+/g, ' ').
func collapseJSSpace(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if jsonx.IsJSSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// EarlierMatches searches user/assistant messages older than the latest 8
// (already covered by RecentConversation) for keyword overlap with query.
// It returns up to 3 matching lines in chronological order, each clipped to
// 300 UTF-16 units, or "" when nothing matches. Used by the busy main
// conversation's side reply so it can see earlier evidence without a tool
// call or extra DB query (yetone/alma#424).
func EarlierMatches(messages []any, query string) string {
	const (
		recentWindow = 8
		scanLimit    = 200
		maxMatches   = 3
		clipAt       = 300
	)
	terms := earlierQueryTerms(query)
	if len(terms) == 0 || len(messages) == 0 {
		return ""
	}
	type said struct {
		idx        int
		role, text string
	}
	var all []said
	for _, v := range messages {
		m, _ := jsonx.AsObject(v)
		if m == nil {
			continue
		}
		msg, _ := jsonx.AsObject(m.Val("message"))
		if msg == nil {
			continue
		}
		role, _ := msg.Val("role").(string)
		if role != "user" && role != "assistant" {
			continue
		}
		parts, _ := msg.Val("parts").([]any)
		var texts []string
		for _, p := range parts {
			po, _ := jsonx.AsObject(p)
			if po == nil || po.Val("type") != "text" {
				continue
			}
			if t, ok := po.Val("text").(string); ok {
				texts = append(texts, t)
			}
		}
		text := jsonx.TrimJS(collapseJSSpace(strings.Join(texts, " ")))
		if text == "" || cronPromptRe.MatchString(text) {
			continue
		}
		all = append(all, said{idx: len(all), role: role, text: text})
	}
	if len(all) <= recentWindow {
		return ""
	}
	older := all[:len(all)-recentWindow]
	if len(older) > scanLimit {
		older = older[len(older)-scanLimit:]
	}
	type hit struct {
		said
		score int
	}
	var hits []hit
	for _, s := range older {
		low := strings.ToLower(s.text)
		score := 0
		for _, term := range terms {
			if strings.Contains(low, term) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{said: s, score: score})
		}
	}
	if len(hits) == 0 {
		return ""
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].idx > hits[j].idx
	})
	if len(hits) > maxMatches {
		hits = hits[:maxMatches]
	}
	sort.Slice(hits, func(i, j int) bool {
		return hits[i].idx < hits[j].idx
	})
	lines := make([]string, len(hits))
	for i, h := range hits {
		lines[i] = h.role + ": " + clipMiddle(h.text, clipAt)
	}
	return strings.Join(lines, "\n")
}

func isCJK(r rune) bool {
	return (r >= 0x3040 && r <= 0x30ff) ||
		(r >= 0x3400 && r <= 0x9fff) ||
		(r >= 0xac00 && r <= 0xd7af)
}

func isCJKStop(r rune) bool {
	switch r {
	case '的', '了', '是', '在', '我', '你', '他', '她', '它', '这', '那',
		'吗', '呢', '吧', '啊', '哦', '嗯', '就', '都', '也', '还', '有',
		'没', '不', '很', '真', '要', '会', '能', '可', '以', '为', '啥',
		'什', '么', '怎', '样', '个', '点', '下', '上', '中', '看', '说',
		'去', '来', '做', '把', '被', '给', '对', '和', '跟', '或', '之',
		'到', '过', '着', '但', '而', '因', '所', '只', '再', '先', '后',
		'问', '回', '让', '想', '刚', '才', '太', '好', '坏', '错':
		return true
	}
	return false
}

var asciiStop = map[string]bool{
	"the": true, "and": true, "for": true, "that": true, "this": true,
	"with": true, "have": true, "from": true, "your": true, "what": true,
	"when": true, "where": true, "why": true, "how": true, "did": true,
	"does": true, "not": true, "you": true, "are": true, "was": true,
	"were": true, "will": true, "can": true, "could": true, "would": true,
	"should": true, "about": true, "just": true, "still": true, "been": true,
	"also": true, "into": true, "out": true, "there": true, "here": true,
}

// earlierQueryTerms extracts deduplicated ASCII words (>=3 chars) and CJK
// content bigrams from query, capped to keep matching fast.
func earlierQueryTerms(query string) []string {
	const maxTerms = 24
	seen := map[string]bool{}
	var terms []string
	add := func(t string) {
		if len(terms) >= maxTerms || seen[t] {
			return
		}
		seen[t] = true
		terms = append(terms, t)
	}
	var word []rune
	var cjk []rune
	flushWord := func() {
		if len(word) >= 3 {
			w := strings.ToLower(string(word))
			if !asciiStop[w] {
				add(w)
			}
		}
		word = word[:0]
	}
	flushCJK := func() {
		for i := 0; i+1 < len(cjk); i++ {
			if isCJKStop(cjk[i]) || isCJKStop(cjk[i+1]) {
				continue
			}
			add(string(cjk[i : i+2]))
		}
		cjk = cjk[:0]
	}
	for _, r := range query {
		switch {
		case isCJK(r):
			flushWord()
			cjk = append(cjk, r)
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return terms
}
