package acproutes

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// The fixture of electron/agy-usage.test.ts.
const usageOut = "Gemini Models\tWeekly Limit Remaining\t95%\t2026-12-08T08:24:50Z\n" +
	"Gemini Models\tFive Hour Limit Remaining\t100%\t2026-12-05T14:40:07Z\r\n" +
	"Claude and GPT models\tWeekly Limit Remaining\t100%\t1970-01-01T00:00:00Z\n" +
	"Claude and GPT models\tFive Hour Limit Remaining\t12.5%\t1970-01-01T00:00:00Z\n" +
	"\nsome warning line\n"

const usageJSON = `[{"group":"Gemini Models","window":"weekly","remaining":95,"resetsAt":"2026-12-08T08:24:50.000Z"},` +
	`{"group":"Gemini Models","window":"fiveHour","remaining":100,"resetsAt":"2026-12-05T14:40:07.000Z"},` +
	`{"group":"Claude and GPT models","window":"weekly","remaining":100},` +
	`{"group":"Claude and GPT models","window":"fiveHour","remaining":12.5}]`

func objects(rows []Window) []any {
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = r.Object()
	}
	return out
}

func TestG186ParseAgyUsage(t *testing.T) {
	rows, ok := ParseAgyUsage(usageOut)
	if !ok || jsonx.MarshalString(objects(rows)) != usageJSON {
		t.Fatalf("rows = %s", jsonx.MarshalString(objects(rows)))
	}
	if rows, ok := ParseAgyUsage("Error: not signed in\n"); !ok || len(rows) != 0 {
		t.Fatalf("no rows: %v", rows)
	}
	// Clamped, another label kept, a date-only reset read as UTC midnight.
	rows, _ = ParseAgyUsage("G\tMonthly\t150 %\t2026-12-01\nG\t5h\t-\n")
	if got := jsonx.MarshalString(objects(rows)); got != `[{"group":"G","window":"Monthly","remaining":100,"resetsAt":"2026-12-01T00:00:00.000Z"}]` {
		t.Fatal(got)
	}
	// A reset in a form Go does not read is Node's.
	if _, ok := ParseAgyUsage("G\tWeekly\t5%\tDec 8, 2026\n"); ok {
		t.Fatal("read an unknown time")
	}
}

func TestG186WithEnv(t *testing.T) {
	got := withEnv([]string{"A=1", "Path=x", "PATH=y"}, "PATH", "z", true)
	if !reflect.DeepEqual(got, []string{"A=1", "PATH=z"}) {
		t.Fatal(got)
	}
	got = withEnv([]string{"Path=x", "PATH=y"}, "PATH", "z", false)
	if !reflect.DeepEqual(got, []string{"Path=x", "PATH=z"}) {
		t.Fatal(got)
	}
}

func TestG186AgyUsageRoute(t *testing.T) {
	dir := t.TempDir()
	agy := filepath.Join(dir, "agy")
	if err := os.WriteFile(agy, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AGY_BIN": agy, "PATH": dir}
	var gotBin string
	var gotArgs, gotEnv []string
	stdout, stderr, runErr := usageOut, "", error(nil)
	s := &Service{
		Host: acpsession.Host{GOOS: runtime.GOOS, Home: dir, Getenv: func(k string) string { return env[k] },
			Environ: func() []string { return []string{"KEEP=1", "PATH=" + dir} }},
		Run: func(_ context.Context, bin string, args, e []string) (string, string, error) {
			gotBin, gotArgs, gotEnv = bin, args, e
			return stdout, stderr, runErr
		},
	}
	r := router.New("")
	s.Register(r)
	get := func(status int) string {
		t.Helper()
		return jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/acp/agy-usage", "", status))
	}
	if got := get(200); got != `{"windows":`+usageJSON+`}` {
		t.Fatal(got)
	}
	if gotBin != agy || !reflect.DeepEqual(gotArgs, []string{"usage"}) || gotEnv[0] != "KEEP=1" || !strings.HasPrefix(gotEnv[len(gotEnv)-2], "PATH=") ||
		gotEnv[len(gotEnv)-1] != "AGY_CLI_DISABLE_AUTO_UPDATE=true" {
		t.Fatalf("ran %s %v %v", gotBin, gotArgs, gotEnv)
	}

	// Rows win over a failed exit; otherwise stderr's last line, then
	// execFile's message.
	runErr = &exec.ExitError{}
	if got := get(200); !strings.Contains(got, "Gemini Models") {
		t.Fatal(got)
	}
	stdout, stderr = "", "warn\nError: not signed in\n"
	if got := get(500); got != `{"error":"Error: not signed in"}` {
		t.Fatal(got)
	}
	stderr = ""
	if got := get(500); got != jsonx.MarshalString(map[string]any{"error": "Command failed: " + agy + " usage\n"}) {
		t.Fatal(got)
	}
	runErr = nil
	if got := get(500); got != `{"error":"no quota in agy usage"}` {
		t.Fatal(got)
	}
	stdout = "G\tWeekly\t5%\tDec 8, 2026\n"
	if _, err := routetest.Do(t, r, http.MethodGet, "/api/acp/agy-usage", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("unknown time: %v", err)
	}

	// No agy anywhere (the fixed extra PATH dirs are this machine's).
	for _, d := range []string{"/usr/local/bin", "/opt/homebrew/bin", "/opt/homebrew/sbin"} {
		if _, err := os.Stat(filepath.Join(d, "agy")); err == nil {
			t.Skip("agy is installed on this machine")
		}
	}
	env = map[string]string{}
	s.Host.Home = filepath.Join(dir, "nohome")
	s.Host.Environ = func() []string { return []string{"PATH=" + filepath.Join(dir, "none")} }
	if got := get(500); got != `{"error":"agy is not installed"}` {
		t.Fatal(got)
	}
}

func envLookup(env []string, key string) (string, bool) {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

func TestAgyUsageByProviderID(t *testing.T) {
	dir := t.TempDir()
	defaultAgy := filepath.Join(dir, "agy")
	customAgy := filepath.Join(dir, "custom", "agy")
	if err := os.MkdirAll(filepath.Dir(customAgy), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{defaultAgy, customAgy} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	schema := `CREATE TABLE providers (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL,
		models TEXT NOT NULL, available_models TEXT NOT NULL, api_key TEXT NOT NULL,
		base_url TEXT, api_version TEXT, is_response_api INTEGER, use_max_completion_tokens INTEGER,
		custom_headers TEXT, image_generation_mode TEXT, api_format TEXT,
		acp_command TEXT, acp_args TEXT, acp_env TEXT, acp_mcp_server_ids TEXT,
		acp_auth_method_id TEXT, acp_api_provider_id TEXT, acp_model_mapping TEXT,
		copilot_account_id TEXT, icon TEXT, key_routes TEXT,
		enabled INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
	);`
	db := routetest.DB(t, schema)
	for _, q := range []string{
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_args, acp_env, enabled, created_at, updated_at)
		 VALUES ('agy-default', 'Default Agy', 'acp', '[]', '[]', '', 'agy', '["acp"]', NULL, 1, 't1', 't1')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_args, acp_env, enabled, created_at, updated_at)
		 VALUES ('agy-a', 'Account A', 'acp', '[]', '[]', '', 'agy', '["acp","--gemini-dir","/srv/acc1/.gemini"]', '{"DBUS_SESSION_BUS_ADDRESS":"unix:path=/run/user/1000/bus-a","XDG_RUNTIME_DIR":"/run/user/1000/acc1"}', 1, 't2', 't2')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_args, acp_env, enabled, created_at, updated_at)
		 VALUES ('agy-b', 'Account B', 'acp', '[]', '[]', '', '` + strings.ReplaceAll(customAgy, "'", "''") + `', '["acp","--gemini-dir=~/.gemini-b","--app-data-dir","/srv/acc2/cli","--","--gemini-dir","/ignored"]', '{"HOME":"/srv/acc2","DBUS_SESSION_BUS_ADDRESS":"unix:path=/run/user/1000/bus-b","XDG_RUNTIME_DIR":"/run/user/1000/acc2","ANTIGRAVITY_GEMINI_DIR":"/overridden-by-flag"}', 1, 't3', 't3')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_args, acp_env, enabled, created_at, updated_at)
		 VALUES ('agy-disabled', 'Disabled Agy', 'acp', '[]', '[]', '', 'agy', '["acp","--gemini-dir","/srv/disabled/.gemini"]', NULL, 0, 't4', 't4')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, enabled, created_at, updated_at)
		 VALUES ('cc', 'Claude Code', 'acp', '[]', '[]', '', 'claude-code-acp', 1, 't5', 't5')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, enabled, created_at, updated_at)
		 VALUES ('openai', 'OpenAI', 'openai', '[]', '[]', 'sk-x', 1, 't6', 't6')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	var lastBin string
	var lastArgs, lastEnv []string
	s := &Service{
		DB: func() *sql.DB { return db },
		Host: acpsession.Host{
			GOOS: runtime.GOOS, Home: dir,
			Getenv:  func(k string) string { return map[string]string{"AGY_BIN": defaultAgy, "PATH": dir}[k] },
			Environ: func() []string { return []string{"KEEP=1", "PATH=" + dir} },
		},
		Run: func(_ context.Context, bin string, args, env []string) (string, string, error) {
			lastBin, lastArgs, lastEnv = bin, args, env
			gdir, _ := envLookup(env, "ANTIGRAVITY_GEMINI_DIR")
			switch {
			case gdir == "/srv/acc1/.gemini":
				return "Gemini Models\tFive Hour Limit Remaining\t0%\t2026-12-05T14:40:07Z\n", "", nil
			case strings.HasSuffix(filepath.ToSlash(gdir), "/srv/acc2/.gemini-b"):
				return "Gemini Models\tFive Hour Limit Remaining\t88%\t2026-12-05T16:00:00Z\n", "", nil
			default:
				return "Gemini Models\tFive Hour Limit Remaining\t50%\t2026-12-05T15:00:00Z\n", "", nil
			}
		},
	}
	r := router.New("")
	s.Register(r)

	// Default (no providerId) keeps default behavior with no isolation env.
	got := jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/acp/agy-usage", "", 200))
	if !strings.Contains(got, `"remaining":50`) || lastBin != defaultAgy || !reflect.DeepEqual(lastArgs, []string{"usage"}) {
		t.Fatalf("default: got=%s bin=%s args=%v", got, lastBin, lastArgs)
	}
	if _, has := envLookup(lastEnv, "ANTIGRAVITY_GEMINI_DIR"); has {
		t.Fatalf("default should not set ANTIGRAVITY_GEMINI_DIR: %v", lastEnv)
	}

	// Provider A: --gemini-dir + DBUS/XDG env isolation -> 0% exhausted quota.
	got = jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/acp/agy-usage?providerId=agy-a", "", 200))
	if !strings.Contains(got, `"remaining":0`) || lastBin != defaultAgy || !reflect.DeepEqual(lastArgs, []string{"usage"}) {
		t.Fatalf("agy-a: got=%s bin=%s args=%v", got, lastBin, lastArgs)
	}
	for k, want := range map[string]string{
		"ANTIGRAVITY_GEMINI_DIR":      "/srv/acc1/.gemini",
		"DBUS_SESSION_BUS_ADDRESS":    "unix:path=/run/user/1000/bus-a",
		"XDG_RUNTIME_DIR":             "/run/user/1000/acc1",
		"AGY_CLI_DISABLE_AUTO_UPDATE": "true",
	} {
		if v, _ := envLookup(lastEnv, k); v != want {
			t.Fatalf("agy-a env[%s] = %q, want %q", k, v, want)
		}
	}

	// Provider B: --gemini-dir=~/... (expanded with HOME), --app-data-dir, explicit acp_command binary, -- stops flag parsing.
	got = jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/acp/agy-usage?providerId=agy-b", "", 200))
	if !strings.Contains(got, `"remaining":88`) || lastBin != customAgy || !reflect.DeepEqual(lastArgs, []string{"usage"}) {
		t.Fatalf("agy-b: got=%s bin=%s args=%v", got, lastBin, lastArgs)
	}
	if v, _ := envLookup(lastEnv, "ANTIGRAVITY_GEMINI_DIR"); filepath.ToSlash(v) != "/srv/acc2/.gemini-b" {
		t.Fatalf("agy-b ANTIGRAVITY_GEMINI_DIR = %q", v)
	}
	if v, _ := envLookup(lastEnv, "ANTIGRAVITY_APP_DATA_DIR"); v != "/srv/acc2/cli" {
		t.Fatalf("agy-b ANTIGRAVITY_APP_DATA_DIR = %q", v)
	}
	if v, _ := envLookup(lastEnv, "DBUS_SESSION_BUS_ADDRESS"); v != "unix:path=/run/user/1000/bus-b" {
		t.Fatalf("agy-b DBUS = %q", v)
	}

	// Unknown providerId -> 404.
	if errObj := jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/acp/agy-usage?providerId=missing", "", 404)); errObj != `{"error":"Provider not found"}` {
		t.Fatalf("unknown provider: %s", errObj)
	}
	// Non-ACP provider -> 400.
	if errObj := jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/acp/agy-usage?providerId=openai", "", 400)); errObj != `{"error":"Provider is not an ACP provider"}` {
		t.Fatalf("non-acp provider: %s", errObj)
	}
	// Non-agy ACP provider -> 400.
	if errObj := jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/acp/agy-usage?providerId=cc", "", 400)); errObj != `{"error":"Provider is not an Antigravity ACP provider"}` {
		t.Fatalf("non-agy provider: %s", errObj)
	}

	// ListIsolatedAgyProviders returns only enabled isolated Antigravity providers.
	isolated := s.ListIsolatedAgyProviders(context.Background())
	if len(isolated) != 2 {
		t.Fatalf("isolated = %+v, want 2", isolated)
	}
	byID := map[string]AgyProvider{}
	for _, p := range isolated {
		byID[p.ID] = p
	}
	if p, ok := byID["agy-a"]; !ok || p.Name != "Account A" || filepath.ToSlash(p.DataDir) != "/srv/acc1/.gemini/antigravity-cli" {
		t.Fatalf("isolated agy-a = %+v", p)
	}
	if p, ok := byID["agy-b"]; !ok || p.Name != "Account B" || filepath.ToSlash(p.DataDir) != "/srv/acc2/cli" {
		t.Fatalf("isolated agy-b = %+v", p)
	}
}
