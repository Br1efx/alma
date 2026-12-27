package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestCallToolModelMeta(t *testing.T) {
	const cfg = `{"mcpServers": {
  "optin": {"command": $EXE, "sendModelMetadata": true, "env": {"MCP_TEST_SERVER": "ok"}},
  "defaultOff": {"command": $EXE, "env": {"MCP_TEST_SERVER": "ok"}},
  "explicitOff": {"command": $EXE, "sendModelMetadata": false, "env": {"MCP_TEST_SERVER": "ok"}}
}}`
	m, _, _ := newTestManager(t, cfg)
	ctx := context.Background()
	m.Initialize(ctx)

	parseEchoParams := func(t *testing.T, res any) map[string]any {
		t.Helper()
		obj, ok := jsonx.AsObject(res)
		if !ok {
			t.Fatalf("unexpected result type: %T", res)
		}
		content, ok := obj.Val("content").([]any)
		if !ok || len(content) == 0 {
			t.Fatalf("missing content: %s", jsonx.MarshalString(res))
		}
		first, _ := jsonx.AsObject(content[0])
		txt, _ := first.Val("text").(string)
		var out map[string]any
		if err := json.Unmarshal([]byte(txt), &out); err != nil {
			t.Fatalf("unmarshal echoed params %q: %v", txt, err)
		}
		return out
	}

	args := jsonx.NewObject()
	args.Set("action", "review")

	// 1. Opt-in server with known model attaches params._meta["alma.now/model"]
	//    and keeps tool name and arguments unchanged.
	modelA := CallModel{ModelID: "example-v2", ModelName: "Example v2"}
	res, err := m.CallTool(WithCallModel(ctx, modelA), "optin", "echo_params", args, true)
	if err != nil {
		t.Fatalf("optin CallTool: %v", err)
	}
	got := parseEchoParams(t, res)
	if got["name"] != "echo_params" {
		t.Fatalf("name = %v", got["name"])
	}
	gotArgs, _ := got["arguments"].(map[string]any)
	if len(gotArgs) != 1 || gotArgs["action"] != "review" {
		t.Fatalf("arguments modified: %v", gotArgs)
	}
	meta, _ := got["_meta"].(map[string]any)
	modelMeta, _ := meta[CallModelMetaKey].(map[string]any)
	if len(modelMeta) != 2 || modelMeta["modelId"] != "example-v2" || modelMeta["modelName"] != "Example v2" {
		t.Fatalf("unexpected _meta: %v", meta)
	}

	// 2. Default-off and explicit-false servers omit _meta.
	for _, srv := range []string{"defaultOff", "explicitOff"} {
		res, err := m.CallTool(WithCallModel(ctx, modelA), srv, "echo_params", args, true)
		if err != nil {
			t.Fatalf("%s CallTool: %v", srv, err)
		}
		got := parseEchoParams(t, res)
		if _, has := got["_meta"]; has {
			t.Fatalf("%s unexpectedly received _meta: %v", srv, got["_meta"])
		}
	}

	// 3. Unknown model omits the model entry (and omits _meta when nothing else is in _meta).
	res, err = m.CallTool(ctx, "optin", "echo_params", args, true)
	if err != nil {
		t.Fatalf("unknown model CallTool: %v", err)
	}
	got = parseEchoParams(t, res)
	if _, has := got["_meta"]; has {
		t.Fatalf("unknown model should omit _meta, got: %v", got["_meta"])
	}

	// 4. Existing _meta is preserved intact without mutating caller's map.
	existing := jsonx.NewObject()
	existing.Set("progressToken", "tok-1")
	existing.Set("vendor.example/trace", "abc")
	res, err = m.CallTool(WithCallMeta(WithCallModel(ctx, modelA), existing), "optin", "echo_params", args, true)
	if err != nil {
		t.Fatalf("existing meta CallTool: %v", err)
	}
	got = parseEchoParams(t, res)
	meta, _ = got["_meta"].(map[string]any)
	if meta["progressToken"] != "tok-1" || meta["vendor.example/trace"] != "abc" {
		t.Fatalf("existing _meta keys lost: %v", meta)
	}
	if _, ok := meta[CallModelMetaKey].(map[string]any); !ok {
		t.Fatalf("missing %s alongside existing _meta: %v", CallModelMetaKey, meta)
	}
	if existing.Has(CallModelMetaKey) {
		t.Fatalf("caller existing _meta object was mutated")
	}

	// When disabled, existing _meta is still preserved without model entry.
	res, err = m.CallTool(WithCallMeta(WithCallModel(ctx, modelA), existing), "defaultOff", "echo_params", args, true)
	if err != nil {
		t.Fatalf("defaultOff existing meta CallTool: %v", err)
	}
	got = parseEchoParams(t, res)
	meta, _ = got["_meta"].(map[string]any)
	if meta["progressToken"] != "tok-1" || meta["vendor.example/trace"] != "abc" {
		t.Fatalf("defaultOff lost existing _meta: %v", meta)
	}
	if _, has := meta[CallModelMetaKey]; has {
		t.Fatalf("defaultOff should not attach %s: %v", CallModelMetaKey, meta)
	}

	// 5. Concurrent calls + delayed approval: Chat A (Model A) waits for approval
	//    while Chat B (Model B) calls the same shared server; Chat A still sends Model A.
	approve := make(chan struct{})
	chatBStarted := make(chan struct{})
	var wg sync.WaitGroup
	var resA, resB any
	var errA, errB error

	wg.Add(2)
	go func() {
		defer wg.Done()
		ctxA := WithCallModel(ctx, CallModel{ModelID: "model-a", ModelName: "Model A"})
		<-approve
		resA, errA = m.CallTool(ctxA, "optin", "echo_params", args, true)
	}()
	go func() {
		defer wg.Done()
		ctxB := WithCallModel(ctx, CallModel{ModelID: "model-b", ModelName: "Model B"})
		close(chatBStarted)
		resB, errB = m.CallTool(ctxB, "optin", "echo_params", args, true)
		close(approve)
	}()
	<-chatBStarted
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("concurrent errors: A=%v B=%v", errA, errB)
	}
	gotA := parseEchoParams(t, resA)["_meta"].(map[string]any)[CallModelMetaKey].(map[string]any)
	gotB := parseEchoParams(t, resB)["_meta"].(map[string]any)[CallModelMetaKey].(map[string]any)
	if gotA["modelId"] != "model-a" || gotA["modelName"] != "Model A" {
		t.Fatalf("delayed Chat A got wrong model: %v", gotA)
	}
	if gotB["modelId"] != "model-b" || gotB["modelName"] != "Model B" {
		t.Fatalf("concurrent Chat B got wrong model: %v", gotB)
	}

	// 6. Bridge callTool forwards model and _meta to Manager.CallTool.
	bridgeBody := `{"op":"callTool","serverName":"optin","toolName":"echo_params","args":{"action":"bridge"},"model":{"modelId":"bridge-v1","modelName":"Bridge v1"},"_meta":{"progressToken":"p-9"}}`
	req := httptest.NewRequest(http.MethodPost, BridgePath, bytes.NewBufferString(bridgeBody))
	rec := httptest.NewRecorder()
	m.ServeBridge(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bridge status = %d: %s", rec.Code, rec.Body.String())
	}
	v, err := jsonx.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("parse bridge resp: %v", err)
	}
	respObj, _ := jsonx.AsObject(v)
	gotBridge := parseEchoParams(t, respObj.Val("result"))
	bridgeMeta, _ := gotBridge["_meta"].(map[string]any)
	bridgeModel, _ := bridgeMeta[CallModelMetaKey].(map[string]any)
	if bridgeMeta["progressToken"] != "p-9" || bridgeModel["modelId"] != "bridge-v1" || bridgeModel["modelName"] != "Bridge v1" {
		t.Fatalf("bridge _meta = %v", bridgeMeta)
	}
}
