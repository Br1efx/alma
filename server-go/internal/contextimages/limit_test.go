package contextimages

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/store"
)

func TestParseLimit(t *testing.T) {
	valid := []struct {
		in   any
		want int
	}{
		{0, 0},
		{1, 1},
		{3, 3},
		{5, 5},
		{7, 7},
		{float64(0), 0},
		{float64(5), 5},
		{"0", 0},
		{"3", 3},
		{"unlimited", 0},
		{" UNLIMITED ", 0},
	}
	for _, tc := range valid {
		got, ok := ParseLimit(tc.in)
		if !ok || got != tc.want {
			t.Fatalf("ParseLimit(%#v) = (%d, %v), want (%d, true)", tc.in, got, ok, tc.want)
		}
	}
	for _, bad := range []any{-1, float64(-2), 1.5, "", "abc", true, []any{}, jsonx.NewObject()} {
		if got, ok := ParseLimit(bad); ok {
			t.Fatalf("ParseLimit(%#v) = (%d, true), want false", bad, got)
		}
	}
}

func TestParseOptionalLimit(t *testing.T) {
	for _, inh := range []any{nil, "", "inherit", "default", "DEFAULT"} {
		p, ok := ParseOptionalLimit(inh)
		if !ok || p != nil {
			t.Fatalf("ParseOptionalLimit(%#v) = (%v, %v), want (nil, true)", inh, p, ok)
		}
	}
	for _, tc := range []struct {
		in   any
		want int
	}{
		{0, 0},
		{"unlimited", 0},
		{float64(3), 3},
		{"7", 7},
	} {
		p, ok := ParseOptionalLimit(tc.in)
		if !ok || p == nil || *p != tc.want {
			t.Fatalf("ParseOptionalLimit(%#v) = (%v, %v), want (%d, true)", tc.in, p, ok, tc.want)
		}
	}
	if _, ok := ParseOptionalLimit(-1); ok {
		t.Fatal("negative must fail")
	}
}

func TestResolveLimitPrecedence(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	// Global fallback.
	r := ResolveLimit(nil, nil, 5, "", "")
	if r.Effective != 5 || r.Source != "global" {
		t.Fatalf("global fallback = %+v", r)
	}
	// Bot overrides global (including explicit unlimited=0 overriding global 5).
	r = ResolveLimit(nil, intPtr(0), 5, "b1", "Designer")
	if r.Effective != 0 || r.Source != "bot" || r.BotName != "Designer" {
		t.Fatalf("bot unlimited override = %+v", r)
	}
	// Thread overrides bot and global (including explicit unlimited=0).
	r = ResolveLimit(intPtr(0), intPtr(3), 5, "b1", "Designer")
	if r.Effective != 0 || r.Source != "thread" {
		t.Fatalf("thread unlimited override = %+v", r)
	}
	r = ResolveLimit(intPtr(1), intPtr(3), 5, "b1", "Designer")
	if r.Effective != 1 || r.Source != "thread" {
		t.Fatalf("thread limit 1 = %+v", r)
	}
}

func TestEffectiveExclusionsWithLimitAndManualOverrides(t *testing.T) {
	imgs := []Image{
		{Key: "k1"}, {Key: "k2"}, {Key: "k3"}, {Key: "k4"}, {Key: "k5"},
	}
	// Limit 3, no manual overrides: k1, k2 auto-excluded; k3..k5 kept.
	eff, auto := EffectiveExclusions(imgs, 3, nil, nil)
	if !reflect.DeepEqual(eff, map[string]bool{"k1": true, "k2": true}) {
		t.Fatalf("eff = %v", eff)
	}
	if !reflect.DeepEqual(auto, map[string]bool{"k1": true, "k2": true}) {
		t.Fatalf("auto = %v", auto)
	}

	// Manual exclude k4 (inside window) + manual include k2 (outside window):
	// k1 auto-excluded, k2 kept by manual inclusion, k3 kept, k4 manually excluded, k5 kept.
	eff, auto = EffectiveExclusions(imgs, 3, map[string]bool{"k4": true}, map[string]bool{"k2": true})
	if !reflect.DeepEqual(eff, map[string]bool{"k1": true, "k4": true}) {
		t.Fatalf("eff with manual = %v", eff)
	}
	if !reflect.DeepEqual(auto, map[string]bool{"k1": true}) {
		t.Fatalf("auto with manual = %v", auto)
	}

	// Unlimited (0): only manual exclusions apply; auto is nil.
	eff, auto = EffectiveExclusions(imgs, 0, map[string]bool{"k4": true}, map[string]bool{"k2": true})
	if !reflect.DeepEqual(eff, map[string]bool{"k4": true}) || auto != nil {
		t.Fatalf("unlimited: eff=%v auto=%v", eff, auto)
	}

	// Duplicate key: deduplicated by Latest (oldest first) so k1 re-sent at end counts as newest.
	dups := []Image{{Key: "k1"}, {Key: "k2"}, {Key: "k3"}, {Key: "k1"}}
	eff, _ = EffectiveExclusions(dups, 2, nil, nil)
	if !reflect.DeepEqual(eff, map[string]bool{"k2": true}) {
		t.Fatalf("duplicate latest: eff=%v", eff)
	}
}

func TestResolveForThreadDB(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL)`,
		`CREATE TABLE bots (id TEXT PRIMARY KEY, name TEXT NOT NULL, dm_thread_id TEXT, context_image_limit INTEGER)`,
		`INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"chat":{"contextImageLimit":5}}')`,
		`INSERT INTO bots (id, name, dm_thread_id, context_image_limit) VALUES ('b1', 'Designer', 'dm-1', 3)`,
		`INSERT INTO bots (id, name, dm_thread_id, context_image_limit) VALUES ('b2', 'Writer', 'dm-2', NULL)`,
		`INSERT INTO bots (id, name, dm_thread_id, context_image_limit) VALUES ('b3', 'Vision', 'dm-3', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()

	// Plain thread inherits global (5).
	r := ResolveForThread(ctx, db, "plain", jsonx.Raw(`{}`))
	if r.Effective != 5 || r.Source != "global" || r.Global != 5 {
		t.Fatalf("plain = %+v", r)
	}
	// Bot DM with bot limit (3) inherits bot.
	r = ResolveForThread(ctx, db, "dm-1", jsonx.Raw(`{"botDm":{"botId":"b1"}}`))
	if r.Effective != 3 || r.Source != "bot" || r.BotID != "b1" || r.BotName != "Designer" {
		t.Fatalf("dm-1 = %+v", r)
	}
	// Bot DM with NULL bot limit falls back to global (5).
	r = ResolveForThread(ctx, db, "dm-2", jsonx.Raw(`{"botDm":{"botId":"b2"}}`))
	if r.Effective != 5 || r.Source != "global" || r.BotID != "b2" || r.Bot != nil {
		t.Fatalf("dm-2 = %+v", r)
	}
	// Bot with explicit 0 (unlimited) overrides global (5).
	r = ResolveForThread(ctx, db, "dm-3", jsonx.Raw(`{}`))
	if r.Effective != 0 || r.Source != "bot" || r.BotID != "b3" || r.Bot == nil || *r.Bot != 0 {
		t.Fatalf("dm-3 (via dm_thread_id) = %+v", r)
	}
	// Thread override (1) beats bot (3) and global (5).
	r = ResolveForThread(ctx, db, "dm-1", jsonx.Raw(`{"botDm":{"botId":"b1"},"contextImageLimit":1}`))
	if r.Effective != 1 || r.Source != "thread" || r.Thread == nil || *r.Thread != 1 {
		t.Fatalf("thread override = %+v", r)
	}
	// Thread override (0 = unlimited) beats bot (3) and global (5).
	r = ResolveForThread(ctx, db, "dm-1", jsonx.Raw(`{"botDm":{"botId":"b1"},"contextImageLimit":0}`))
	if r.Effective != 0 || r.Source != "thread" || r.Thread == nil || *r.Thread != 0 {
		t.Fatalf("thread unlimited = %+v", r)
	}
	// Thread override null inherits bot (3).
	r = ResolveForThread(ctx, db, "dm-1", jsonx.Raw(`{"botDm":{"botId":"b1"},"contextImageLimit":null}`))
	if r.Effective != 3 || r.Source != "bot" || r.Thread != nil {
		t.Fatalf("thread null = %+v", r)
	}
}
