package memories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mockllm"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

func memObj(id, content, source string, score float64) *jsonx.Object {
	meta := jsonx.NewObject()
	meta.Set("source", source)
	o := jsonx.NewObject()
	o.Set("id", id)
	o.Set("content", content)
	o.Set("metadata", meta)
	o.Set("score", score)
	return o
}

func TestDedupeRetrievedMemories(t *testing.T) {
	items := []any{
		memObj("auto-1", "User switches options manually", "auto", 0.92),
		memObj("manual-1", "  user switches   options manually ", "manual", 0.85),
		memObj("other-1", "User uses Windows", "auto", 0.70),
	}
	got := dedupeRetrievedMemories(items, 2)
	ids := []string{}
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want := []string{"manual-1", "other-1"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("got %v, want %v", ids, want)
	}

	// Different wording must NOT be dropped on the recall hot path.
	distinct := []any{
		memObj("manual-1", "A 负责排版，B 负责校对", "manual", 0.95),
		memObj("auto-1", "B 负责排版，A 负责校对", "auto", 0.91),
		memObj("manual-2", "不要糖", "manual", 0.89),
		memObj("auto-2", "不要糖和奶", "auto", 0.87),
	}
	got = dedupeRetrievedMemories(distinct, 5)
	ids = ids[:0]
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want = []string{"manual-1", "auto-1", "manual-2", "auto-2"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("distinct facts should all stay: got %v, want %v", ids, want)
	}

	// Identical normalized text with same source keeps the higher-scored first entry.
	sameSource := []any{
		memObj("auto-hi", "User prefers tea", "auto", 0.95),
		memObj("auto-lo", "  user  prefers tea ", "auto", 0.80),
	}
	got = dedupeRetrievedMemories(sameSource, 5)
	ids = ids[:0]
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want = []string{"auto-hi"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("same-source exact duplicate got %v, want %v", ids, want)
	}
}

func unitVecJSON(cos float64) string {
	sin := math.Sqrt(math.Max(0, 1-cos*cos))
	return fmt.Sprintf("[%.6f,%.6f,0,0]", cos, sin)
}

func newRecallSQLiteEnv(t *testing.T, vectors map[string]string) (*sql.DB, *router.Registry, *Service) {
	t.Helper()
	db := routetest.DB(t, writeSchema+`
ALTER TABLE chat_threads ADD COLUMN is_incognito INTEGER NOT NULL DEFAULT 0;
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);`)
	if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings VALUES ('default', '{"memory":{"maxRetrievedMemories":5,"similarityThreshold":0,"queryRewriting":false}}')`); err != nil {
		t.Fatal(err)
	}
	reg := router.New("")
	svc := &Service{
		DB:    func() *sql.DB { return db },
		Ready: func(context.Context) (bool, error) { return true, nil },
		Embed: func(_ context.Context, text *string) (*nodebridge.MemoryEmbedding, error) {
			if text == nil {
				return &nodebridge.MemoryEmbedding{}, nil
			}
			vec, ok := vectors[*text]
			if !ok {
				return &nodebridge.MemoryEmbedding{JSON: "[1,0,0,0]", Dims: 4}, nil
			}
			return &nodebridge.MemoryEmbedding{JSON: vec, Dims: 4}, nil
		},
		Rewrite: func(_ context.Context, q string) (string, error) { return q, nil },
	}
	svc.Register(reg)
	return db, reg, svc
}

func insertRecallMemory(t *testing.T, db *sql.DB, content, source, durability, vecJSON, createdAt string) string {
	t.Helper()
	meta := jsonx.NewObject()
	meta.Set("source", source)
	meta.Set("durability", durability)
	var id string
	if err := writeTx(context.Background(), db, func(tx *sql.Tx) error {
		row, err := insertMemory(tx, content, &nodebridge.MemoryEmbedding{JSON: vecJSON, Dims: 4}, addOpts{metadata: meta})
		if err != nil {
			return err
		}
		id = row.Val("id").(string)
		if createdAt != "" {
			if _, err := tx.Exec(`UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`, createdAt, createdAt, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func memoryAccessState(t *testing.T, db *sql.DB, id string) (float64, string) {
	t.Helper()
	var raw string
	if err := db.QueryRow(`SELECT metadata FROM memories WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("metadata not object: %s", raw)
	}
	ac, _ := meta.Val("accessCount").(float64)
	la, _ := meta.Val("lastAccessedAt").(string)
	return ac, la
}

func TestRetrieveDefersAccessCountUntilAfterDedupAndLimit(t *testing.T) {
	t.Run("6 distinct memories with limit=5 only increments top 5 and leaves 6th expirable", func(t *testing.T) {
		db, _, svc := newRecallSQLiteEnv(t, map[string]string{
			"query": "[1,0,0,0]",
		})
		oldCreated := time.Now().UTC().Add(-35 * 24 * time.Hour).Format("2006-01-02T15:04:05.000Z")
		ids := []string{
			insertRecallMemory(t, db, "Memory 1", "auto", "permanent", unitVecJSON(0.99), ""),
			insertRecallMemory(t, db, "Memory 2", "auto", "permanent", unitVecJSON(0.95), ""),
			insertRecallMemory(t, db, "Memory 3", "auto", "permanent", unitVecJSON(0.90), ""),
			insertRecallMemory(t, db, "Memory 4", "auto", "permanent", unitVecJSON(0.85), ""),
			insertRecallMemory(t, db, "Memory 5", "auto", "permanent", unitVecJSON(0.80), ""),
			insertRecallMemory(t, db, "Old temporary 6", "auto", "temporary", unitVecJSON(0.75), oldCreated),
		}

		res, err := svc.retrieve(context.Background(), retrieveRequest{Message: "query", ThreadID: "t1"}, func(string, string, []Memory, ...any) {})
		if err != nil {
			t.Fatalf("retrieve error: %v", err)
		}
		gotIDs := make([]string, len(res.used))
		for i, m := range res.used {
			gotIDs[i] = m.ID
		}
		if !reflect.DeepEqual(gotIDs, ids[:5]) {
			t.Fatalf("used IDs = %v, want %v", gotIDs, ids[:5])
		}

		for i, id := range ids[:5] {
			ac, la := memoryAccessState(t, db, id)
			if ac != 1 || la == "" {
				t.Fatalf("top memory %d (%s): accessCount=%v lastAccessedAt=%q, want 1 and non-empty", i+1, id, ac, la)
			}
		}
		ac6, la6 := memoryAccessState(t, db, ids[5])
		if ac6 != 0 || la6 != "" {
			t.Fatalf("6th memory (%s) must stay untouched: accessCount=%v lastAccessedAt=%q", ids[5], ac6, la6)
		}

		// Confirm the 6th >30-day temporary memory is still eligible for expiration cleanup.
		sl := &Sleep{svc: svc, dry: &dryReport{}}
		n, err := sl.layer1Expired(context.Background(), "run-1", 30)
		if err != nil {
			t.Fatalf("layer1Expired error: %v", err)
		}
		if n != 1 || len(sl.dry.archive) != 1 {
			t.Fatalf("expired count = %v (archive=%d), want 1", n, len(sl.dry.archive))
		}
		if expID := sl.dry.archive[0].(*jsonx.Object).Val("id"); expID != ids[5] {
			t.Fatalf("expired id = %v, want %s", expID, ids[5])
		}
	})

	t.Run("exact duplicate dropped in favor of manual also stays at accessCount=0", func(t *testing.T) {
		db, _, svc := newRecallSQLiteEnv(t, map[string]string{
			"query": "[1,0,0,0]",
		})
		autoDup := insertRecallMemory(t, db, "User prefers dark mode", "auto", "permanent", unitVecJSON(0.99), "")
		manualDup := insertRecallMemory(t, db, "  user prefers   dark mode ", "manual", "permanent", unitVecJSON(0.97), "")
		m2 := insertRecallMemory(t, db, "Fact 2", "auto", "permanent", unitVecJSON(0.94), "")
		m3 := insertRecallMemory(t, db, "Fact 3", "auto", "permanent", unitVecJSON(0.90), "")
		m4 := insertRecallMemory(t, db, "Fact 4", "auto", "permanent", unitVecJSON(0.85), "")
		m5 := insertRecallMemory(t, db, "Fact 5", "auto", "permanent", unitVecJSON(0.80), "")
		m6 := insertRecallMemory(t, db, "Fact 6 truncated", "auto", "temporary", unitVecJSON(0.75), "")

		res, err := svc.retrieve(context.Background(), retrieveRequest{Message: "query", ThreadID: "t1"}, func(string, string, []Memory, ...any) {})
		if err != nil {
			t.Fatalf("retrieve error: %v", err)
		}
		gotIDs := make([]string, len(res.used))
		for i, m := range res.used {
			gotIDs[i] = m.ID
		}
		wantIDs := []string{manualDup, m2, m3, m4, m5}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("used IDs = %v, want %v", gotIDs, wantIDs)
		}
		for _, id := range wantIDs {
			if ac, la := memoryAccessState(t, db, id); ac != 1 || la == "" {
				t.Fatalf("returned memory %s: accessCount=%v lastAccessedAt=%q, want 1 and non-empty", id, ac, la)
			}
		}
		for _, id := range []string{autoDup, m6} {
			if ac, la := memoryAccessState(t, db, id); ac != 0 || la != "" {
				t.Fatalf("dropped/truncated memory %s: accessCount=%v lastAccessedAt=%q, want 0 and empty", id, ac, la)
			}
		}
	})

	t.Run("direct search endpoint still increments accessCount once", func(t *testing.T) {
		db, reg, _ := newRecallSQLiteEnv(t, map[string]string{
			"query": "[1,0,0,0]",
		})
		m1 := insertRecallMemory(t, db, "Direct 1", "auto", "permanent", unitVecJSON(0.99), "")
		m2 := insertRecallMemory(t, db, "Direct 2", "auto", "permanent", unitVecJSON(0.90), "")
		m3 := insertRecallMemory(t, db, "Direct 3", "auto", "permanent", unitVecJSON(0.80), "")

		routetest.Obj(t, reg, "POST", "/api/memories/search", `{"query":"query","limit":2,"threshold":0,"rewriteQuery":false}`, 200)
		if ac, _ := memoryAccessState(t, db, m1); ac != 1 {
			t.Fatalf("m1 accessCount = %v, want 1", ac)
		}
		if ac, _ := memoryAccessState(t, db, m2); ac != 1 {
			t.Fatalf("m2 accessCount = %v, want 1", ac)
		}
		if ac, _ := memoryAccessState(t, db, m3); ac != 0 {
			t.Fatalf("m3 accessCount = %v, want 0", ac)
		}
	})
}

func TestRetrievePreservesHighSimilarityDistinctFacts(t *testing.T) {
	pairs := []struct {
		name     string
		textA    string
		textB    string
		cosScore float64
	}{
		{
			name:     "role swap (~0.9641)",
			textA:    "A 负责排版，B 负责校对",
			textB:    "B 负责排版，A 负责校对",
			cosScore: 0.9641,
		},
		{
			name:     "extra constraint (~0.9095)",
			textA:    "不要糖",
			textB:    "不要糖和奶",
			cosScore: 0.9095,
		},
	}

	orders := []struct {
		name      string
		firstSrc  string
		secondSrc string
		firstVec  string
		secondVec func(float64) string
	}{
		{
			name:      "manual first then auto",
			firstSrc:  "manual",
			secondSrc: "auto",
			firstVec:  "[1,0,0,0]",
			secondVec: unitVecJSON,
		},
		{
			name:      "auto first then manual",
			firstSrc:  "auto",
			secondSrc: "manual",
			firstVec:  "[1,0,0,0]",
			secondVec: unitVecJSON,
		},
	}

	for _, pair := range pairs {
		for _, ord := range orders {
			t.Run(pair.name+"/"+ord.name, func(t *testing.T) {
				db, _, svc := newRecallSQLiteEnv(t, map[string]string{
					"query": "[1,0,0,0]",
				})
				id1 := insertRecallMemory(t, db, pair.textA, ord.firstSrc, "permanent", ord.firstVec, "")
				id2 := insertRecallMemory(t, db, pair.textB, ord.secondSrc, "permanent", ord.secondVec(pair.cosScore), "")

				res, err := svc.retrieve(context.Background(), retrieveRequest{Message: "query", ThreadID: "t1"}, func(string, string, []Memory, ...any) {})
				if err != nil {
					t.Fatalf("retrieve error: %v", err)
				}
				if len(res.used) != 2 {
					t.Fatalf("expected both distinct facts to be kept, got %+v", res.used)
				}
				gotIDs := []string{res.used[0].ID, res.used[1].ID}
				wantIDs := []string{id1, id2}
				if !reflect.DeepEqual(gotIDs, wantIDs) {
					t.Fatalf("used IDs = %v, want %v", gotIDs, wantIDs)
				}
				for _, id := range wantIDs {
					if ac, _ := memoryAccessState(t, db, id); ac != 1 {
						t.Fatalf("memory %s accessCount = %v, want 1", id, ac)
					}
				}
			})
		}
	}

	for _, ord := range orders {
		t.Run("exact normalized duplicate/"+ord.name, func(t *testing.T) {
			db, _, svc := newRecallSQLiteEnv(t, map[string]string{
				"query": "[1,0,0,0]",
			})
			id1 := insertRecallMemory(t, db, "不要糖和奶", ord.firstSrc, "permanent", ord.firstVec, "")
			id2 := insertRecallMemory(t, db, "  不要糖和奶 \n", ord.secondSrc, "permanent", "[1,0,0,0]", "")
			manualID, autoID := id1, id2
			if ord.secondSrc == "manual" {
				manualID, autoID = id2, id1
			}

			res, err := svc.retrieve(context.Background(), retrieveRequest{Message: "query", ThreadID: "t1"}, func(string, string, []Memory, ...any) {})
			if err != nil {
				t.Fatalf("retrieve error: %v", err)
			}
			if len(res.used) != 1 || res.used[0].ID != manualID {
				t.Fatalf("expected exact duplicate to keep manual (%s), got %+v", manualID, res.used)
			}
			if ac, _ := memoryAccessState(t, db, manualID); ac != 1 {
				t.Fatalf("manual memory accessCount = %v, want 1", ac)
			}
			if ac, _ := memoryAccessState(t, db, autoID); ac != 0 {
				t.Fatalf("dropped auto duplicate accessCount = %v, want 0", ac)
			}
		})
	}
}

func TestMemoryPromptsIssue405(t *testing.T) {
	if !strings.Contains(memorySummarizationPrompt, "alma memory add") {
		t.Fatal("memorySummarizationPrompt should mention alma memory add")
	}
	if !strings.Contains(memorySummarizationPrompt, "Copy exact identifiers") {
		t.Fatal("memorySummarizationPrompt should instruct copying exact identifiers verbatim")
	}
	if !strings.Contains(dedupTail, "[manual]") {
		t.Fatal("dedupTail should explain [manual] priority")
	}
	if !strings.Contains(dedupTail, "preserve exact identifiers") {
		t.Fatal("dedupTail should instruct preserving exact identifiers")
	}
}

type addOpTestEnv struct {
	db         *sql.DB
	llm        *mockllm.Server
	run        *memoryRun
	embedCalls []string
	vectors    map[string]*nodebridge.MemoryEmbedding
	embedErr   map[string]error
}

func newAddOpTestEnv(t *testing.T, existingSource string) *addOpTestEnv {
	t.Helper()
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	t.Setenv("ALMA_PLUGINS_DIR", t.TempDir())

	db := routetest.DB(t, g322Schema)
	llm := mockllm.New()
	t.Cleanup(llm.Close)
	if _, err := db.Exec(`INSERT INTO providers (id, name, type, api_key, base_url, created_at, updated_at) VALUES ('p1', 'P', 'custom', 'k', ?, 'c', 'u')`, llm.URL+"/v1"); err != nil {
		t.Fatal(err)
	}

	e := &addOpTestEnv{
		db:       db,
		llm:      llm,
		vectors:  map[string]*nodebridge.MemoryEmbedding{},
		embedErr: map[string]error{},
	}
	dbf := func() *sql.DB { return db }
	svc := &Service{
		DB:    dbf,
		Ready: func(context.Context) (bool, error) { return true, nil },
		Gen: &toolgen.Service{
			DB:       dbf,
			Net:      &providers.Streamer{DB: dbf},
			Internal: ai.Internal{RetrySleep: func(context.Context, time.Duration) error { return nil }},
		},
		Embed: func(_ context.Context, text *string) (*nodebridge.MemoryEmbedding, error) {
			if text == nil {
				return &nodebridge.MemoryEmbedding{}, nil
			}
			e.embedCalls = append(e.embedCalls, *text)
			if err := e.embedErr[*text]; err != nil {
				return nil, err
			}
			if v, ok := e.vectors[*text]; ok {
				return v, nil
			}
			return &nodebridge.MemoryEmbedding{JSON: "[0,0,1,0]", Dims: 4}, nil
		},
	}

	seedMeta := jsonx.NewObject()
	seedMeta.Set("source", existingSource)
	seedMeta.Set("durability", "permanent")
	seedEmb := &nodebridge.MemoryEmbedding{JSON: "[1,0,0,0]", Dims: 4}
	if err := writeTx(context.Background(), db, func(tx *sql.Tx) error {
		_, err := insertMemory(tx, "User switches theme manually with no fixed default", seedEmb, addOpts{metadata: seedMeta})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	e.run = &memoryRun{
		s:   svc,
		db:  db,
		pid: "p1",
		mid: "m",
		in:  TurnMemory{ThreadID: "t1", MessageID: "msg1"},
	}
	return e
}

func TestAddOpExplicitFalseDoesNotReembed(t *testing.T) {
	const orig = "User switches theme manually and prefers compact UI"
	cases := []struct {
		name  string
		reply string
	}{
		{name: "no content field", reply: `{"isDuplicate": false}`},
		{name: "identical content with whitespace", reply: `{"isDuplicate": false, "content": "  ` + orig + `  "}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newAddOpTestEnv(t, "manual")
			e.vectors[orig] = &nodebridge.MemoryEmbedding{JSON: "[1,0,0,0]", Dims: 4}
			e.llm.Enqueue(mockllm.Reply{Text: tc.reply})

			if err := e.run.addOp(context.Background(), memoryOp{content: orig, durability: "permanent", operation: "add"}, nil); err != nil {
				t.Fatalf("addOp error: %v", err)
			}
			if len(e.run.created) != 1 || e.run.created[0].content != orig {
				t.Fatalf("created = %+v, want 1 entry with %q", e.run.created, orig)
			}
			if !reflect.DeepEqual(e.embedCalls, []string{orig}) {
				t.Fatalf("embedCalls = %v, want single call [%q]", e.embedCalls, orig)
			}
			if got := vecOf(t, e.db, e.run.created[0].id); got != "[1.000000,0.000000,0.000000,0.000000]" {
				t.Fatalf("stored vector = %s, want [1.000000,0.000000,0.000000,0.000000]", got)
			}
		})
	}
}

func TestAddOpDedupFailuresDeferOnManualAndFallbackOnAuto(t *testing.T) {
	const orig = "User switches theme manually and prefers compact UI"
	failureReplies := []struct {
		name  string
		reply mockllm.Reply
	}{
		{name: "timeout 504", reply: mockllm.Reply{Status: 504, ErrorMessage: "gateway timeout"}},
		{name: "non-JSON text", reply: mockllm.Reply{Text: "Unable to determine right now."}},
		{name: "unclosed JSON", reply: mockllm.Reply{Text: `{"isDuplicate": false`}},
		{name: "malformed JSON in braces", reply: mockllm.Reply{Text: `{isDuplicate: false}`}},
		{name: "empty JSON object", reply: mockllm.Reply{Text: `{}`}},
		{name: "missing isDuplicate with content", reply: mockllm.Reply{Text: `{"content": "hijacked rewrite"}`}},
		{name: "non-boolean isDuplicate with content", reply: mockllm.Reply{Text: `{"isDuplicate": "false", "content": "hijacked rewrite"}`}},
	}

	for _, tc := range failureReplies {
		t.Run("manual/"+tc.name, func(t *testing.T) {
			e := newAddOpTestEnv(t, "manual")
			e.vectors[orig] = &nodebridge.MemoryEmbedding{JSON: "[1,0,0,0]", Dims: 4}
			e.llm.On(func(*mockllm.Request) bool { return true }, tc.reply)

			if err := e.run.addOp(context.Background(), memoryOp{content: orig, durability: "permanent", operation: "add"}, nil); err != nil {
				t.Fatalf("addOp error: %v", err)
			}
			if len(e.run.created) != 0 {
				t.Fatalf("expected deferred write on [manual] candidate, got created=%+v", e.run.created)
			}
			if got := count(t, e.db, `SELECT count(*) FROM memories`); got != 1 {
				t.Fatalf("memories count = %d, want 1 (only seeded manual memory)", got)
			}
			if !reflect.DeepEqual(e.embedCalls, []string{orig}) {
				t.Fatalf("embedCalls = %v, want [%q]", e.embedCalls, orig)
			}
		})

		t.Run("auto/"+tc.name, func(t *testing.T) {
			e := newAddOpTestEnv(t, "auto")
			e.vectors[orig] = &nodebridge.MemoryEmbedding{JSON: "[1,0,0,0]", Dims: 4}
			e.llm.On(func(*mockllm.Request) bool { return true }, tc.reply)

			if err := e.run.addOp(context.Background(), memoryOp{content: orig, durability: "permanent", operation: "add"}, nil); err != nil {
				t.Fatalf("addOp error: %v", err)
			}
			if len(e.run.created) != 1 || e.run.created[0].content != orig {
				t.Fatalf("created = %+v, want fallback insert of original %q", e.run.created, orig)
			}
			if got := count(t, e.db, `SELECT count(*) FROM memories`); got != 2 {
				t.Fatalf("memories count = %d, want 2", got)
			}
			if !reflect.DeepEqual(e.embedCalls, []string{orig}) {
				t.Fatalf("embedCalls = %v, want single call [%q] (no rewrite re-embed)", e.embedCalls, orig)
			}
			if got := vecOf(t, e.db, e.run.created[0].id); got != "[1.000000,0.000000,0.000000,0.000000]" {
				t.Fatalf("stored vector = %s, want [1.000000,0.000000,0.000000,0.000000]", got)
			}
		})
	}
}

func TestAddOpRewrittenContentReembedsAndAbortsOnReembedFailure(t *testing.T) {
	const orig = "User switches theme manually and prefers compact UI"
	const rewritten = "User prefers compact UI"

	t.Run("re-embeds rewritten text so stored text and vector match", func(t *testing.T) {
		e := newAddOpTestEnv(t, "manual")
		e.vectors[orig] = &nodebridge.MemoryEmbedding{JSON: "[1,0,0,0]", Dims: 4}
		e.vectors[rewritten] = &nodebridge.MemoryEmbedding{JSON: "[0,1,0,0]", Dims: 4}
		e.llm.Enqueue(mockllm.Reply{Text: `{"isDuplicate": false, "content": "` + rewritten + `"}`})

		if err := e.run.addOp(context.Background(), memoryOp{content: orig, durability: "permanent", operation: "add"}, nil); err != nil {
			t.Fatalf("addOp error: %v", err)
		}
		if len(e.run.created) != 1 || e.run.created[0].content != rewritten {
			t.Fatalf("created = %+v, want 1 entry with %q", e.run.created, rewritten)
		}
		if !reflect.DeepEqual(e.embedCalls, []string{orig, rewritten}) {
			t.Fatalf("embedCalls = %v, want [%q %q]", e.embedCalls, orig, rewritten)
		}
		if got := vecOf(t, e.db, e.run.created[0].id); got != "[0.000000,1.000000,0.000000,0.000000]" {
			t.Fatalf("stored vector = %s, want rewritten vector [0.000000,1.000000,0.000000,0.000000]", got)
		}
	})

	reembedFailureCases := []struct {
		name  string
		setup func(e *addOpTestEnv)
	}{
		{
			name: "embedder returns error",
			setup: func(e *addOpTestEnv) {
				e.embedErr[rewritten] = errors.New("embedding service down")
			},
		},
		{
			name: "embedder marks Failed",
			setup: func(e *addOpTestEnv) {
				e.vectors[rewritten] = &nodebridge.MemoryEmbedding{Failed: true, Restore: "boom"}
			},
		},
		{
			name: "embedder returns empty vector",
			setup: func(e *addOpTestEnv) {
				e.vectors[rewritten] = &nodebridge.MemoryEmbedding{JSON: "[]", Dims: 0}
			},
		},
		{
			name: "embedder returns nil",
			setup: func(e *addOpTestEnv) {
				e.vectors[rewritten] = nil
			},
		},
	}

	for _, tc := range reembedFailureCases {
		t.Run("aborts on "+tc.name, func(t *testing.T) {
			e := newAddOpTestEnv(t, "auto")
			e.vectors[orig] = &nodebridge.MemoryEmbedding{JSON: "[1,0,0,0]", Dims: 4}
			tc.setup(e)
			e.llm.Enqueue(mockllm.Reply{Text: `{"isDuplicate": false, "content": "` + rewritten + `"}`})

			if err := e.run.addOp(context.Background(), memoryOp{content: orig, durability: "permanent", operation: "add"}, nil); err != nil {
				t.Fatalf("addOp error: %v", err)
			}
			if len(e.run.created) != 0 {
				t.Fatalf("expected write abort on re-embed failure, got created=%+v", e.run.created)
			}
			if got := count(t, e.db, `SELECT count(*) FROM memories`); got != 1 {
				t.Fatalf("memories count = %d, want 1 (never persist stale vector)", got)
			}
			if !reflect.DeepEqual(e.embedCalls, []string{orig, rewritten}) {
				t.Fatalf("embedCalls = %v, want [%q %q]", e.embedCalls, orig, rewritten)
			}
		})
	}
}
