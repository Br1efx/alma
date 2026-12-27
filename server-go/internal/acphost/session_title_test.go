package acphost

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
)

type recordingBroadcaster struct {
	events []struct {
		typ  string
		data any
	}
}

func (b *recordingBroadcaster) Broadcast(_ context.Context, typ string, data any, _ []string) error {
	b.events = append(b.events, struct {
		typ  string
		data any
	}{typ: typ, data: data})
	return nil
}

func newSessionTitleTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return routetest.DB(t, `
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT NOT NULL, metadata TEXT, updated_at TEXT NOT NULL);
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
CREATE TABLE providers (id TEXT PRIMARY KEY, type TEXT NOT NULL, enabled INTEGER NOT NULL, api_key TEXT, base_url TEXT, models TEXT, available_models TEXT);
`)
}

func TestOnSessionTitle(t *testing.T) {
	db := newSessionTitleTestDB(t)
	bc := &recordingBroadcaster{}
	h := New(Deps{
		DB:      func() *sql.DB { return db },
		Threads: bc,
	})

	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, metadata, updated_at) VALUES ('t1', 'New Chat', '{}', '2026-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}

	h.onSessionTitle("t1", "ACP Generated")

	var title, rawMeta string
	if err := db.QueryRow(`SELECT title, metadata FROM chat_threads WHERE id = 't1'`).Scan(&title, &rawMeta); err != nil {
		t.Fatal(err)
	}
	if title != "ACP Generated" {
		t.Fatalf("title = %q, want %q", title, "ACP Generated")
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(rawMeta), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["autoTitle"] != "ACP Generated" || meta["titleSource"] != "acp" {
		t.Fatalf("unexpected meta: %v", meta)
	}
	if len(bc.events) != 1 || bc.events[0].typ != "title_generated" {
		t.Fatalf("unexpected broadcasts: %+v", bc.events)
	}

	// Default titleFollowsConversation=false: do not overwrite an already-titled thread.
	h.onSessionTitle("t1", "Second Title")
	if err := db.QueryRow(`SELECT title FROM chat_threads WHERE id = 't1'`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "ACP Generated" {
		t.Fatalf("should not overwrite when follow disabled, got %q", title)
	}

	// Enable titleFollowsConversation: autoTitle matching lets it update without changing updated_at.
	if _, err := db.Exec(`UPDATE chat_threads SET updated_at = '2026-01-02T00:00:00.000Z' WHERE id = 't1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"chat":{"titleFollowsConversation":true}}')`); err != nil {
		t.Fatal(err)
	}
	h.onSessionTitle("t1", "Second Title")
	var updatedAt string
	if err := db.QueryRow(`SELECT title, updated_at FROM chat_threads WHERE id = 't1'`).Scan(&title, &updatedAt); err != nil {
		t.Fatal(err)
	}
	if title != "Second Title" || updatedAt != "2026-01-02T00:00:00.000Z" {
		t.Fatalf("follow update got title=%q updatedAt=%q", title, updatedAt)
	}

	// titleByUser=true is never overwritten.
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, metadata, updated_at) VALUES ('t2', 'New Chat', '{"titleByUser":true}', '2026-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	h.onSessionTitle("t2", "Should Ignore")
	if err := db.QueryRow(`SELECT title FROM chat_threads WHERE id = 't2'`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "New Chat" {
		t.Fatalf("user-renamed thread overwritten: %q", title)
	}

	// When a tool model is configured, ACP title is skipped.
	if _, err := db.Exec(`UPDATE app_settings SET settings_data = '{"toolModel":{"model":"openai:gpt-4o-mini"}}' WHERE id = 'default'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, metadata, updated_at) VALUES ('t3', 'New Chat', '{}', '2026-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	h.onSessionTitle("t3", "Should Skip")
	if err := db.QueryRow(`SELECT title FROM chat_threads WHERE id = 't3'`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "New Chat" {
		t.Fatalf("thread with toolModel should skip ACP title, got %q", title)
	}
}
