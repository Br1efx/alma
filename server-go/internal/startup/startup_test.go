package startup

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

func seeded(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), store.DBFile)
	if _, err := schema.Migrate(ctx, path); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := Fixture(ctx, db, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRunFixture(t *testing.T) {
	ctx := context.Background()
	db := seeded(t)
	res := Run(ctx, db, time.Now())
	if len(res.Left) > 0 {
		t.Fatalf("left: %v", res.Left)
	}
	var ids []string
	for _, r := range res.Resets {
		ids = append(ids, r.ID)
	}
	if got := strings.Join(ids, ","); got != "t-gen-recent,t-gen-old" {
		t.Fatalf("resets %q", got)
	}
	msg := func(id string) string {
		var s string
		if err := db.QueryRow(`SELECT message FROM chat_messages WHERE id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if want := `{"id":"m-tool","role":"assistant","parts":[{"type":"text","text":"running"},{"type":"tool-Bash","toolCallId":"c1","state":"output-error","input":{"command":"ls"},"errorText":"Interrupted (app restarted)"},{"type":"dynamic-tool","toolName":"x","toolCallId":"c2","state":"output-error","errorText":"Interrupted (app restarted)"},{"type":"tool-Read","toolCallId":"c3","state":"output-available","output":"ok"}],"metadata":{"model":"p:m"}}`; msg("m-tool") != want {
		t.Fatalf("m-tool:\n%s", msg("m-tool"))
	}
	if !strings.Contains(msg("m-reason"), `{"state":"done","type":"reasoning"`) || !strings.Contains(msg("m-idle-old"), `"input-available"`) {
		t.Fatalf("m-reason %s / m-idle-old %s", msg("m-reason"), msg("m-idle-old"))
	}
	// A turn of over 30 minutes cut off by a crash: its thread is still marked
	// generating, so its old row is closed too, its text included (#652).
	if want := `"parts":[{"type":"tool-Bash","toolCallId":"c9","state":"output-error","errorText":"Interrupted (app restarted)"},{"type":"text","text":"still at","state":"done"}]`; !strings.Contains(msg("m-stale-old"), want) {
		t.Fatalf("m-stale-old %s", msg("m-stale-old"))
	}
	var gen int
	if err := db.QueryRow(`SELECT count(*) FROM chat_threads WHERE is_generating = 1`).Scan(&gen); err != nil || gen != 1 { // the prompt-app thread
		t.Fatalf("generating %d %v", gen, err)
	}
	var nulls int
	if err := db.QueryRow(`SELECT count(*) FROM chat_messages WHERE metadata IS NULL OR updated_at IS NULL`).Scan(&nulls); err != nil || nulls != 0 {
		t.Fatalf("nulls %d %v", nulls, err)
	}
	ops := map[string]string{}
	rows, err := db.Query(`SELECT id, status || '|' || turn_end_reason || '|' || turn_end_reason_source || '|' || COALESCE(error_message, '') || '|' || duration_ms || '|' || (ended_at IS NOT NULL) FROM agent_op_traces`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		ops[id] = v
	}
	rows.Close()
	for id, want := range map[string]string{
		"op_t-gen-old--a": "aborted|unrecorded|abort|Interrupted (app restarted)|1500|1",
		"op_t-idle--a":    "error|unrecorded|error|User not found. (HTTP 401)|1200|1",
		"op_t-idle--b":    "aborted|end_turn|step|Interrupted (app restarted)|40000|1",
		"op_t-idle--c":    "completed|stop|finish||900|1",
	} {
		if ops[id] != want {
			t.Errorf("%s: %q, want %q", id, ops[id], want)
		}
	}
	// A turn this process started is live, not stale.
	if _, err := db.Exec(`INSERT INTO agent_op_traces (id, message_id, thread_id, started_at, created_at, updated_at) VALUES ('op_live', 'live', 't-idle', ?, ?, ?)`,
		jsISO(time.Now().Add(time.Hour)), jsISO(time.Now().Add(time.Hour)), jsISO(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	// Idempotent: a second run (Node's, in effect) changes nothing.
	before, err := DataDump(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if res := Run(ctx, db, time.Now().Add(time.Minute)); len(res.Left)+len(res.Resets) > 0 {
		t.Fatalf("second run: %+v", res)
	}
	after, _ := DataDump(ctx, db)
	if before != after {
		t.Fatalf("second run changed rows:\n%s\n---\n%s", before, after)
	}
}

// A step Go leaves to Node leaves the rest too, before any write.
func TestRunLeavesInOrder(t *testing.T) {
	ctx := context.Background()
	db := seeded(t)
	if _, err := db.Exec(`DELETE FROM migrations WHERE name = 'reference_links_backfill_v1'`); err != nil {
		t.Fatal(err)
	}
	before, _ := DataDump(ctx, db)
	res := Run(ctx, db, time.Now())
	if got := strings.Join(res.Left, ","); got != "references,cleanupStaleToolStates,resetStuckGenerations,staleOpTraces,activitySnapshotIndex,nullMessageFields" {
		t.Fatalf("left %q", got)
	}
	if after, _ := DataDump(ctx, db); after != before {
		t.Fatal("a left run wrote")
	}
}

func TestKillSwitch(t *testing.T) {
	for _, k := range []string{"ALMA_NODE_GEN_STARTUP", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY"} {
		t.Setenv(k, "1")
		if InGo() {
			t.Fatalf("%s=1: InGo", k)
		}
		t.Setenv(k, "")
	}
	if !InGo() {
		t.Fatal("default: not InGo")
	}
}

// TestCleanupLongRunningMessageAndStreamingText reproduces issue #652:
// an assistant message created hours before a crash (updated seconds before)
// had both unfinished tool calls (input-available) and a trailing text part
// stuck in state="streaming". Startup recovery must finalize both while
// leaving truly old idle messages untouched.
func TestCleanupLongRunningMessageAndStreamingText(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), store.DBFile)
	if _, err := schema.Migrate(ctx, path); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	now := time.Now().UTC()
	ts := func(d time.Duration) string { return jsISO(now.Add(-d)) }
	if _, err := db.Exec(`INSERT OR IGNORE INTO migrations (name, executed_at) VALUES ('reference_links_backfill_v1', ?)`, ts(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Long-running turn: created 2h41m ago, last updated 7s before crash.
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, model, is_generating, created_at, updated_at) VALUES ('t-long', 'Long ACP', 'codex-acp:gpt-6.3-astra', 1, ?, ?)`, ts(161*time.Minute), ts(7*time.Second)); err != nil {
		t.Fatal(err)
	}
	longBody := `{"id":"a-long","role":"assistant","parts":[` +
		`{"type":"step-start"},` +
		`{"type":"tool-Compact conversation","toolCallId":"c0","state":"output-available","output":"ok"},` +
		`{"type":"tool-Bash","toolCallId":"c1","state":"input-available","input":{"cmd":"cargo test"}},` +
		`{"type":"dynamic-tool","toolName":"Bash","toolCallId":"c2","state":"input-available","input":{"cmd":"python3"}},` +
		`{"type":"text","text":"earlier","state":"done"},` +
		`{"type":"text","text":"partial tail","state":"streaming"}` +
		`]}`
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, metadata, created_at, updated_at) VALUES ('t-long--a-long', 't-long', ?, ?, '{}', ?, ?)`, longBody, ts(161*time.Minute), ts(161*time.Minute), ts(7*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Generating thread whose message updated_at was not bumped past creation (45m ago, within 2h stuck window).
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, model, is_generating, created_at, updated_at) VALUES ('t-stuck', 'Stuck stream', 'p:m', 1, ?, ?)`, ts(45*time.Minute), ts(45*time.Minute)); err != nil {
		t.Fatal(err)
	}
	stuckBody := `{"id":"a-stuck","role":"assistant","parts":[{"type":"text","text":"still going","state":"streaming"}]}`
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, metadata, created_at, updated_at) VALUES ('t-stuck--a-stuck', 't-stuck', ?, ?, '{}', ?, ?)`, stuckBody, ts(45*time.Minute), ts(45*time.Minute), ts(45*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Truly old idle thread (2h old, not generating): must stay untouched.
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, model, is_generating, created_at, updated_at) VALUES ('t-old-idle', 'Old idle', 'p:m', 0, ?, ?)`, ts(2*time.Hour), ts(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	oldBody := `{"id":"a-old","role":"assistant","parts":[{"type":"text","text":"ancient","state":"streaming"}]}`
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, metadata, created_at, updated_at) VALUES ('t-old-idle--a-old', 't-old-idle', ?, ?, '{}', ?, ?)`, oldBody, ts(2*time.Hour), ts(2*time.Hour), ts(2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	res := Run(ctx, db, now)
	if len(res.Left) > 0 {
		t.Fatalf("left: %v (why: %s)", res.Left, res.Why)
	}
	readMsg := func(id string) string {
		var s string
		if err := db.QueryRow(`SELECT message FROM chat_messages WHERE id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	gotLong := readMsg("t-long--a-long")
	if strings.Contains(gotLong, `"input-available"`) || strings.Contains(gotLong, `"streaming"`) {
		t.Fatalf("long ACP message still has stuck parts: %s", gotLong)
	}
	if strings.Count(gotLong, `"Interrupted (app restarted)"`) != 2 {
		t.Fatalf("expected 2 interrupted tools in long ACP message: %s", gotLong)
	}
	if !strings.Contains(gotLong, `"text":"partial tail","state":"done"`) {
		t.Fatalf("trailing text part was not settled to done: %s", gotLong)
	}
	gotStuck := readMsg("t-stuck--a-stuck")
	if !strings.Contains(gotStuck, `"state":"done"`) || strings.Contains(gotStuck, `"streaming"`) {
		t.Fatalf("stuck generating thread's streaming text was not settled: %s", gotStuck)
	}
	gotOld := readMsg("t-old-idle--a-old")
	if !strings.Contains(gotOld, `"state":"streaming"`) {
		t.Fatalf("old idle message should remain untouched: %s", gotOld)
	}
}
