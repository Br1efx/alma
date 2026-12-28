package app

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Context image retention limit: chat.contextImageLimit (0 = unlimited,
// 1/3/5/7 = automatically keep only the newest N active context images when
// sending requests to the model; earlier images remain visible in chat
// history). Bots and individual threads can override or inherit this default.

const (
	contextImageLimitPath   = "chat.contextImageLimit"
	contextImageLimitAnchor = "settings-chat-context-image-limit"
)

// contextImageLimitPresets are the choices offered in Settings, Bot Profile,
// and the Context Usage popover (0 = unlimited).
var contextImageLimitPresets = []int{1, 3, 5, 7, 0}

func init() {
	if _, ok := settingsDefaults[contextImageLimitPath]; !ok {
		settingsDefaults[contextImageLimitPath] = 0.0
	}
}

// contextImageLimitVal converts a stored setting value to a non-negative int
// (0 = unlimited).
func contextImageLimitVal(v any) int {
	switch x := v.(type) {
	case float64:
		if x > 0 {
			return int(x)
		}
	case int:
		if x > 0 {
			return x
		}
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		if s == "unlimited" || s == "" {
			return 0
		}
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// contextImageLimitShortLabel formats a limit compactly for segmented controls
// and chips: "1", "3", "5", "7", or "Unlimited".
func contextImageLimitShortLabel(n int) string {
	if n <= 0 {
		return i18n.T("settings.chat.contextImageLimit.unlimited", "Unlimited")
	}
	return strconv.Itoa(n)
}

// contextImageLimitCountLabel formats a limit for dropdown options:
// "Unlimited", "1 image", or "{{count}} images".
func contextImageLimitCountLabel(n int) string {
	if n <= 0 {
		return i18n.T("settings.chat.contextImageLimit.unlimited", "Unlimited")
	}
	if n == 1 {
		return i18n.T("settings.chat.contextImageLimit.count_one", "1 image")
	}
	return i18n.T("settings.chat.contextImageLimit.count_other", "{{count}} images", "count", strconv.Itoa(n))
}

// chatContextImageLimitRow renders the global default context image limit
// selector in Settings -> Chat -> Context.
func (a *App) chatContextImageLimitRow(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	cur := contextImageLimitVal(s.get(contextImageLimitPath))
	choices := contextImageLimitPresets
	if !slices.Contains(choices, cur) {
		choices = append([]int{cur}, choices...)
	}
	opts := make([]selOpt, 0, len(choices))
	for _, n := range choices {
		opts = append(opts, selOpt{strconv.Itoa(n), contextImageLimitShortLabel(n)})
	}
	a2Mark(c, p, contextImageLimitAnchor, sRowOf(c.Key("context-image-limit"), p, sRowSpec{
		title: T("settings.chat.contextImageLimit.title", "Images kept in context"),
		desc:  T("settings.chat.contextImageLimit.description", "Keep only the most recent active images when sending requests to the model. Earlier images remain visible in chat history."),
		reset: s.resetFor(contextImageLimitPath),
		control: func() {
			if v, ok := sSegmented(c, p, contextImageLimitPath, strconv.Itoa(cur), opts); ok {
				n, _ := strconv.Atoi(v)
				s.set(contextImageLimitPath, float64(n))
			}
		}}))
}

// botContextImageLimitOpts builds the select options for a bot's default
// context image limit, showing the current global default in the inherit row.
func (a *App) botContextImageLimitOpts(cur string) []selOpt {
	T := i18n.T
	globalLim := contextImageLimitVal(a.sw.get(contextImageLimitPath))
	opts := []selOpt{
		{value: "", label: T("settings.bots.contextImageLimitDefault", "Default ({{value}})", "value", contextImageLimitCountLabel(globalLim))},
	}
	seen := map[string]bool{"": true}
	for _, n := range contextImageLimitPresets {
		k := strconv.Itoa(n)
		seen[k] = true
		opts = append(opts, selOpt{value: k, label: contextImageLimitCountLabel(n)})
	}
	if cur != "" && !seen[cur] {
		if n, err := strconv.Atoi(cur); err == nil && n >= 0 {
			opts = append(opts, selOpt{value: cur, label: contextImageLimitCountLabel(n)})
		}
	}
	return opts
}
