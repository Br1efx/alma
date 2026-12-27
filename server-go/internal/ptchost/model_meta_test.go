package ptchost

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestForwardCarriesModelContext(t *testing.T) {
	var seenHeader string
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader = r.Header.Get(ContextHeader)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"ok"}`))
	}))
	defer node.Close()

	h := New(func() string { return strings.TrimPrefix(node.URL, "http://") }, "sec", http.DefaultTransport)
	id, tok := h.Open(Context{
		ThreadID:         "chat-a",
		MessageID:        "msg-a",
		Source:           "ptc-sandbox",
		ParentToolCallID: "call-1",
		TurnID:           "turn-a",
		Model:            "prov:model-a",
		ModelID:          "model-a",
		ModelName:        "Model A",
	})
	reg := router.New("")
	h.Register(reg)

	body := `{"name":"srv__record_action","args":{"action":"review"},"session":"` + id + `","token":"` + tok + `"}`
	w, err := routetest.Do(t, reg, "POST", "/api/tools/invoke", body)
	if err != nil || w.Code != 200 {
		t.Fatalf("invoke failed: code=%d err=%v body=%s", w.Code, err, w.Body.String())
	}
	raw, err := base64.StdEncoding.DecodeString(seenHeader)
	if err != nil {
		t.Fatalf("decode %s: %v", ContextHeader, err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal context header: %v", err)
	}
	if got["model"] != "prov:model-a" || got["modelId"] != "model-a" || got["modelName"] != "Model A" {
		t.Fatalf("forwarded context missing model fields: %v", got)
	}
}
