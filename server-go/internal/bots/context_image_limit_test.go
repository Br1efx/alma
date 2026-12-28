package bots

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestBotContextImageLimitCRUD(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "th_main")

	// Create bot with contextImageLimit = 3.
	lim3 := 3
	b, err := reg.CreateBot(ctx, CreateBotInput{Name: "VisionBot", ContextImageLimit: &lim3})
	if err != nil {
		t.Fatal(err)
	}
	if b.ContextImageLimit == nil || *b.ContextImageLimit != 3 {
		t.Fatalf("created limit = %v, want 3", b.ContextImageLimit)
	}

	// Update to explicit 0 (unlimited) and verify JSON serializes 0 rather than omitting.
	lim0 := 0
	b, err = reg.UpdateBot(ctx, b.ID, UpdateBotInput{ContextImageLimit: &lim0})
	if err != nil {
		t.Fatal(err)
	}
	if b.ContextImageLimit == nil || *b.ContextImageLimit != 0 {
		t.Fatalf("updated unlimited = %v, want 0", b.ContextImageLimit)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"contextImageLimit":0`) {
		t.Fatalf("expected explicit 0 in JSON, got %s", string(raw))
	}

	// Clear back to inherit (nil) and verify field is omitted.
	b, err = reg.UpdateBot(ctx, b.ID, UpdateBotInput{ClearContextImageLimit: true})
	if err != nil {
		t.Fatal(err)
	}
	if b.ContextImageLimit != nil {
		t.Fatalf("cleared limit = %v, want nil", b.ContextImageLimit)
	}
	raw, _ = json.Marshal(b)
	if strings.Contains(string(raw), `"contextImageLimit"`) {
		t.Fatalf("expected nil contextImageLimit omitted in JSON, got %s", string(raw))
	}
}

func TestBotContextImageLimitRoutes(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "th_main")
	orch := NewOrchestrator(reg)
	orch.Attach(&fakeHost{db: db})

	r := router.New("")
	Register(r, RoutesDeps{Orchestrator: orch})

	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		raw := []byte(body)
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rt := r.Lookup(req)
		if rt == nil {
			t.Fatalf("route not found: %s %s", method, path)
		}
		if err := rt.Handler(w, req, raw, false); err != nil {
			t.Fatalf("handler error on %s %s: %v", method, path, err)
		}
		return w
	}

	// POST with "unlimited" string normalizes to 0.
	w := do(http.MethodPost, "/api/bots", `{"name":"Sketch","contextImageLimit":"unlimited","createDm":false}`)
	if w.Code != 200 {
		t.Fatalf("POST status=%d body=%s", w.Code, w.Body.String())
	}
	var created struct {
		ID                string `json:"id"`
		ContextImageLimit *int   `json:"contextImageLimit"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ContextImageLimit == nil || *created.ContextImageLimit != 0 {
		t.Fatalf("POST unlimited got %v", created.ContextImageLimit)
	}

	// PUT to 5.
	w = do(http.MethodPut, "/api/bots/"+created.ID, `{"contextImageLimit":5}`)
	if w.Code != 200 {
		t.Fatalf("PUT 5 status=%d body=%s", w.Code, w.Body.String())
	}
	got, err := reg.GetBot(ctx, created.ID)
	if err != nil || got.ContextImageLimit == nil || *got.ContextImageLimit != 5 {
		t.Fatalf("after PUT 5: %+v err=%v", got, err)
	}

	// PUT to null clears back to inherit.
	w = do(http.MethodPut, "/api/bots/"+created.ID, `{"contextImageLimit":null}`)
	if w.Code != 200 {
		t.Fatalf("PUT null status=%d body=%s", w.Code, w.Body.String())
	}
	got, _ = reg.GetBot(ctx, created.ID)
	if got.ContextImageLimit != nil {
		t.Fatalf("after PUT null: %v", *got.ContextImageLimit)
	}

	// Invalid values return 400.
	for _, bad := range []string{`{"contextImageLimit":-2}`, `{"contextImageLimit":"invalid"}`, `{"contextImageLimit":1.5}`} {
		w = do(http.MethodPut, "/api/bots/"+created.ID, bad)
		if w.Code != 400 {
			t.Fatalf("PUT %s status=%d, want 400; body=%s", bad, w.Code, w.Body.String())
		}
	}
}
