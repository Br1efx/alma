package acpsession

import (
	"strings"
	"unicode/utf8"
)

// MaxSessionTitleRunes mirrors ACP_SESSION_TITLE_MAX_LENGTH in
// electron/acp-session-title.ts.
const MaxSessionTitleRunes = 100

var titleQuotePairs = map[rune]rune{
	'"':  '"',
	'\'': '\'',
	'“':  '”',
	'‘':  '’',
	'「':  '」',
	'`':  '`',
}

// unquoteTitle mirrors electron/title-quotes.ts: drops quotes wrapping the
// entire title, and only those.
func unquoteTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if utf8.RuneCountInString(s) < 2 {
		return s
	}
	open, openSize := utf8.DecodeRuneInString(s)
	closeRune, ok := titleQuotePairs[open]
	if !ok {
		return s
	}
	last, closeSize := utf8.DecodeLastRuneInString(s)
	if last != closeRune {
		return s
	}
	inner := s[openSize : len(s)-closeSize]
	if !strings.ContainsRune(inner, open) && !strings.ContainsRune(inner, closeRune) {
		return strings.TrimSpace(inner)
	}
	return s
}

// ExtractSessionTitle returns the cleaned title from an ACP
// session_info_update notification update, or ("", false) when absent or
// invalid.
func ExtractSessionTitle(update map[string]any) (string, bool) {
	if update == nil || str(update["sessionUpdate"]) != "session_info_update" {
		return "", false
	}
	raw, ok := update["title"].(string)
	if !ok {
		return "", false
	}
	title := strings.TrimSpace(unquoteTitle(raw))
	if title == "" || title == "New Chat" || utf8.RuneCountInString(title) > MaxSessionTitleRunes {
		return "", false
	}
	return title, true
}
