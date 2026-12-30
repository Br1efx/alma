package memories

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mockllm"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

type replaceEnv struct {
	db  *sql.DB
	llm *mockllm.Server
	svc *Service
}

func newReplaceEnv(t *testing.T) *replaceEnv {
	t.Helper()
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	t.Setenv("ALMA_PLUGINS_DIR", t.TempDir())
	toolmodel.SetPluginsEmpty(func() bool { return true })
	t.Cleanup(func() { toolmodel.SetPluginsEmpty(nil) })

	db := routetest.DB(t, g322Schema+`
ALTER TABLE chat_threads ADD COLUMN is_incognito INTEGER;
ALTER TABLE chat_threads ADD COLUMN model TEXT;
ALTER TABLE chat_threads ADD COLUMN updated_at TEXT;
CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, metadata TEXT);
CREATE TABLE channel_mappings (thread_id TEXT, platform TEXT, external_user_id TEXT, external_chat_id TEXT, is_active INTEGER, attached INTEGER);`)
	exec(t, db, `DROP TABLE memory_embeddings; CREATE VIRTUAL TABLE memory_embeddings USING vec0(memory_id TEXT PRIMARY KEY, embedding FLOAT[4])`)

	llm := mockllm.New()
	t.Cleanup(llm.Close)
	exec(t, db, `INSERT INTO providers (id, name, type, api_key, base_url, created_at, updated_at) VALUES ('p1', 'P', 'custom', 'k', ?, 'c', 'u')`, llm.URL+"/v1")
	exec(t, db, `INSERT OR REPLACE INTO chat_threads (id, model) VALUES ('t1', 'p1:chat')`)
	exec(t, db, `INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"memory":{"toolModel":"p1:tool"}}')`)

	dbf := func() *sql.DB { return db }
	s := &Service{
		DB:    dbf,
		Ready: func(context.Context) (bool, error) { return true, nil },
		Embed: func(_ context.Context, text *string) (*nodebridge.MemoryEmbedding, error) {
			if text == nil {
				return &nodebridge.MemoryEmbedding{Dims: 4}, nil
			}
			// Folder preferences share vector [1,0,0,0]; hometown uses [0,1,0,0].
			vec := "[1,0,0,0]"
			if strings.Contains(strings.ToLower(*text), "hometown") || strings.Contains(strings.ToLower(*text), "nanjing") {
				vec = "[0,1,0,0]"
			}
			return &nodebridge.MemoryEmbedding{JSON: vec, Dims: 4}, nil
		},
		Gen: &toolgen.Service{DB: dbf, Net: &providers.Streamer{DB: dbf}},
	}
	s.Register(router.New(""))
	return &replaceEnv{db: db, llm: llm, svc: s}
}

func (e *replaceEnv) seed(t *testing.T, id, content, meta, vec string) {
	t.Helper()
	putMemory(t, e.db, id, content, meta)
	exec(t, e.db, `INSERT INTO memory_embeddings (memory_id, embedding) VALUES (?, ?)`, id, vec)
}

func (e *replaceEnv) runTurn(t *testing.T, userText string) *jsonx.Object {
	t.Helper()
	part := func(text string) []any {
		o := jsonx.NewObject()
		o.Set("type", "text")
		o.Set("text", text)
		return []any{o}
	}
	patch, err := e.svc.AfterTurn(context.Background(), TurnMemory{
		ThreadID:    "t1",
		MessageID:   "a1",
		HostZone:    "UTC",
		TimeSamples: []string{"4:05:06 AM", "3:04:05 PM"},
		Messages: func(context.Context, string) ([]TurnMessage, error) {
			return []TurnMessage{
				{Role: "user", Parts: part(userText)},
				{Role: "assistant", Parts: part("Got it.")},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return patch
}

func (e *replaceEnv) memoryContents(t *testing.T) []string {
	t.Helper()
	rows, err := e.db.Query(`SELECT content FROM memories ORDER BY content`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (e *replaceEnv) count(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func patchContents(patch *jsonx.Object, key string) []string {
	if patch == nil {
		return nil
	}
	arr, ok := patch.Val(key).([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, it := range arr {
		if o, ok := jsonx.AsObject(it); ok {
			if c, ok := o.Val("content").(string); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

func TestExtractReplaceNormal(t *testing.T) {
	e := newReplaceEnv(t)
	e.seed(t, "m-violet", "I prefer violet folders.", `{"durability":"permanent"}`, "[1,0,0,0]")
	e.llm.SetDefault(mockllm.Reply{Text: `[]`})
	e.llm.Enqueue(
		mockllm.Reply{Text: `[{"operation":"replace","replaces":"violet folders","content":"I prefer green folders.","durability":"permanent"}]`},
		mockllm.Reply{Text: `[1]`},
	)

	patch := e.runTurn(t, "Actually I prefer green folders instead of violet folders.")
	if got := e.memoryContents(t); !slices.Equal(got, []string{"I prefer green folders."}) {
		t.Fatalf("memories = %v, want [I prefer green folders.]", got)
	}
	if n := e.count(t, "memory_embeddings"); n != 1 {
		t.Fatalf("memory_embeddings count = %d, want 1", n)
	}
	if n := e.count(t, "memory_archive"); n != 0 {
		t.Fatalf("memory_archive count = %d, want 0", n)
	}
	if got := patchContents(patch, "createdMemories"); !slices.Equal(got, []string{"I prefer green folders."}) {
		t.Fatalf("createdMemories = %v", got)
	}
	if got := patchContents(patch, "deletedMemories"); !slices.Equal(got, []string{"I prefer violet folders."}) {
		t.Fatalf("deletedMemories = %v", got)
	}
}

func TestExtractReplaceInsertFailurePreservesOld(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
	}{
		{
			name:  "operation replace",
			reply: `[{"operation":"replace","replaces":"violet folders","content":"I prefer green folders.","durability":"permanent"}]`,
		},
		{
			name:  "operation add with replaces",
			reply: `[{"operation":"add","replaces":"violet folders","content":"I prefer green folders.","durability":"permanent"}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			e := newReplaceEnv(t)
			e.seed(t, "m-violet", "I prefer violet folders.", `{"durability":"permanent"}`, "[1,0,0,0]")
			exec(t, e.db, `CREATE TRIGGER block_green BEFORE INSERT ON memories WHEN NEW.content LIKE '%green folders%' BEGIN SELECT RAISE(ABORT, 'blocked green insert'); END`)

			e.llm.SetDefault(mockllm.Reply{Text: `[]`})
			e.llm.Enqueue(
				mockllm.Reply{Text: tc.reply},
				mockllm.Reply{Text: `[1]`},
			)

			patch := e.runTurn(t, "Actually I prefer green folders instead of violet folders.")
			if got := e.memoryContents(t); !slices.Equal(got, []string{"I prefer violet folders."}) {
				t.Fatalf("memories = %v, want original preserved", got)
			}
			if n := e.count(t, "memory_embeddings"); n != 1 {
				t.Fatalf("memory_embeddings count = %d, want 1", n)
			}
			if n := e.count(t, "memory_archive"); n != 0 {
				t.Fatalf("memory_archive count = %d, want 0", n)
			}
			if got := patchContents(patch, "createdMemories"); len(got) != 0 {
				t.Fatalf("createdMemories = %v, want empty", got)
			}
			if got := patchContents(patch, "deletedMemories"); len(got) != 0 {
				t.Fatalf("deletedMemories = %v, want empty", got)
			}
			if !strings.Contains(logs.String(), "Error replacing memory") || !strings.Contains(logs.String(), "blocked green insert") {
				t.Fatalf("expected failure log, got:\n%s", logs.String())
			}
		})
	}
}

func TestExtractReplaceFailureProtectsTemporaryFromSameTurnCleanup(t *testing.T) {
	e := newReplaceEnv(t)
	e.seed(t, "m-temp", "I prefer violet folders.", `{"durability":"temporary"}`, "[1,0,0,0]")
	exec(t, e.db, `CREATE TRIGGER block_green BEFORE INSERT ON memories WHEN NEW.content LIKE '%green folders%' BEGIN SELECT RAISE(ABORT, 'blocked green insert'); END`)

	e.llm.SetDefault(mockllm.Reply{Text: `["m-temp"]`})
	e.llm.Enqueue(
		mockllm.Reply{Text: `[{"operation":"replace","replaces":"violet folders","content":"I prefer green folders.","durability":"temporary"}]`},
		mockllm.Reply{Text: `[1]`},
	)

	patch := e.runTurn(t, "Actually I prefer green folders instead of violet folders.")
	if got := e.memoryContents(t); !slices.Equal(got, []string{"I prefer violet folders."}) {
		t.Fatalf("memories = %v, want temporary memory preserved", got)
	}
	if got := patchContents(patch, "deletedMemories"); len(got) != 0 {
		t.Fatalf("deletedMemories = %v, want empty", got)
	}
}

func TestExtractStandaloneDelete(t *testing.T) {
	e := newReplaceEnv(t)
	e.seed(t, "m-violet", "I prefer violet folders.", `{"durability":"permanent"}`, "[1,0,0,0]")
	e.llm.SetDefault(mockllm.Reply{Text: `[]`})
	e.llm.Enqueue(
		mockllm.Reply{Text: `[{"operation":"delete","content":"violet folders"}]`},
		mockllm.Reply{Text: `[1]`},
	)

	patch := e.runTurn(t, "Forget that I prefer violet folders.")
	if got := e.memoryContents(t); len(got) != 0 {
		t.Fatalf("memories = %v, want empty", got)
	}
	if n := e.count(t, "memory_embeddings"); n != 0 {
		t.Fatalf("memory_embeddings count = %d, want 0", n)
	}
	if n := e.count(t, "memory_archive"); n != 0 {
		t.Fatalf("memory_archive count = %d, want 0", n)
	}
	if got := patchContents(patch, "deletedMemories"); !slices.Equal(got, []string{"I prefer violet folders."}) {
		t.Fatalf("deletedMemories = %v", got)
	}
}

func TestExtractUnrelatedDeleteAndAddInSameTurn(t *testing.T) {
	t.Run("unrelated delete persists even when add insert fails", func(t *testing.T) {
		logs := captureLogs(t)
		e := newReplaceEnv(t)
		e.seed(t, "m-home", "User is from Nanjing.", `{"durability":"permanent"}`, "[0,1,0,0]")
		exec(t, e.db, `CREATE TRIGGER block_green BEFORE INSERT ON memories WHEN NEW.content LIKE '%green folders%' BEGIN SELECT RAISE(ABORT, 'blocked green insert'); END`)

		e.llm.SetDefault(mockllm.Reply{Text: `[]`})
		e.llm.Enqueue(
			mockllm.Reply{Text: `[{"operation":"delete","content":"User's hometown"},{"operation":"add","content":"I prefer green folders.","durability":"permanent"}]`},
			mockllm.Reply{Text: `[1]`},
		)

		patch := e.runTurn(t, "Forget my hometown, and remember I prefer green folders.")
		if got := e.memoryContents(t); len(got) != 0 {
			t.Fatalf("memories = %v, want unrelated delete to stay committed", got)
		}
		if got := patchContents(patch, "deletedMemories"); !slices.Equal(got, []string{"User is from Nanjing."}) {
			t.Fatalf("deletedMemories = %v", got)
		}
		if got := patchContents(patch, "createdMemories"); len(got) != 0 {
			t.Fatalf("createdMemories = %v, want empty", got)
		}
		if !strings.Contains(logs.String(), "Error storing memory") || !strings.Contains(logs.String(), "blocked green insert") {
			t.Fatalf("expected add failure log, got:\n%s", logs.String())
		}
	})

	t.Run("unrelated delete and add both succeed", func(t *testing.T) {
		e := newReplaceEnv(t)
		e.seed(t, "m-home", "User is from Nanjing.", `{"durability":"permanent"}`, "[0,1,0,0]")
		e.llm.SetDefault(mockllm.Reply{Text: `[]`})
		e.llm.Enqueue(
			mockllm.Reply{Text: `[{"operation":"delete","content":"User's hometown"},{"operation":"add","content":"I prefer green folders.","durability":"permanent"}]`},
			mockllm.Reply{Text: `[1]`},
		)

		patch := e.runTurn(t, "Forget my hometown, and remember I prefer green folders.")
		if got := e.memoryContents(t); !slices.Equal(got, []string{"I prefer green folders."}) {
			t.Fatalf("memories = %v, want [I prefer green folders.]", got)
		}
		if got := patchContents(patch, "deletedMemories"); !slices.Equal(got, []string{"User is from Nanjing."}) {
			t.Fatalf("deletedMemories = %v", got)
		}
		if got := patchContents(patch, "createdMemories"); !slices.Equal(got, []string{"I prefer green folders."}) {
			t.Fatalf("createdMemories = %v", got)
		}
	})
}

func TestExtractReplaceDeletesOldWhenSurvivingDuplicateExists(t *testing.T) {
	e := newReplaceEnv(t)
	e.seed(t, "m-violet", "I prefer violet folders.", `{"durability":"permanent"}`, "[1,0,0,0]")
	// Cosine similarity 0.8 with [1,0,0,0]: strictly ranked #2 behind m-violet
	// for delete search, and still above 0.3 for dedup.
	e.seed(t, "m-green", "I prefer green folders.", `{"durability":"permanent"}`, "[0.8,0.6,0,0]")
	e.llm.SetDefault(mockllm.Reply{Text: `[]`})
	e.llm.Enqueue(
		mockllm.Reply{Text: `[{"operation":"replace","replaces":"violet folders","content":"I prefer green folders.","durability":"permanent"}]`},
		mockllm.Reply{Text: `[1]`}, // deletes m-violet only
		mockllm.Reply{Text: `{"isDuplicate":true,"duplicateOf":1,"reason":"already stored"}`},
	)

	patch := e.runTurn(t, "Actually I prefer green folders, not violet.")
	if got := e.memoryContents(t); !slices.Equal(got, []string{"I prefer green folders."}) {
		t.Fatalf("memories = %v, want only surviving green memory", got)
	}
	if got := patchContents(patch, "createdMemories"); len(got) != 0 {
		t.Fatalf("createdMemories = %v, want empty (deduped against survivor)", got)
	}
	if got := patchContents(patch, "deletedMemories"); !slices.Equal(got, []string{"I prefer violet folders."}) {
		t.Fatalf("deletedMemories = %v", got)
	}
}

func TestExtractReplaceAbortsOnAmbiguousDuplicateVerdict(t *testing.T) {
	for _, tc := range []struct {
		name       string
		dedupReply string
	}{
		{
			name:       "missing duplicateOf",
			dedupReply: `{"isDuplicate":true}`,
		},
		{
			name:       "out-of-range duplicateOf",
			dedupReply: `{"isDuplicate":true,"duplicateOf":2}`,
		},
		{
			name:       "non-positive duplicateOf",
			dedupReply: `{"isDuplicate":true,"duplicateOf":0}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newReplaceEnv(t)
			e.seed(t, "m-violet", "I prefer violet folders.", `{"durability":"permanent"}`, "[1,0,0,0]")
			// Unrelated surviving candidate with cosine similarity 0.8: ranked #2
			// behind m-violet for delete search and above 0.3 for dedup.
			e.seed(t, "m-notebook", "I prefer dot-grid notebooks.", `{"durability":"permanent"}`, "[0.8,0.6,0,0]")
			e.llm.SetDefault(mockllm.Reply{Text: `[]`})
			e.llm.Enqueue(
				mockllm.Reply{Text: `[{"operation":"replace","replaces":"violet folders","content":"I prefer green folders.","durability":"permanent"}]`},
				mockllm.Reply{Text: `[1]`}, // selects m-violet
				mockllm.Reply{Text: tc.dedupReply},
			)

			patch := e.runTurn(t, "Actually I prefer green folders instead of violet folders.")
			want := []string{"I prefer dot-grid notebooks.", "I prefer violet folders."}
			if got := e.memoryContents(t); !slices.Equal(got, want) {
				t.Fatalf("memories = %v, want %v", got, want)
			}
			if n := e.count(t, "memory_embeddings"); n != 2 {
				t.Fatalf("memory_embeddings count = %d, want 2", n)
			}
			var violetVecs int
			if err := e.db.QueryRow(`SELECT COUNT(*) FROM memory_embeddings WHERE memory_id = 'm-violet'`).Scan(&violetVecs); err != nil {
				t.Fatal(err)
			}
			if violetVecs != 1 {
				t.Fatalf("m-violet embedding count = %d, want 1", violetVecs)
			}
			if n := e.count(t, "memory_archive"); n != 0 {
				t.Fatalf("memory_archive count = %d, want 0", n)
			}
			if got := patchContents(patch, "createdMemories"); len(got) != 0 {
				t.Fatalf("createdMemories = %v, want empty", got)
			}
			if got := patchContents(patch, "deletedMemories"); len(got) != 0 {
				t.Fatalf("deletedMemories = %v, want empty", got)
			}
		})
	}
}

func TestExtractReplaceAbortsWhenDuplicateTargetDisappears(t *testing.T) {
	e := newReplaceEnv(t)
	e.seed(t, "m-violet", "I prefer violet folders.", `{"durability":"temporary"}`, "[1,0,0,0]")
	e.seed(t, "m-green", "I prefer green folders.", `{"durability":"permanent"}`, "[0.8,0.6,0,0]")
	// Even if same-turn temporary cleanup asks to delete m-violet, aborting
	// the replacement marks it preserved.
	e.llm.SetDefault(mockllm.Reply{Text: `["m-violet"]`})
	e.llm.Once(func(req *mockllm.Request) bool {
		if !strings.Contains(req.LastUserText(), "Is the new memory essentially a duplicate") {
			return false
		}
		exec(t, e.db, `DELETE FROM memory_embeddings WHERE memory_id = 'm-green'`)
		exec(t, e.db, `DELETE FROM memories WHERE id = 'm-green'`)
		return true
	}, mockllm.Reply{Text: `{"isDuplicate":true,"duplicateOf":1,"reason":"already stored"}`})
	e.llm.Enqueue(
		mockllm.Reply{Text: `[{"operation":"replace","replaces":"violet folders","content":"I prefer green folders.","durability":"temporary"}]`},
		mockllm.Reply{Text: `[1]`}, // selects m-violet
	)

	patch := e.runTurn(t, "Actually I prefer green folders instead of violet folders.")
	if got := e.memoryContents(t); !slices.Equal(got, []string{"I prefer violet folders."}) {
		t.Fatalf("memories = %v, want original preserved", got)
	}
	var violetVecs int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM memory_embeddings WHERE memory_id = 'm-violet'`).Scan(&violetVecs); err != nil {
		t.Fatal(err)
	}
	if violetVecs != 1 {
		t.Fatalf("m-violet embedding count = %d, want 1", violetVecs)
	}
	if n := e.count(t, "memory_archive"); n != 0 {
		t.Fatalf("memory_archive count = %d, want 0", n)
	}
	if got := patchContents(patch, "createdMemories"); len(got) != 0 {
		t.Fatalf("createdMemories = %v, want empty", got)
	}
	if got := patchContents(patch, "deletedMemories"); len(got) != 0 {
		t.Fatalf("deletedMemories = %v, want empty", got)
	}
}
