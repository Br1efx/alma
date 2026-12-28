package threadshttp

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG184ContextImages: GET/PUT /api/threads/:threadId/context-images, as
// server.ts answers them.
func TestG184ContextImages(t *testing.T) {
	t.Setenv("TZ", "UTC")
	db, reg, _ := setupB26(t)
	const p = "/api/threads/t/context-images"
	call := func(method, target, body string, status int) string {
		t.Helper()
		return string(jsonx.Marshal(routetest.Obj(t, reg, method, target, body, status)))
	}
	if got := call("GET", "/api/threads/none/context-images", "", 404); got != `{"error":"Thread not found"}` {
		t.Fatal(got)
	}
	if got := call("PUT", "/api/threads/none/context-images", `{"keepRecent":1}`, 404); got != `{"error":"Thread not found"}` {
		t.Fatal(got)
	}
	settled(t, db)
	if got := call("GET", p, "", 200); got != `{"threadId":"t","images":[],"excludedCount":0,"limit":{"effective":0,"source":"global","thread":null,"bot":null,"global":0}}` {
		t.Fatal(got)
	}
	// The same cache file in both messages is one row, at its latest place.
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`,
		`{"id":"u","role":"user","parts":[{"type":"text","text":"look"},{"type":"file","mediaType":"image/png","url":"http://localhost:23001/api/gallery/cache/inline-aaaa.png"},{"type":"file","mediaType":"image/png","url":"https://example.invalid/b.png"}]}`)
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`,
		`{"id":"a","role":"assistant","parts":[{"type":"tool-Screenshot","state":"output-available","output":{"image_cache_file":"inline-aaaa.png"}},{"type":"text","text":"hi"}]}`)
	got := routetest.Obj(t, reg, "GET", p, "", 200)
	imgs := got.Val("images").([]any)
	if len(imgs) != 2 || got.Val("excludedCount") != 0.0 {
		t.Fatalf("list: %s", jsonx.Marshal(got))
	}
	second := string(jsonx.Marshal(imgs[1]))
	if second != `{"key":"inline-aaaa.png","messageId":"a","role":"assistant","source":"tool","toolName":"Screenshot","url":"/api/gallery/cache/inline-aaaa.png","excluded":false}` {
		t.Fatal(second)
	}
	firstKey := imgs[0].(*jsonx.Object).Val("key").(string)

	readMeta := func() (ex, path, updated string) {
		t.Helper()
		if err := db.QueryRow(`SELECT coalesce(json_extract(metadata, '$.contextImageExclusions'), ''), json_extract(metadata, '$.activePath'), updated_at FROM chat_threads WHERE id = 't'`).Scan(&ex, &path, &updated); err != nil {
			t.Fatal(err)
		}
		return
	}
	_, _, before := readMeta()

	// keepRecent: the newest N kept, the rest taken out; metadata merged,
	// updatedAt left alone.
	got = routetest.Obj(t, reg, "PUT", p, `{"keepRecent":1}`, 200)
	if got.Val("excludedCount") != 1.0 || !jsonx.Truthy(got.Val("images").([]any)[0].(*jsonx.Object).Val("excluded")) {
		t.Fatalf("keepRecent 1: %s", jsonx.Marshal(got))
	}
	if ex, path, after := readMeta(); ex != `["`+firstKey+`"]` || path != `["u","a"]` || after != before {
		t.Fatalf("stored: %s %s %s->%s", ex, path, before, after)
	}
	if got := routetest.Obj(t, reg, "GET", p, "", 200); got.Val("excludedCount") != 1.0 {
		t.Fatalf("GET after PUT: %s", jsonx.Marshal(got))
	}
	// Number(body.keepRecent): null and [] are 0, "2" is 2.
	for body, n := range map[string]float64{`{"keepRecent":null}`: 2, `{"keepRecent":[]}`: 2, `{"keepRecent":"2"}`: 0, `{"keepRecent":99}`: 0} {
		if got := routetest.Obj(t, reg, "PUT", p, body, 200); got.Val("excludedCount") != n {
			t.Fatalf("%s: %s", body, jsonx.Marshal(got))
		}
	}
	for _, body := range []string{`{"keepRecent":-1}`, `{"keepRecent":1.5}`, `{"keepRecent":"x"}`, `{"keepRecent":{}}`} {
		if got := call("PUT", p, body, 400); got != `{"error":"keepRecent must be a whole number"}` {
			t.Fatalf("%s: %s", body, got)
		}
	}
	for _, body := range []string{`{}`, `{"excluded":"inline-aaaa.png"}`} {
		if got := call("PUT", p, body, 400); got != `{"error":"excluded must be a list of image keys"}` {
			t.Fatalf("%s: %s", body, got)
		}
	}
	// excluded: the whole set, cleaned; keys of no image are kept.
	got = routetest.Obj(t, reg, "PUT", p, `{"excluded":["inline-aaaa.png","inline-aaaa.png",3,"gone.png"]}`, 200)
	if got.Val("excludedCount") != 1.0 {
		t.Fatalf("excluded: %s", jsonx.Marshal(got))
	}
	if ex, _, _ := readMeta(); ex != `["inline-aaaa.png","gone.png"]` {
		t.Fatalf("stored %s", ex)
	}
}

func TestContextImageLimitHierarchyAndManualCoop(t *testing.T) {
	t.Setenv("TZ", "UTC")
	db, reg, _ := setupB26(t)
	settled(t, db)
	exec(t, db, `CREATE TABLE IF NOT EXISTS app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL)`)
	exec(t, db, `CREATE TABLE IF NOT EXISTS bots (id TEXT PRIMARY KEY, name TEXT NOT NULL, dm_thread_id TEXT, context_image_limit INTEGER)`)
	exec(t, db, `INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"chat":{"contextImageLimit":3}}')`)
	exec(t, db, `INSERT INTO bots (id, name, dm_thread_id, context_image_limit) VALUES ('b1', 'Designer', 't', 2)`)

	// Put 5 distinct images into thread 't' (oldest -> newest: img1..img5).
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`,
		`{"id":"u","role":"user","parts":[`+
			`{"type":"file","mediaType":"image/png","url":"http://localhost:23001/api/gallery/cache/img1.png"},`+
			`{"type":"file","mediaType":"image/png","url":"http://localhost:23001/api/gallery/cache/img2.png"},`+
			`{"type":"file","mediaType":"image/png","url":"http://localhost:23001/api/gallery/cache/img3.png"}`+
			`]}`)
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`,
		`{"id":"a","role":"assistant","parts":[`+
			`{"type":"tool-Screenshot","state":"output-available","output":{"image_cache_file":"img4.png"}},`+
			`{"type":"tool-Screenshot","state":"output-available","output":{"image_cache_file":"img5.png"}}`+
			`]}`)

	const p = "/api/threads/t/context-images"

	// 1. Thread inherits Bot limit (2) over Global (3): img1..img3 auto-excluded by limit, img4..img5 included.
	got := routetest.Obj(t, reg, "GET", p, "", 200)
	if got.Val("excludedCount") != 3.0 {
		t.Fatalf("bot limit=2 expected 3 excluded: %s", jsonx.Marshal(got))
	}
	lim := got.Val("limit").(*jsonx.Object)
	if lim.Val("effective") != 2.0 || lim.Val("source") != "bot" || lim.Val("botName") != "Designer" || lim.Val("global") != 3.0 {
		t.Fatalf("unexpected limit resolution: %s", jsonx.Marshal(lim))
	}
	imgs := got.Val("images").([]any)
	if imgs[0].(*jsonx.Object).Val("excludedBy") != "limit" || imgs[3].(*jsonx.Object).Val("excluded") != false {
		t.Fatalf("unexpected excludedBy: %s", jsonx.Marshal(got))
	}

	// 2. Manual toggle: exclude img4 (inside window) and include img2 (outside window).
	got = routetest.Obj(t, reg, "PUT", p, `{"toggleKey":"img4.png","excluded":true}`, 200)
	if got.Val("excludedCount") != 4.0 {
		t.Fatalf("manual exclude img4: %s", jsonx.Marshal(got))
	}
	got = routetest.Obj(t, reg, "PUT", p, `{"toggleKey":"img2.png","excluded":false}`, 200)
	if got.Val("excludedCount") != 3.0 {
		t.Fatalf("manual include img2: %s", jsonx.Marshal(got))
	}
	imgs = got.Val("images").([]any)
	// img1: limit-excluded, img2: included, img3: limit-excluded, img4: manual-excluded, img5: included
	if imgs[1].(*jsonx.Object).Val("excluded") != false || imgs[3].(*jsonx.Object).Val("excludedBy") != "manual" {
		t.Fatalf("manual coop mismatch: %s", jsonx.Marshal(got))
	}

	// 3. Thread override to unlimited (0): img1, img3 auto-reappear while manual exclusion img4 stays excluded.
	got = routetest.Obj(t, reg, "PUT", p, `{"limit":"unlimited"}`, 200)
	if got.Val("excludedCount") != 1.0 {
		t.Fatalf("thread unlimited keeps manual exclude img4: %s", jsonx.Marshal(got))
	}
	lim = got.Val("limit").(*jsonx.Object)
	if lim.Val("effective") != 0.0 || lim.Val("source") != "thread" || lim.Val("thread") != 0.0 {
		t.Fatalf("thread unlimited limit obj: %s", jsonx.Marshal(lim))
	}

	// 4. Thread override to 1: keeps only img5 (img4 still manually excluded, img1..img3 auto-excluded).
	got = routetest.Obj(t, reg, "PUT", p, `{"limit":1}`, 200)
	if got.Val("excludedCount") != 4.0 {
		t.Fatalf("thread limit 1: %s", jsonx.Marshal(got))
	}

	// 5. Reset thread override (null): falls back to Bot limit (2).
	got = routetest.Obj(t, reg, "PUT", p, `{"limit":null}`, 200)
	lim = got.Val("limit").(*jsonx.Object)
	if lim.Val("effective") != 2.0 || lim.Val("source") != "bot" || lim.Val("thread") != nil {
		t.Fatalf("reset to bot: %s", jsonx.Marshal(lim))
	}

	// 6. restoreAll puts all 5 images back into context.
	got = routetest.Obj(t, reg, "PUT", p, `{"restoreAll":true}`, 200)
	if got.Val("excludedCount") != 0.0 {
		t.Fatalf("restoreAll: %s", jsonx.Marshal(got))
	}

	// 7. Invalid limit is rejected with 400.
	if errObj := routetest.Obj(t, reg, "PUT", p, `{"limit":-1}`, 400); errObj.Val("error") == nil {
		t.Fatalf("expected 400 error for negative limit")
	}
	if errObj := routetest.Obj(t, reg, "PUT", p, `{"limit":"bogus"}`, 400); errObj.Val("error") == nil {
		t.Fatalf("expected 400 error for bogus limit")
	}
}
