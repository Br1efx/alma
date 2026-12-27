package bots

import (
	"slices"
	"sort"
	"strings"
	"unicode"
)

// mention is one "@name" in a folded text.
type mention struct {
	at, end int
	all     bool  // "@all"
	bots    []int // the candidates it names, by index
}

// mentionLabel is one way to write a candidate after "@"; bot is -1 for
// "all".
type mentionLabel struct {
	runes []rune
	bot   int
}

// ExtractMentionedBots finds ordered, deduplicated bots mentioned in text.
// Supports @slug, @name (with or without the emoji in it), text written
// without spaces around a name, and optional bare-name matching.
func ExtractMentionedBots(text string, candidates []BotProfile, excludeBotID string, maxCount int, matchBareName bool) []BotProfile {
	if strings.TrimSpace(text) == "" || len(candidates) == 0 {
		return nil
	}
	if maxCount <= 0 {
		maxCount = 3
	}
	usable := func(b BotProfile) bool {
		return b.Enabled && (excludeBotID == "" || b.ID != excludeBotID)
	}
	rs, found := resolveMentions(text, candidates)
	if slices.ContainsFunc(found, func(m mention) bool { return m.all }) {
		out := make([]BotProfile, 0, len(candidates))
		for _, bot := range candidates {
			if usable(bot) && len(out) < maxCount {
				out = append(out, bot)
			}
		}
		return out
	}

	type hit struct {
		idx int
		bot BotProfile
	}
	var hits []hit
	seen := map[string]bool{}
	for _, m := range found {
		for _, i := range m.bots {
			if b := candidates[i]; usable(b) && !seen[b.ID] {
				seen[b.ID] = true
				hits = append(hits, hit{idx: m.at, bot: b})
			}
		}
	}
	if matchBareName {
		// What an "@" already names is not a bare name of another bot.
		for _, m := range found {
			for i := m.at; i < m.end; i++ {
				rs[i] = '\n'
			}
		}
		rest := string(rs)
		for _, bot := range candidates {
			if !usable(bot) || seen[bot.ID] {
				continue
			}
			idx := findBareMention(rest, string(foldMention(bot.Slug)), true)
			name := string(foldMention(strings.TrimSpace(bot.Name)))
			if idx < 0 && len([]rune(name)) >= 2 {
				idx = findBareMention(rest, name, isASCIIWordish(name))
			}
			if idx >= 0 {
				seen[bot.ID] = true
				hits = append(hits, hit{idx: len([]rune(rest[:idx])), bot: bot})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].idx < hits[j].idx })
	if len(hits) > maxCount {
		hits = hits[:maxCount]
	}
	out := make([]BotProfile, len(hits))
	for i, h := range hits {
		out[i] = h.bot
	}
	return out
}

// mentionsAll reports an "@all" in text that is not the start of a
// candidate's own name.
func mentionsAll(text string, candidates []BotProfile) bool {
	return slices.ContainsFunc(findMentions(foldMention(text), candidates), func(m mention) bool { return m.all })
}

// resolveMentions folds text and finds its "@name" mentions. Plain "@name"
// mentions (plus explicit "@[label](alma://bot/...)") are resolved first; when
// none match, inline text/knowledge reference chips such as
// "@[磐石叫你呢](alma://crystal/...)" are unwrapped to "@label" and scanned so an
// accidental picker selection on "@name..." still routes to that bot, while
// structured resource links (file, thread, project, ...) are left alone (#701).
func resolveMentions(text string, candidates []BotProfile) ([]rune, []mention) {
	rs := foldMention(text)
	if hasInlineChip(rs) {
		rs = unwrapMentionChips(rs, true)
	}
	found := findMentions(rs, candidates)
	if len(found) > 0 || !hasInlineChip(rs) {
		return rs, found
	}
	unwrapped := unwrapMentionChips(rs, false)
	if slices.Equal(unwrapped, rs) {
		return rs, nil
	}
	var botOnly []mention
	for _, m := range findMentions(unwrapped, candidates) {
		if len(m.bots) > 0 {
			botOnly = append(botOnly, m)
		}
	}
	if len(botOnly) > 0 {
		return unwrapped, botOnly
	}
	return rs, nil
}

func hasInlineChip(rs []rune) bool {
	for i := 0; i+1 < len(rs); i++ {
		if rs[i] == '@' && rs[i+1] == '[' {
			return true
		}
	}
	return false
}

func unwrapMentionChipKind(kind string, botOnly bool) bool {
	if botOnly {
		return kind == "bot"
	}
	switch kind {
	case "bot", "agent", "crystal", "memory", "snippet", "scratch", "bundle", "rearview":
		return true
	}
	return false
}

var inlineAlmaPrefix = []rune("(alma://")

// matchInlineChip parses "@[label](alma://<kind>/<id>)" at rs[i] (after
// foldMention has lowercased and normalized "@").
func matchInlineChip(rs []rune, i int) (label []rune, kind string, end int, ok bool) {
	if i+2 >= len(rs) || rs[i] != '@' || rs[i+1] != '[' {
		return nil, "", 0, false
	}
	j := i + 2
	for j < len(rs) && rs[j] != ']' {
		if rs[j] == '\n' || j-(i+2) >= 200 {
			return nil, "", 0, false
		}
		j++
	}
	if j == i+2 || j >= len(rs) {
		return nil, "", 0, false
	}
	uStart := j + 1
	if uStart+len(inlineAlmaPrefix) >= len(rs) || !slices.Equal(rs[uStart:uStart+len(inlineAlmaPrefix)], inlineAlmaPrefix) {
		return nil, "", 0, false
	}
	uStart += len(inlineAlmaPrefix)
	k := uStart
	for k < len(rs) && rs[k] != ')' {
		if rs[k] == '(' || rs[k] == '\n' || unicode.IsSpace(rs[k]) {
			return nil, "", 0, false
		}
		k++
	}
	if k >= len(rs) {
		return nil, "", 0, false
	}
	rest := rs[uStart:k]
	slash := slices.Index(rest, '/')
	if slash <= 0 || slash >= len(rest)-1 {
		return nil, "", 0, false
	}
	return rs[i+2 : j], string(rest[:slash]), k + 1, true
}

func unwrapMentionChips(rs []rune, botOnly bool) []rune {
	out := make([]rune, 0, len(rs))
	for i := 0; i < len(rs); {
		if rs[i] == '@' {
			if label, kind, end, ok := matchInlineChip(rs, i); ok && unwrapMentionChipKind(kind, botOnly) {
				out = append(out, '@')
				out = append(out, label...)
				if len(label) > 0 && isSpacedWord(label[len(label)-1]) && end < len(rs) && isSpacedWord(rs[end]) {
					out = append(out, ' ')
				}
				i = end
				continue
			}
		}
		out = append(out, rs[i])
		i++
	}
	return out
}

// findMentions reads every "@" of a folded text. Of the names that fit at
// one "@", the longest is meant: "@磐石二号" is not 磐石. Candidates that
// share that name are all named.
func findMentions(rs []rune, candidates []BotProfile) []mention {
	if !slices.Contains(rs, '@') {
		return nil
	}
	labels := mentionLabels(candidates)
	var out []mention
	for i, r := range rs {
		if r != '@' || !mentionStarts(rs[:i]) {
			continue
		}
		rest := rs[i+1:]
		m, longest := mention{at: i}, 0
		for _, l := range labels {
			n := len(l.runes)
			if n < longest || n > len(rest) || !slices.Equal(rest[:n], l.runes) || !mentionEnds(l.runes, rest[n:]) {
				continue
			}
			if n > longest {
				m, longest = mention{at: i, end: i + 1 + n}, n
			}
			if l.bot < 0 {
				m.all = true
			} else if !slices.Contains(m.bots, l.bot) {
				m.bots = append(m.bots, l.bot)
			}
		}
		if longest > 0 {
			out = append(out, m)
		}
	}
	return out
}

func mentionLabels(candidates []BotProfile) []mentionLabel {
	out := []mentionLabel{{runes: []rune("all"), bot: -1}}
	for i, b := range candidates {
		name := string(foldMention(strings.TrimSpace(b.Name)))
		for _, s := range []string{string(foldMention(b.Slug)), name, plainName(name)} {
			if s != "" {
				out = append(out, mentionLabel{runes: []rune(s), bot: i})
			}
		}
	}
	return out
}

// foldMention puts text and names in one form: lower case, plain spaces, an
// ASCII "@", and no variation selectors (⚒ and ⚒️ are one emoji typed by two
// keyboards).
func foldMention(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 0xFE00 && r <= 0xFE0F:
			continue
		case r == '＠':
			r = '@'
		case r != '\n' && unicode.IsSpace(r):
			r = ' '
		default:
			r = unicode.ToLower(r)
		}
		out = append(out, r)
	}
	return out
}

// plainName is a folded name without its emoji: people type "@磐石" for 磐石 🪨.
func plainName(name string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.So, unicode.Sk) || r == 0x200D || r == 0x20E3 {
			return -1
		}
		return r
	}, name)), " ")
}

// mentionStarts reports whether an "@" after before can start a mention: not
// inside an address (me@alma.dev) or a path (x.com/@alma). Chinese and
// Japanese put no space before it.
func mentionStarts(before []rune) bool {
	if len(before) == 0 {
		return true
	}
	r := before[len(before)-1]
	return r != '/' && r != '@' && !isSpacedWord(r)
}

// mentionEnds reports whether a name is over where rest begins. One in a
// script that puts spaces between words ends with its word; one in a script
// that does not may run straight into the sentence ("@磐石你看下"), unless
// it is a single character, which starts too many other words.
func mentionEnds(name, rest []rune) bool {
	if len(rest) == 0 {
		return true
	}
	last, next := name[len(name)-1], rest[0]
	if !isSpacedWord(last) {
		return len(name) > 1 || !isWordRune(next)
	}
	switch next {
	case '@':
		return false
	case '-', '/':
		return len(rest) == 1 || !isSpacedWord(rest[1])
	}
	return !isSpacedWord(next)
}

// isSpacedWord is a letter or digit of a script written with spaces between
// words. Korean counts as one without: particles follow a name directly.
func isSpacedWord(r rune) bool {
	return isWordRune(r) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul,
		unicode.Bopomofo, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar)
}
