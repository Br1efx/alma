package memories

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mockllm"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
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
	got := dedupeRetrievedMemories(items, 2, nil, recallDedupThreshold)
	ids := []string{}
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want := []string{"manual-1", "other-1"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("got %v, want %v", ids, want)
	}

	simItems := []any{
		memObj("auto-1", "用户会自己切换选项，没有默认设置", "auto", 0.91),
		memObj("manual-1", "我会自己切换选项，没有固定默认值", "manual", 0.86),
		memObj("distinct-1", "用户使用 Windows 电脑", "auto", 0.65),
	}
	embeds := map[string][]float32{
		"auto-1":     {0.9, 0.4, 0},
		"manual-1":   {0.89, 0.45, 0},
		"distinct-1": {0, 0, 1},
	}
	got = dedupeRetrievedMemories(simItems, 2, embeds, recallDedupThreshold)
	ids = ids[:0]
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want = []string{"manual-1", "distinct-1"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("semantic dedupe got %v, want %v", ids, want)
	}

	bothManual := []any{
		memObj("manual-1", "Rule A for tool foo", "manual", 0.92),
		memObj("manual-2", "Rule B for tool foo", "manual", 0.89),
	}
	bothManualEmbeds := map[string][]float32{
		"manual-1": {1, 0},
		"manual-2": {0.99, 0.1},
	}
	got = dedupeRetrievedMemories(bothManual, 5, bothManualEmbeds, recallDedupThreshold)
	ids = ids[:0]
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want = []string{"manual-1", "manual-2"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("distinct manual entries should both stay: got %v, want %v", ids, want)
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
