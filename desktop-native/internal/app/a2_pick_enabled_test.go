package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The tool picker offers the chat picker's enabled models when a provider's
// own list is empty, never an ACP agent's (Discord: Moon).
func TestA2PickOffersEnabledModels(t *testing.T) {
	a := New()
	st := a.a2PickSt()
	st.asked, st.loaded, st.ready = true, true, true
	st.models = []api.Model{{ProviderID: "o", ProviderType: "openai", ID: "gpt-4o-mini"}}
	a.models = []api.Model{
		{ProviderID: "o", ProviderType: "openai", ID: "gpt-4o-mini"},
		{ProviderID: "local", ProviderType: "custom", ID: "qwen3"},
		{ProviderID: "cc", ProviderType: "acp", ID: "claude-code"},
	}
	got := map[string]bool{}
	for _, m := range a.a2PickModels(false) {
		if got[m.Key()] {
			t.Fatalf("%s listed twice", m.Key())
		}
		got[m.Key()] = true
	}
	if !got["o:gpt-4o-mini"] || !got["local:qwen3"] || got["cc:claude-code"] || len(got) != 2 {
		t.Fatalf("listed %v", got)
	}
}

func runA2PickLoad(t *testing.T, handler http.HandlerFunc) *App {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	done := make(chan struct{}, 1)
	a := New()
	t.Cleanup(a.Close)
	a.client = api.NewClient(srv.URL)
	a.post = func(fn func()) {
		fn()
		if a.a2PickSt().loaded {
			select {
			case done <- struct{}{}:
			default:
			}
		}
	}
	a.a2PickLoad()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a2PickLoad timed out")
	}
	return a
}

// The tool and vision pickers only list models enabled on each provider
// (p.Models, not every cached availableModel), keep manually enabled ids,
// skip image-output models, and never offer ACP providers (#870).
func TestA2PickFiltersDisabledAndACPProviders(t *testing.T) {
	emptyFetched := false
	a := runA2PickLoad(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/providers":
			w.Write([]byte(`[
				{
					"id": "custom-1",
					"name": "Custom",
					"type": "custom",
					"baseURL": "http://127.0.0.1:9/v1",
					"enabled": true,
					"models": ["m-enabled", "m-no-vision", "m-manual", "m-image"],
					"availableModels": [{"id":"m-enabled"},{"id":"m-disabled-cached"}]
				},
				{
					"id": "custom-fallback",
					"name": "Fallback",
					"type": "custom",
					"baseURL": "http://127.0.0.1:9/v1",
					"enabled": true,
					"models": ["fb-enabled"],
					"availableModels": [{"id":"fb-enabled","name":"FB Enabled"},{"id":"fb-disabled","name":"FB Disabled"}]
				},
				{
					"id": "custom-empty",
					"name": "Empty",
					"type": "custom",
					"baseURL": "http://127.0.0.1:9/v1",
					"enabled": true,
					"models": [],
					"availableModels": [{"id":"should-not-appear"}]
				},
				{
					"id": "antigravity-acp",
					"name": "Antigravity CLI (ACP)",
					"type": "acp",
					"enabled": true,
					"models": ["claude-sonnet-5-5"],
					"availableModels": [{"id":"claude-sonnet-5-5"}]
				},
				{
					"id": "claude-acp",
					"name": "Claude Code (ACP)",
					"type": "acp",
					"apiKey": "sk-acp",
					"enabled": true,
					"models": ["opus"],
					"availableModels": [{"id":"opus"}]
				}
			]`))
		case "/api/providers/custom-1/models":
			w.Write([]byte(`{"models":[
				{"id":"m-enabled","name":"Enabled","capabilities":{"vision":true}},
				{"id":"m-no-vision","name":"No Vision","capabilities":{"vision":false}},
				{"id":"m-disabled-1","name":"Disabled 1","capabilities":{"vision":true}},
				{"id":"m-disabled-2","name":"Disabled 2"},
				{"id":"m-image","name":"Image","capabilities":{"imageOutput":true}}
			]}`))
		case "/api/providers/custom-fallback/models":
			http.Error(w, "boom", http.StatusInternalServerError)
		case "/api/providers/custom-empty/models":
			emptyFetched = true
			w.Write([]byte(`{"models":[{"id":"should-not-appear"}]}`))
		default:
			http.NotFound(w, r)
		}
	})
	a.models = []api.Model{
		{ProviderID: "custom-1", ProviderType: "custom", ID: "m-enabled"},
		{ProviderID: "antigravity-acp", ProviderType: "acp", ID: "claude-sonnet-5-5"},
	}

	if emptyFetched {
		t.Error("fetched /models for a provider with no enabled models")
	}

	gotTool := map[string]bool{}
	for _, m := range a.a2PickModels(false) {
		gotTool[m.Key()] = true
	}
	wantTool := map[string]bool{
		"custom-1:m-enabled":         true,
		"custom-1:m-no-vision":       true,
		"custom-1:m-manual":          true,
		"custom-fallback:fb-enabled": true,
	}
	if len(gotTool) != len(wantTool) {
		t.Fatalf("tool picker listed %v, want %v", gotTool, wantTool)
	}
	for k := range wantTool {
		if !gotTool[k] {
			t.Fatalf("tool picker missing %s; got %v", k, gotTool)
		}
	}

	gotVision := map[string]bool{}
	for _, m := range a.a2PickModels(true) {
		gotVision[m.Key()] = true
	}
	if gotVision["custom-1:m-no-vision"] || !gotVision["custom-1:m-enabled"] || !gotVision["custom-fallback:fb-enabled"] || gotVision["custom-1:m-disabled-1"] {
		t.Fatalf("vision picker listed %v", gotVision)
	}
}

// When only keyless ACP agents are enabled (e.g. Antigravity CLI), the tool
// picker still marks acpOnly instead of claiming no providers are configured.
func TestA2PickACPOnlyKeyless(t *testing.T) {
	a := runA2PickLoad(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/providers" {
			w.Write([]byte(`[{"id":"antigravity-acp","name":"Antigravity CLI (ACP)","type":"acp","enabled":true,"models":["claude-sonnet-5-5"]}]`))
			return
		}
		http.NotFound(w, r)
	})
	a.models = []api.Model{{ProviderID: "antigravity-acp", ProviderType: "acp", ID: "claude-sonnet-5-5"}}
	st := a.a2PickSt()
	if !st.ready || !st.acpOnly {
		t.Fatalf("state ready=%v acpOnly=%v, want true/true", st.ready, st.acpOnly)
	}
	if got := a.a2PickModels(false); len(got) != 0 {
		t.Fatalf("listed ACP models: %v", got)
	}
}
