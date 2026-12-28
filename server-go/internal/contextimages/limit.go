package contextimages

import (
	"context"
	"database/sql"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// LimitUnlimited keeps all context images (no automatic cap).
	LimitUnlimited = 0
	// DefaultLimit is the fallback global limit when unset.
	DefaultLimit = LimitUnlimited
)

// LimitPresets are the standard choices exposed in settings and pickers:
// keep the newest 1/3/5/7 active images, or unlimited (0).
var LimitPresets = []int{1, 3, 5, 7, LimitUnlimited}

// LimitResolution describes the effective context image limit for a thread
// and which configuration tier provided it ("thread", "bot", or "global").
type LimitResolution struct {
	Effective int
	Source    string // "thread" | "bot" | "global"
	Thread    *int
	Bot       *int
	BotID     string
	BotName   string
	Global    int
}

// Object serializes r for JSON responses.
func (r LimitResolution) Object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("effective", float64(r.Effective))
	o.Set("source", r.Source)
	if r.Thread != nil {
		o.Set("thread", float64(*r.Thread))
	} else {
		o.Set("thread", nil)
	}
	if r.Bot != nil {
		o.Set("bot", float64(*r.Bot))
	} else {
		o.Set("bot", nil)
	}
	if r.BotID != "" {
		o.Set("botId", r.BotID)
	}
	if r.BotName != "" {
		o.Set("botName", r.BotName)
	}
	o.Set("global", float64(r.Global))
	return o
}

// ParseLimit parses a concrete limit value: 0 or "unlimited" means unlimited;
// a positive whole number means keep the newest N images.
func ParseLimit(raw any) (int, bool) {
	switch v := raw.(type) {
	case int:
		if v < 0 {
			return 0, false
		}
		return v, true
	case int64:
		if v < 0 {
			return 0, false
		}
		return int(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		if s == "unlimited" {
			return LimitUnlimited, true
		}
		if s == "" {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

// ParseOptionalLimit parses a nullable/inheritable limit value: nil, "",
// "inherit", or "default" clears the override (returns nil, true); otherwise
// delegates to ParseLimit.
func ParseOptionalLimit(raw any) (*int, bool) {
	if raw == nil {
		return nil, true
	}
	if s, ok := raw.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "", "inherit", "default":
			return nil, true
		}
	}
	n, ok := ParseLimit(raw)
	if !ok {
		return nil, false
	}
	return &n, true
}

func metadataField(metadata any, key string) any {
	switch m := metadata.(type) {
	case *jsonx.Object:
		if m != nil {
			return m.Val(key)
		}
	case jsonx.Raw:
		v, _ := jsonx.RawField(m, key)
		return v
	}
	return nil
}

// ThreadLimit reads metadata.contextImageLimit; returns nil when unset (inherit).
func ThreadLimit(metadata any) *int {
	raw := metadataField(metadata, "contextImageLimit")
	if raw == nil {
		return nil
	}
	n, ok := ParseLimit(raw)
	if !ok {
		return nil
	}
	return &n
}

// Inclusions reads metadata.contextImageInclusions: the set of image keys
// manually pinned back into context despite the active limit.
func Inclusions(metadata any) map[string]bool {
	list := metadataField(metadata, "contextImageInclusions")
	set := map[string]bool{}
	if arr, ok := list.([]any); ok {
		for _, k := range arr {
			if s, ok := k.(string); ok && s != "" {
				set[s] = true
			}
		}
	}
	return set
}

// InclusionsSlice returns deduplicated manually-included keys preserving order.
func InclusionsSlice(metadata any) []string {
	list := metadataField(metadata, "contextImageInclusions")
	out := []string{}
	seen := map[string]bool{}
	if arr, ok := list.([]any); ok {
		for _, k := range arr {
			if s, ok := k.(string); ok && s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// ResolveLimit resolves Thread -> Bot -> Global precedence.
func ResolveLimit(threadLimit, botLimit *int, globalLimit int, botID, botName string) LimitResolution {
	if globalLimit < 0 {
		globalLimit = DefaultLimit
	}
	res := LimitResolution{
		Effective: globalLimit,
		Source:    "global",
		Thread:    cloneIntPtr(threadLimit),
		Bot:       cloneIntPtr(botLimit),
		BotID:     botID,
		BotName:   botName,
		Global:    globalLimit,
	}
	if threadLimit != nil {
		res.Effective = *threadLimit
		res.Source = "thread"
		return res
	}
	if botLimit != nil {
		res.Effective = *botLimit
		res.Source = "bot"
		return res
	}
	return res
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// GlobalLimit reads chat.contextImageLimit from app_settings (default 0 = unlimited).
func GlobalLimit(ctx context.Context, db *sql.DB) int {
	if db == nil {
		return DefaultLimit
	}
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		return DefaultLimit
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return DefaultLimit
	}
	if o, ok := jsonx.AsObject(v); ok {
		if chat, ok := jsonx.AsObject(o.Val("chat")); ok {
			if n, ok := ParseLimit(chat.Val("contextImageLimit")); ok {
				return n
			}
		}
	}
	return DefaultLimit
}

// ThreadBotID finds the bot id associated with threadID via its metadata
// (botLane, personalRun, botDm, botRoutine, botChat) or bots.dm_thread_id.
func ThreadBotID(ctx context.Context, db *sql.DB, threadID string, metadata any) string {
	var md *jsonx.Object
	switch m := metadata.(type) {
	case *jsonx.Object:
		md = m
	case jsonx.Raw:
		if v, err := jsonx.Parse([]byte(m)); err == nil {
			md, _ = jsonx.AsObject(v)
		}
	}
	if md != nil {
		for _, key := range []string{"botLane", "personalRun", "botDm", "botRoutine", "botChat"} {
			if o, ok := jsonx.AsObject(md.Val(key)); ok && o != nil {
				if id, _ := o.Val("botId").(string); id != "" {
					return id
				}
			}
		}
	}
	if db != nil && threadID != "" {
		var id string
		if err := db.QueryRowContext(ctx, `SELECT id FROM bots WHERE dm_thread_id = ? LIMIT 1`, threadID).Scan(&id); err == nil && id != "" {
			return id
		}
	}
	return ""
}

// ResolveForThread resolves the effective context image limit for threadID
// using Thread metadata -> Bot setting -> Global app_settings.
func ResolveForThread(ctx context.Context, db *sql.DB, threadID string, metadata any) LimitResolution {
	globalLimit := GlobalLimit(ctx, db)
	threadLimit := ThreadLimit(metadata)
	botID := ThreadBotID(ctx, db, threadID, metadata)
	var botName string
	var botLimit *int
	if db != nil && botID != "" {
		var name sql.NullString
		var lim sql.NullInt64
		if err := db.QueryRowContext(ctx, `SELECT name, context_image_limit FROM bots WHERE id = ? LIMIT 1`, botID).Scan(&name, &lim); err == nil {
			if name.Valid {
				botName = name.String
			}
			if lim.Valid && lim.Int64 >= 0 {
				v := int(lim.Int64)
				botLimit = &v
			}
		}
	}
	return ResolveLimit(threadLimit, botLimit, globalLimit, botID, botName)
}

// WindowSet returns the keys within the newest `limit` unique images.
// Returns nil when limit <= 0 or all images fit in the window (meaning all
// images are in the window).
func WindowSet(images []Image, limit int) map[string]bool {
	if limit <= 0 {
		return nil
	}
	latest := Latest(images)
	if len(latest) <= limit {
		return nil
	}
	win := make(map[string]bool, limit)
	for _, img := range latest[len(latest)-limit:] {
		win[img.Key] = true
	}
	return win
}

// EffectiveExclusions combines manual exclusions, manual inclusions, and the
// active limit over images. Returns (effectiveExcluded, autoExcludedByLimit):
//   - manualExcluded keys are always excluded;
//   - manualIncluded keys (unless also in manualExcluded) stay included even
//     when outside the newest-N window;
//   - any remaining image outside the newest-N window is auto-excluded by limit.
func EffectiveExclusions(images []Image, limit int, manualExcluded, manualIncluded map[string]bool) (effective map[string]bool, autoExcluded map[string]bool) {
	effective = make(map[string]bool, len(manualExcluded))
	for k := range manualExcluded {
		effective[k] = true
	}
	if limit <= 0 {
		return effective, nil
	}
	latest := Latest(images)
	if len(latest) <= limit {
		return effective, nil
	}
	autoExcluded = map[string]bool{}
	for _, img := range latest[:len(latest)-limit] {
		if manualExcluded[img.Key] || manualIncluded[img.Key] {
			continue
		}
		effective[img.Key] = true
		autoExcluded[img.Key] = true
	}
	return effective, autoExcluded
}

// EffectiveExclusionsFromMessages computes the effective exclusion set from
// parsed Message values.
func EffectiveExclusionsFromMessages(messages []Message, limit int, manualExcluded, manualIncluded map[string]bool) map[string]bool {
	eff, _ := EffectiveExclusions(List(messages), limit, manualExcluded, manualIncluded)
	return eff
}

// EffectiveExclusionsFromAny computes the effective exclusion set from raw
// JSON message objects (as used by turnprep).
func EffectiveExclusionsFromAny(messages []any, limit int, manualExcluded, manualIncluded map[string]bool) map[string]bool {
	if limit <= 0 {
		return manualExcluded
	}
	ciMsgs := make([]Message, 0, len(messages))
	for _, mv := range messages {
		o, ok := jsonx.AsObject(mv)
		if !ok {
			continue
		}
		parts, ok := o.Val("parts").([]any)
		if !ok {
			continue
		}
		role, _ := o.Val("role").(string)
		ciMsgs = append(ciMsgs, Message{ID: o.Val("id"), Role: role, Parts: parts})
	}
	return EffectiveExclusionsFromMessages(ciMsgs, limit, manualExcluded, manualIncluded)
}

// SortedKeys returns keys from set in deterministic ascending order.
func SortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
