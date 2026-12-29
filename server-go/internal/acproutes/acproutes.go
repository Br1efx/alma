// Package acproutes serves the ACP agents' own routes of server.ts in Go:
// GET /api/acp/agy-usage (agy-usage.ts, G186), the Antigravity quota shown
// under an agy provider in Settings → Providers, and GET
// /api/acp/subagents/:toolUseId (acp-subagent-transcript.ts, G187).
package acproutes

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the routes' kill-switch name.
const Group = "acp-routes"

// Service serves the group.
type Service struct {
	Host acpsession.Host
	// DB lets /api/acp/agy-usage?providerId=... look up an ACP provider's
	// acp_command / acp_args / acp_env isolation (GitHub: #1252).
	DB func() *sql.DB
	// Run runs a command and gives its output (exec; a test sets it).
	Run func(ctx context.Context, bin string, args, env []string) (stdout, stderr string, err error)
	// Timeout is readAgyUsage's 20s.
	Timeout time.Duration
	// Runs is readSubagentRun's state (G187); Now is Date.now() (a test
	// sets it).
	Runs SubagentRuns
	Now  func() time.Time
}

func (s *Service) now() float64 {
	t := time.Now()
	if s.Now != nil {
		t = s.Now()
	}
	return float64(t.UnixNano()) / 1e6
}

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/acp/agy-usage", Group, false, s.agyUsage)
	r.Handle(http.MethodGet, "/api/acp/subagents/:toolUseId", Group, false, s.subagentRun) // G187
}

// Window is an AgyUsageWindow.
type Window struct {
	Group     string
	Window    string
	Remaining float64
	ResetsAt  string // "" when agy has none
}

// Object is the window as JSON.
func (w Window) Object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("group", w.Group)
	o.Set("window", w.Window)
	o.Set("remaining", w.Remaining)
	if w.ResetsAt != "" {
		o.Set("resetsAt", w.ResetsAt)
	}
	return o
}

var (
	pctRe      = lazyre.New(`^(\d+(?:\.\d+)?)\s*%$`)
	fiveHourRe = lazyre.New(`(?i)five\s*hour|5\s*h`)
	weekRe     = lazyre.New(`(?i)week`)
)

// resetTime is Date.parse of the reset column for the forms agy prints (an
// ISO time with a zone, or a date); ok=false for one Go does not read as
// Node would.
func resetTime(s string) (t time.Time, ok bool) {
	if s == "" {
		return time.Time{}, true
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ParseAgyUsage is parseAgyUsage: one window per tab-separated row with a
// percentage; ok=false when a reset time is in a form Go does not read.
func ParseAgyUsage(out string) (rows []Window, ok bool) {
	rows = []Window{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		raw := strings.Split(line, "\t")
		cols := make([]string, len(raw))
		for i, c := range raw {
			cols[i] = jsonx.TrimJS(c)
		}
		if len(cols) < 3 {
			continue
		}
		m := pctRe.FindStringSubmatch(cols[2])
		if m == nil || cols[0] == "" {
			continue
		}
		label := cols[1]
		win := label
		if fiveHourRe.MatchString(label) {
			win = "fiveHour"
		} else if weekRe.MatchString(label) {
			win = "weekly"
		}
		pct, _ := strconv.ParseFloat(m[1], 64)
		row := Window{Group: cols[0], Window: win, Remaining: math.Max(0, math.Min(100, pct))}
		if len(cols) > 3 {
			t, good := resetTime(cols[3])
			if !good {
				return nil, false
			}
			if !t.IsZero() && t.UnixMilli() > 0 {
				row.ResetsAt = t.UTC().Format("2006-01-02T15:04:05.000Z")
			}
		}
		rows = append(rows, row)
	}
	return rows, true
}

// withEnv is {...process.env, [key]: value}.
func withEnv(environ []string, key, value string, win bool) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name == key || (win && strings.EqualFold(name, key)) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

func runCommand(ctx context.Context, bin string, args, env []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// agyNoUpdateEnv keeps `agy usage` from starting agy's background
// updater. When its last check is over 15 minutes old, agy spawns the
// updater, which opens a console window of its own on Windows (no flag
// of ours hides it), so opening an Antigravity provider in Settings
// flashed a window (X: @Xezn_w). Chat sessions (`agy acp`) still update.
const agyNoUpdateEnv = "AGY_CLI_DISABLE_AUTO_UPDATE"

type deferErr struct{}

func (deferErr) Error() string { return "left to Node" }

var (
	// ErrProviderNotFound is returned when providerId does not match a row.
	ErrProviderNotFound = errors.New("Provider not found")
	// ErrNotACPProvider is returned when providerId is not an ACP provider.
	ErrNotACPProvider = errors.New("Provider is not an ACP provider")
	// ErrNotAgyProvider is returned when providerId is not an Antigravity ACP provider.
	ErrNotAgyProvider = errors.New("Provider is not an Antigravity ACP provider")
)

// AgyUsageOptions scopes `agy usage` to a specific ACP provider's command,
// args (e.g. --gemini-dir, --app-data-dir) and env (e.g. DBUS_SESSION_BUS_ADDRESS,
// XDG_RUNTIME_DIR, HOME).
type AgyUsageOptions struct {
	Command string
	Args    []string
	Env     map[string]string
}

// AgyProvider describes an enabled isolated Antigravity ACP provider.
type AgyProvider struct {
	ID      string
	Name    string
	DataDir string
}

func isAgyCommand(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(command, `\`, "/")))
	for _, ext := range []string{".cmd", ".exe", ".ps1"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base == "agy" || base == "agy-acp"
}

func isExplicitAgyBin(command string) bool {
	command = strings.TrimSpace(command)
	if !strings.ContainsAny(command, `\/`) {
		return false
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(command, `\`, "/")))
	for _, ext := range []string{".cmd", ".exe", ".ps1"} {
		base = strings.TrimSuffix(base, ext)
	}
	if base != "agy" {
		return false
	}
	_, err := os.Stat(command)
	return err == nil
}

func expandHome(p, home string) string {
	if p == "" || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

// agyArgFlags extracts Antigravity directory isolation flags configured on
// `agy acp` (which `agy usage` reads via ANTIGRAVITY_GEMINI_DIR /
// ANTIGRAVITY_APP_DATA_DIR rather than CLI flags).
func agyArgFlags(args []string) (geminiDir, appDataDir string) {
	match := func(arg string, names ...string) (val string, needNext, ok bool) {
		for _, n := range names {
			if arg == n {
				return "", true, true
			}
			if strings.HasPrefix(arg, n+"=") {
				return arg[len(n)+1:], false, true
			}
		}
		return "", false, false
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if v, next, ok := match(a, "--gemini-dir", "--gemini_dir", "-gemini-dir", "-gemini_dir"); ok {
			if next {
				if i+1 < len(args) {
					i++
					v = args[i]
				}
			}
			geminiDir = strings.TrimSpace(v)
			continue
		}
		if v, next, ok := match(a, "--app-data-dir", "--app_data_dir", "-app-data-dir", "-app_data_dir"); ok {
			if next {
				if i+1 < len(args) {
					i++
					v = args[i]
				}
			}
			appDataDir = strings.TrimSpace(v)
		}
	}
	return geminiDir, appDataDir
}

var agyIsolationEnvKeys = map[string]bool{
	"ANTIGRAVITY_GEMINI_DIR":           true,
	"ANTIGRAVITY_APP_DATA_DIR":         true,
	"JETSKI_APP_DATA_DIR":              true,
	"DBUS_SESSION_BUS_ADDRESS":         true,
	"XDG_RUNTIME_DIR":                  true,
	"XDG_CONFIG_HOME":                  true,
	"XDG_DATA_HOME":                    true,
	"HOME":                             true,
	"USERPROFILE":                      true,
	"LOCALAPPDATA":                     true,
	"APPDATA":                          true,
	"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": true,
}

func hasAgyIsolation(args []string, userEnv map[string]string) bool {
	if g, a := agyArgFlags(args); g != "" || a != "" {
		return true
	}
	for k, v := range userEnv {
		if strings.TrimSpace(v) != "" && agyIsolationEnvKeys[strings.ToUpper(k)] {
			return true
		}
	}
	return false
}

func agyDataDir(args []string, userEnv map[string]string, defaultHome string) string {
	effHome := defaultHome
	if h := strings.TrimSpace(userEnv["HOME"]); h != "" {
		effHome = h
	} else if h := strings.TrimSpace(userEnv["USERPROFILE"]); h != "" {
		effHome = h
	}
	g, a := agyArgFlags(args)
	if a != "" {
		return expandHome(a, effHome)
	}
	if v := strings.TrimSpace(userEnv["ANTIGRAVITY_APP_DATA_DIR"]); v != "" {
		return expandHome(v, effHome)
	}
	if v := strings.TrimSpace(userEnv["JETSKI_APP_DATA_DIR"]); v != "" {
		return expandHome(v, effHome)
	}
	if g != "" {
		return filepath.Join(expandHome(g, effHome), "antigravity-cli")
	}
	if v := strings.TrimSpace(userEnv["ANTIGRAVITY_GEMINI_DIR"]); v != "" {
		return filepath.Join(expandHome(v, effHome), "antigravity-cli")
	}
	if h := strings.TrimSpace(userEnv["HOME"]); h != "" {
		return filepath.Join(h, ".gemini", "antigravity-cli")
	}
	if h := strings.TrimSpace(userEnv["USERPROFILE"]); h != "" {
		return filepath.Join(h, ".gemini", "antigravity-cli")
	}
	return ""
}

func strList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func agyOptionsFromProvider(p *jsonx.Object) (AgyUsageOptions, error) {
	if typ, _ := p.Val("type").(string); typ != "acp" {
		return AgyUsageOptions{}, ErrNotACPProvider
	}
	cmd, _ := p.Val("acpCommand").(string)
	if !isAgyCommand(cmd) {
		return AgyUsageOptions{}, ErrNotAgyProvider
	}
	return AgyUsageOptions{
		Command: cmd,
		Args:    strList(p.Val("acpArgs")),
		Env:     acpsession.AcpUserEnv(p.Val("acpEnv")),
	}, nil
}

// ReadAgyUsage is readAgyUsage: `agy usage`'s windows for the default account,
// or why there are none.
func (s *Service) ReadAgyUsage(ctx context.Context) ([]Window, error) {
	return s.ReadAgyUsageWithOptions(ctx, AgyUsageOptions{})
}

// ReadAgyUsageForProvider runs `agy usage` with the isolation configured on
// providerID (acp_command, acp_args, acp_env).
func (s *Service) ReadAgyUsageForProvider(ctx context.Context, providerID string) ([]Window, error) {
	if s.DB == nil {
		return nil, ErrProviderNotFound
	}
	db := s.DB()
	if db == nil {
		return nil, ErrProviderNotFound
	}
	p, err := providers.ByID(ctx, db, providerID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrProviderNotFound
	}
	opts, err := agyOptionsFromProvider(p)
	if err != nil {
		return nil, err
	}
	return s.ReadAgyUsageWithOptions(ctx, opts)
}

// ListIsolatedAgyProviders returns enabled Antigravity ACP providers that
// configure directory or environment isolation.
func (s *Service) ListIsolatedAgyProviders(ctx context.Context) []AgyProvider {
	if s.DB == nil {
		return nil
	}
	db := s.DB()
	if db == nil {
		return nil
	}
	rows, err := providers.All(ctx, db)
	if err != nil {
		return nil
	}
	var out []AgyProvider
	for _, p := range rows {
		if !jsonx.Truthy(p.Val("enabled")) {
			continue
		}
		opts, err := agyOptionsFromProvider(p)
		if err != nil || !hasAgyIsolation(opts.Args, opts.Env) {
			continue
		}
		id, _ := p.Val("id").(string)
		if id == "" {
			continue
		}
		name, _ := p.Val("name").(string)
		if name == "" {
			name = id
		}
		out = append(out, AgyProvider{
			ID:      id,
			Name:    name,
			DataDir: agyDataDir(opts.Args, opts.Env, s.Host.Home),
		})
	}
	return out
}

// ReadAgyUsageWithOptions runs `agy usage` with optional provider isolation.
func (s *Service) ReadAgyUsageWithOptions(ctx context.Context, opts AgyUsageOptions) ([]Window, error) {
	key, pathVal := s.Host.AugmentedAcpPath()
	agyBin := ""
	if s.Host.Getenv != nil {
		agyBin = s.Host.Getenv("AGY_BIN")
	}
	var baseEnv []string
	if s.Host.Environ != nil {
		baseEnv = s.Host.Environ()
	}
	win := s.Host.GOOS == "windows"
	runEnv := withEnv(withEnv(baseEnv, key, pathVal, win), agyNoUpdateEnv, "true", win)
	if len(opts.Env) > 0 {
		keys := make([]string, 0, len(opts.Env))
		for k := range opts.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := opts.Env[k]
			runEnv = withEnv(runEnv, k, v, win)
			if k == "PATH" || (win && strings.EqualFold(k, "PATH")) {
				pathVal = v
			}
			if k == "AGY_BIN" || (win && strings.EqualFold(k, "AGY_BIN")) {
				agyBin = v
			}
		}
	}
	if geminiDir, appDataDir := agyArgFlags(opts.Args); geminiDir != "" || appDataDir != "" {
		effHome := s.Host.Home
		if h := strings.TrimSpace(opts.Env["HOME"]); h != "" {
			effHome = h
		} else if h := strings.TrimSpace(opts.Env["USERPROFILE"]); h != "" {
			effHome = h
		}
		if geminiDir != "" {
			runEnv = withEnv(runEnv, "ANTIGRAVITY_GEMINI_DIR", expandHome(geminiDir, effHome), win)
		}
		if appDataDir != "" {
			runEnv = withEnv(runEnv, "ANTIGRAVITY_APP_DATA_DIR", expandHome(appDataDir, effHome), win)
		}
	}
	bin := ""
	if isExplicitAgyBin(opts.Command) {
		bin = strings.TrimSpace(opts.Command)
	} else {
		bin = s.Host.ResolveAgyCliPath(pathVal, map[string]string{"AGY_BIN": agyBin})
	}
	if bin == "" {
		return nil, errString("agy is not installed")
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	run := s.Run
	if run == nil {
		run = runCommand
	}
	stdout, stderr, err := run(ctx, bin, []string{"usage"}, runEnv)
	rows, ok := ParseAgyUsage(stdout)
	if !ok {
		return nil, deferErr{}
	}
	if len(rows) > 0 {
		return rows, nil
	}
	lines := strings.Split(jsonx.TrimJS(stderr), "\n")
	why := lines[len(lines)-1]
	if why == "" {
		why = "no quota in agy usage"
		var exit *exec.ExitError
		if errors.As(err, &exit) || (err != nil && ctx.Err() != nil) {
			why = "Command failed: " + bin + " usage\n" // execFile's message, stderr empty
		} else if err != nil {
			why = err.Error()
		}
	}
	return nil, errString(why)
}

type errString string

func (e errString) Error() string { return string(e) }

// GET /api/acp/agy-usage → {windows}, or 400/404/500 {error}.
func (s *Service) agyUsage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	var (
		rows []Window
		err  error
	)
	if providerID := strings.TrimSpace(r.URL.Query().Get("providerId")); providerID != "" {
		rows, err = s.ReadAgyUsageForProvider(r.Context(), providerID)
	} else {
		rows, err = s.ReadAgyUsage(r.Context())
	}
	if _, ok := err.(deferErr); ok {
		return httpx.ErrDefer
	}
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, ErrProviderNotFound):
			status = http.StatusNotFound
		case errors.Is(err, ErrNotACPProvider), errors.Is(err, ErrNotAgyProvider):
			status = http.StatusBadRequest
		}
		httpx.Error(w, r, status, err.Error())
		return nil
	}
	list := make([]any, len(rows))
	for i, row := range rows {
		list[i] = row.Object()
	}
	o := jsonx.NewObject()
	o.Set("windows", list)
	httpx.JSON(w, r, 200, o)
	return nil
}
