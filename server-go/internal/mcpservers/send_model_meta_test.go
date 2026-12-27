package mcpservers

import (
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestSendModelMetadataConfigCRUD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	reg := router.New("")
	Register(reg, &Service{Manager: &mcpclient.Manager{ConfigPath: path}})

	readServer := func(name string) *jsonx.Object {
		t.Helper()
		cfg, err := mcpclient.ReadConfig(path)
		if err != nil {
			t.Fatalf("ReadConfig: %v", err)
		}
		servers, _ := jsonx.AsObject(cfg.Val("mcpServers"))
		sv, _ := jsonx.AsObject(servers.Val(name))
		return sv
	}

	// Default off omits sendModelMetadata from mcp.json.
	routetest.Want(t, reg, "POST", "/api/mcp-servers", `{"name":"plain","config":{"command":"echo"}}`, 201)
	if sv := readServer("plain"); sv.Has("sendModelMetadata") {
		t.Fatalf("default server should omit sendModelMetadata: %s", jsonx.MarshalString(sv))
	}

	// Opt-in on create persists sendModelMetadata: true.
	routetest.Want(t, reg, "POST", "/api/mcp-servers", `{"name":"optin","config":{"command":"echo","sendModelMetadata":true}}`, 201)
	if sv := readServer("optin"); sv.Val("sendModelMetadata") != true {
		t.Fatalf("optin server missing sendModelMetadata=true: %s", jsonx.MarshalString(sv))
	}

	// Partial update omitting sendModelMetadata preserves existing true.
	routetest.Want(t, reg, "PUT", "/api/mcp-servers/optin", `{"config":{"command":"echo","args":["--v"]}}`, 200)
	if sv := readServer("optin"); sv.Val("sendModelMetadata") != true {
		t.Fatalf("partial update dropped sendModelMetadata: %s", jsonx.MarshalString(sv))
	}

	// Explicit false disables and omits sendModelMetadata.
	routetest.Want(t, reg, "PUT", "/api/mcp-servers/optin", `{"config":{"command":"echo","sendModelMetadata":false}}`, 200)
	if sv := readServer("optin"); sv.Has("sendModelMetadata") {
		t.Fatalf("explicit false should omit sendModelMetadata: %s", jsonx.MarshalString(sv))
	}

	// Remote server supports sendModelMetadata too.
	routetest.Want(t, reg, "POST", "/api/mcp-servers", `{"name":"rem","config":{"url":"https://example.invalid/mcp","sendModelMetadata":true}}`, 201)
	if sv := readServer("rem"); sv.Val("sendModelMetadata") != true {
		t.Fatalf("remote server missing sendModelMetadata=true: %s", jsonx.MarshalString(sv))
	}
	routetest.Want(t, reg, "PUT", "/api/mcp-servers/rem", `{"config":{"url":"https://example.invalid/mcp","sendModelMetadata":false}}`, 200)
	if sv := readServer("rem"); sv.Has("sendModelMetadata") {
		t.Fatalf("remote false should omit sendModelMetadata: %s", jsonx.MarshalString(sv))
	}
}
