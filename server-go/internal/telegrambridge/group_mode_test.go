package telegrambridge

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

func setTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func openGroupMembershipDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), store.DBFile)
	if _, err := schema.Migrate(context.Background(), path); err != nil {
		t.Fatalf("schema.Migrate: %v", err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`
		INSERT OR IGNORE INTO bots (id, slug, name, avatar, color, description, is_default, soul_path, proactive, enabled, created_at, updated_at)
		VALUES ('alma', 'alma', 'Alma', '✨', '#6366f1', '', 1, '', 0, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')
	`)
	if err != nil {
		t.Fatalf("seed default bot: %v", err)
	}
	return db
}

func insertTelegramMembership(t *testing.T, db *sql.DB, id, botID, chatID, mode string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO bot_group_memberships (id, bot_id, target_kind, platform, target_id, mode, enabled, created_at, updated_at)
		VALUES (?, ?, 'external_group', 'telegram', ?, ?, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')
	`, id, botID, chatID, mode)
	if err != nil {
		t.Fatalf("insert membership: %v", err)
	}
}

func TestGroupOnMentionBlocksBareAlmaAndDetection(t *testing.T) {
	setTestHome(t)
	db := openGroupMembershipDB(t)
	insertTelegramMembership(t, db, "m1", "alma", "-100", "on_mention")

	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1","ownerId":"7"}}`}
	rt := &rtLog{}
	send := &sendRec{reply: func(string) (any, error) {
		return parsed(t, `{"ok":true,"result":{"message_id":5}}`), nil
	}}
	cfg := rig.cfg(t, rt, send)
	cfg.DB = func() *sql.DB { return db }
	cfg.ResolveGroupBot = func(_ context.Context, platform, chatID, text string) (string, string, string, bool) {
		if platform == "telegram" && chatID == "-100" {
			if strings.Contains(strings.ToLower(text), "@designer") {
				return "bot_designer", "", "[Designer]", true
			}
			// Simulate a buggy/stale default bot match: groupMessage must still ignore botID=="alma".
			if strings.Contains(strings.ToLower(text), "alma") {
				return "alma", "", "", true
			}
		}
		return "", "", "", false
	}

	s := New(cfg)
	defer s.Close()
	s.Boot()
	b := s.owned()
	if b == nil || !b.groupInGo() {
		t.Fatal("no owned bot or groups not in Go")
	}

	var mu sync.Mutex
	var turns []inboundMessage
	b.deliverHook = func(m inboundMessage) {
		mu.Lock()
		defer mu.Unlock()
		turns = append(turns, m)
	}
	turnsNow := func() []inboundMessage {
		mu.Lock()
		defer mu.Unlock()
		return append([]inboundMessage(nil), turns...)
	}
	history := func() string {
		return jsonx.MarshalString(s.ledger().op(obj("call", "view", "chatId", float64(-100))))
	}
	pending := func() int {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.det.pending[-100])
	}
	emotionTimers := func() int {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.sent.emotionTimers)
	}

	// Simulate recent bot reply (< 120s ago) to confirm continueSeconds does NOT fire in on_mention.
	s.ledger().mu.Lock()
	s.ledger().lastReply[-100] = float64(nowMS() - 10_000)
	s.ledger().mu.Unlock()

	// 1. Owner speaks so ownerUsername is learned; ordinary chat does not trigger detection or turn.
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":7,"first_name":"Boss","username":"boss"},"text":"configuring alma now"}}`))
	if !strings.Contains(history(), "configuring alma now") {
		t.Fatalf("message with alma not saved to history: %s", history())
	}
	if len(turnsNow()) != 0 {
		t.Fatalf("bare alma triggered turn in on_mention: %+v", turnsNow())
	}
	if pending() != 0 {
		t.Fatalf("on_mention message queued for detection: %d", pending())
	}
	if emotionTimers() != 0 {
		t.Fatalf("emotion analysis timer scheduled in on_mention: %d", emotionTimers())
	}

	// 2. Another member mentions "alma" and @Boss (owner): history + owner_mention preserved, no bot reply.
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":2,"message":{"message_id":2,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy","username":"amy"},"text":"hey @Boss did you see the alma docs?"}}`))
	waitFor(t, "owner mention notice", func() bool {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		return len(rig.external) == 1
	})
	if len(turnsNow()) != 0 || pending() != 0 {
		t.Fatalf("on_mention leaked turn=%d pending=%d", len(turnsNow()), pending())
	}
	if got := len(b.det.skipped[-100]); got != 2 {
		t.Fatalf("expected 2 skipped entries, got %d", got)
	}

	// 3. Explicit @AlmaBot mention triggers a turn.
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":3,"message":{"message_id":3,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy","username":"amy"},"text":"@AlmaBot help me"}}`))
	waitFor(t, "explicit mention turn", func() bool { return len(turnsNow()) == 1 })
	if !strings.Contains(turnsNow()[0].text, "help me") {
		t.Fatalf("unexpected mention turn: %+v", turnsNow()[0])
	}

	// 4. Reply to bot's own message triggers a turn.
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":4,"message":{"message_id":4,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"thanks","reply_to_message":{"message_id":5,"from":{"id":99,"is_bot":true},"text":"sure"}}}`))
	waitFor(t, "reply to bot turn", func() bool { return len(turnsNow()) == 2 })

	// 5. Explicit custom bot mention still routes through ResolveGroupBot.
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":5,"message":{"message_id":5,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"@designer check this"}}`))
	waitFor(t, "custom bot turn", func() bool { return len(turnsNow()) == 3 })
}

func TestGroupActiveModeKeepsBareAlmaAndDetection(t *testing.T) {
	setTestHome(t)
	db := openGroupMembershipDB(t)
	insertTelegramMembership(t, db, "m1", "alma", "-100", "active")

	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1"}}`}
	rt := &rtLog{}
	send := &sendRec{reply: func(string) (any, error) {
		return parsed(t, `{"ok":true,"result":{"message_id":5}}`), nil
	}}
	cfg := rig.cfg(t, rt, send)
	cfg.DB = func() *sql.DB { return db }
	s := New(cfg)
	defer s.Close()
	s.Boot()
	b := s.owned()

	var mu sync.Mutex
	var turns []inboundMessage
	b.deliverHook = func(m inboundMessage) {
		mu.Lock()
		defer mu.Unlock()
		turns = append(turns, m)
	}
	turnsNow := func() []inboundMessage {
		mu.Lock()
		defer mu.Unlock()
		return append([]inboundMessage(nil), turns...)
	}

	// Ordinary message queues for detection in active mode.
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"lunch soon?"}}`))
	b.mu.Lock()
	for _, tm := range b.det.timers {
		tm.Stop()
	}
	pend := len(b.det.pending[-100])
	emTimers := len(b.sent.emotionTimers)
	b.mu.Unlock()
	if pend != 1 {
		t.Fatalf("active mode should queue detection, got pending=%d", pend)
	}
	if emTimers != 1 {
		t.Fatalf("active mode should schedule emotion timer, got %d", emTimers)
	}

	// Bare "alma" triggers directly in active mode.
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":2,"message":{"message_id":2,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"Alma what do you think?"}}`))
	waitFor(t, "active bare alma turn", func() bool { return len(turnsNow()) == 1 })
}

func TestGroupSilentModeSuppressesDefaultBotReplies(t *testing.T) {
	setTestHome(t)
	db := openGroupMembershipDB(t)
	insertTelegramMembership(t, db, "m1", "alma", "-100", "silent")

	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1"}}`}
	rt := &rtLog{}
	send := &sendRec{}
	cfg := rig.cfg(t, rt, send)
	cfg.DB = func() *sql.DB { return db }
	s := New(cfg)
	defer s.Close()
	s.Boot()
	b := s.owned()

	var mu sync.Mutex
	var turns []inboundMessage
	b.deliverHook = func(m inboundMessage) {
		mu.Lock()
		defer mu.Unlock()
		turns = append(turns, m)
	}

	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"@AlmaBot please answer"}}`))
	if h := jsonx.MarshalString(s.ledger().op(obj("call", "view", "chatId", float64(-100)))); !strings.Contains(h, "@AlmaBot please answer") {
		t.Fatalf("silent mode should still record history: %s", h)
	}
	mu.Lock()
	gotTurns := len(turns)
	mu.Unlock()
	if gotTurns != 0 {
		t.Fatalf("silent mode should not trigger default bot turn, got %d", gotTurns)
	}
	b.mu.Lock()
	pend := len(b.det.pending[-100])
	b.mu.Unlock()
	if pend != 0 {
		t.Fatalf("silent mode should not queue detection, got %d", pend)
	}
}

func TestGroupModePrecedence(t *testing.T) {
	home := setTestHome(t)
	db := openGroupMembershipDB(t)
	p := filepath.Join(home, ".config", "alma", "group-settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}

	newBotWith := func(ignoreNonMentions bool) *Bot {
		s := New(Config{
			DB:   func() *sql.DB { return db },
			Logf: func(string, ...any) {},
		})
		t.Cleanup(s.Close)
		b := newBot(s, OwnedID)
		b.own = &ownedState{ignoreNonMentions: ignoreNonMentions}
		return b
	}

	// Default: active
	b := newBotWith(false)
	if got := b.groupMode(context.Background(), -100); got != "active" {
		t.Fatalf("default = %q, want active", got)
	}

	// Channel-level ignoreNonMentionMessages -> on_mention
	bChan := newBotWith(true)
	if got := bChan.groupMode(context.Background(), -100); got != "on_mention" {
		t.Fatalf("channel mentionOnly = %q, want on_mention", got)
	}

	// group-settings.json defaults.strictMentionOnly=true, per-group override false
	if err := os.WriteFile(p, []byte(`{"defaults":{"strictMentionOnly":true},"groups":{"-200":{"strictMentionOnly":false}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := b.groupMode(context.Background(), -100); got != "on_mention" {
		t.Fatalf("defaults strictMentionOnly = %q, want on_mention", got)
	}
	if got := b.groupMode(context.Background(), -200); got != "active" {
		t.Fatalf("per-group strictMentionOnly=false = %q, want active", got)
	}

	// bot_group_memberships overrides defaults, and per-group file overrides membership.
	insertTelegramMembership(t, db, "m1", "alma", "-300", "active")
	if got := b.groupMode(context.Background(), -300); got != "active" {
		t.Fatalf("membership active = %q, want active", got)
	}
	if err := os.WriteFile(p, []byte(`{"groups":{"-300":{"mode":"on_mention"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := b.groupMode(context.Background(), -300); got != "on_mention" {
		t.Fatalf("per-group mode override = %q, want on_mention", got)
	}
}

func TestDetectProcessDetectionRespectsOnMentionAndActive(t *testing.T) {
	home := setTestHome(t)
	p := filepath.Join(home, ".config", "alma", "group-settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}

	runBatch := func(settingsJSON string, items []detectItem) (detected, askedAI, skipped int) {
		if err := os.WriteFile(p, []byte(settingsJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		s := New(Config{
			Logf: func(string, ...any) {},
			RT: func(_ context.Context, body *jsonx.Object) (*jsonx.Object, error) {
				if str(body.Val("call")) == "bot" {
					switch str(get(body, "args", "method")) {
					case "goDetected":
						detected++
					case "goIsDirected":
						askedAI++
					}
				}
				return obj("ok", true, "result", false), nil
			},
		})
		defer s.Close()
		b := newBot(s, "b1")
		b.det.botID = float64(99)
		b.det.botUsername = "AlmaBot"
		b.det.pending = map[int64][]detectItem{-100: items}
		s.ledger().mu.Lock()
		s.ledger().lastReply[-100] = float64(nowMS() - 10_000)
		s.ledger().mu.Unlock()

		b.processDetection(-100)
		b.mu.Lock()
		skipped = len(b.det.skipped[-100])
		b.mu.Unlock()
		return detected, askedAI, skipped
	}

	// on_mention: bare "alma" inside 120s window must NOT trigger detected or AI classifier.
	det, ai, sk := runBatch(`{"groups":{"-100":{"strictMentionOnly":true}}}`, []detectItem{
		{senderName: "Amy", text: "we are configuring alma today", msg: parsed(t, `{"message_id":1,"chat":{"id":-100}}`)},
	})
	if det != 0 || ai != 0 || sk != 1 {
		t.Fatalf("on_mention bare alma: detected=%d ai=%d skipped=%d, want 0/0/1", det, ai, sk)
	}

	// on_mention: ordinary follow-up inside 120s window must NOT trigger continueSeconds or AI classifier.
	det, ai, sk = runBatch(`{"groups":{"-100":{"mode":"on_mention"}}}`, []detectItem{
		{senderName: "Amy", text: "sounds good", msg: parsed(t, `{"message_id":2,"chat":{"id":-100}}`)},
	})
	if det != 0 || ai != 0 || sk != 1 {
		t.Fatalf("on_mention follow-up: detected=%d ai=%d skipped=%d, want 0/0/1", det, ai, sk)
	}

	// on_mention: explicit @AlmaBot DOES trigger detected without calling AI.
	det, ai, sk = runBatch(`{"groups":{"-100":{"mode":"on_mention"}}}`, []detectItem{
		{senderName: "Amy", text: "hey @AlmaBot check this", msg: parsed(t, `{"message_id":3,"chat":{"id":-100}}`)},
	})
	if det != 1 || ai != 0 || sk != 0 {
		t.Fatalf("on_mention @AlmaBot: detected=%d ai=%d skipped=%d, want 1/0/0", det, ai, sk)
	}

	// active mode: follow-up inside 120s window DOES trigger continueSeconds shortcut.
	det, ai, sk = runBatch(`{"groups":{"-100":{"mode":"active"}}}`, []detectItem{
		{senderName: "Amy", text: "sounds good", msg: parsed(t, `{"message_id":4,"chat":{"id":-100}}`)},
	})
	if det != 1 || ai != 0 || sk != 0 {
		t.Fatalf("active follow-up: detected=%d ai=%d skipped=%d, want 1/0/0", det, ai, sk)
	}
}

func TestSentimentSkippedInOnMention(t *testing.T) {
	home := setTestHome(t)
	p := filepath.Join(home, ".config", "alma", "group-settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"groups":{"-100":{"mode":"on_mention","reactionRate":1}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := 0
	s := New(Config{
		Logf: func(string, ...any) {},
		RT: func(_ context.Context, _ *jsonx.Object) (*jsonx.Object, error) {
			calls++
			return obj("ok", true, "result", "😂"), nil
		},
	})
	defer s.Close()
	b := newBot(s, "b1")
	b.passive(obj("chatId", float64(-100), "messageId", float64(1), "senderName", "Amy", "text", "this is hilarious"))
	b.reaction(obj("botId", float64(99), "reaction", parsed(t, `{"chat":{"id":-100},"message_id":1,"user":{"id":8,"first_name":"Amy"},"date":9999999999,"new_reaction":[{"emoji":"🔥"}]}`)))
	b.queueEmotion(-100)
	b.mu.Lock()
	emTimers := len(b.sent.emotionTimers)
	b.mu.Unlock()
	if calls != 0 || emTimers != 0 {
		t.Fatalf("on_mention should skip passive/reaction/emotion: calls=%d timers=%d", calls, emTimers)
	}
}
