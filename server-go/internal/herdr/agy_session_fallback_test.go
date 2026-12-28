package herdr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const (
	agyFallbackConv1 = "11111111-aaaa-4bbb-8ccc-000000000001"
	agyFallbackConv2 = "22222222-aaaa-4bbb-8ccc-000000000002"
)

func TestRemoteMachineAgySessionValidatedFallback(t *testing.T) {
	now := 1_800_000_000_000.0
	var lookOut string
	m := NewRemoteMachine("box", func(_ string, _ string, _ int) (MachineResult, error) {
		return MachineResult{Code: 0, Stdout: []byte(lookOut)}, nil
	}, t.TempDir(), func() float64 { return now }, nil)

	// Look 1: box/t3 (pid 700) and box/t4 (pid 701) both hold presence locks.
	lookOut = strings.Join([]string{
		"now 1800000000",
		"home /home/u",
		"A 700 agy HC_TERMINAL_ID=t3",
		"K 700 100 /srv/custom/presence/" + agyFallbackConv1 + ".lock",
		"A 701 agy HC_TERMINAL_ID=t4",
		"K 701 100 /home/u/.gemini/antigravity-cli/presence/" + agyFallbackConv2 + ".lock",
	}, "\n") + "\n"
	m.Refresh(nil, nil, true)
	if got := m.AgySession("box/t3"); got != agyFallbackConv1 {
		t.Fatalf("look 1 box/t3 = %q, want %q", got, agyFallbackConv1)
	}
	if got := m.AgySession("box/t4"); got != agyFallbackConv2 {
		t.Fatalf("look 1 box/t4 = %q, want %q", got, agyFallbackConv2)
	}

	// Look 2: box/t3 becomes idle/done and its presence lock is absent, while pid 700 is still alive.
	now += 10_000
	lookOut = strings.Join([]string{
		"now 1800000010",
		"home /home/u",
		"A 700 agy HC_TERMINAL_ID=t3",
		"A 701 agy HC_TERMINAL_ID=t4",
		"K 701 110 /home/u/.gemini/antigravity-cli/presence/" + agyFallbackConv2 + ".lock",
	}, "\n") + "\n"
	m.Refresh(nil, nil, true)
	if got := m.AgySession("box/t3"); got != agyFallbackConv1 {
		t.Fatalf("look 2 (missing lock, same pid) box/t3 = %q, want %q", got, agyFallbackConv1)
	}

	// Look 3: box/t4 claims agyFallbackConv1 — box/t3 must drop its fallback.
	now += 10_000
	lookOut = strings.Join([]string{
		"now 1800000020",
		"home /home/u",
		"A 700 agy HC_TERMINAL_ID=t3",
		"A 701 agy HC_TERMINAL_ID=t4",
		"K 701 120 /home/u/.gemini/antigravity-cli/presence/" + agyFallbackConv1 + ".lock",
	}, "\n") + "\n"
	m.Refresh(nil, nil, true)
	if got := m.AgySession("box/t3"); got != "" {
		t.Fatalf("look 3 (claimed by box/t4) box/t3 = %q, want empty", got)
	}

	// Re-establish box/t3 on agyFallbackConv1 (pid 700), then relaunch with pid 800 without a lock.
	now += 10_000
	lookOut = strings.Join([]string{
		"now 1800000030",
		"home /home/u",
		"A 700 agy HC_TERMINAL_ID=t3",
		"K 700 130 /home/u/.gemini/antigravity-cli/presence/" + agyFallbackConv1 + ".lock",
	}, "\n") + "\n"
	m.Refresh(nil, nil, true)
	if got := m.AgySession("box/t3"); got != agyFallbackConv1 {
		t.Fatalf("re-establish box/t3 = %q", got)
	}

	now += 10_000
	lookOut = strings.Join([]string{
		"now 1800000040",
		"home /home/u",
		"A 800 agy HC_TERMINAL_ID=t3",
	}, "\n") + "\n"
	m.Refresh(nil, nil, true)
	if got := m.AgySession("box/t3"); got != "" {
		t.Fatalf("look 5 (new pid 800) box/t3 = %q, want empty", got)
	}
}

type fakeAgyMachine struct {
	looked bool
	agy    map[string]string
}

func (m *fakeAgyMachine) Looked() bool                                                           { return m.looked }
func (m *fakeAgyMachine) CodexFind([]herdrtranscript.CodexPane, map[string]bool) []herdrtranscript.Named { return nil }
func (m *fakeAgyMachine) PiFind([]RemotePiPane, func(string, string) (string, bool)) []PiFound   { return nil }
func (m *fakeAgyMachine) PiSession(float64, string) string                                       { return "" }
func (m *fakeAgyMachine) ClaudeSession(float64) (ClaudeRemoteSession, bool)                      { return ClaudeRemoteSession{}, false }
func (m *fakeAgyMachine) AgySession(address string) string                                       { return m.agy[address] }

func TestCoreSessionsRemoteAgyRestartAndFallback(t *testing.T) {
	bindFile := filepath.Join(t.TempDir(), "agy-sessions.json")
	now := 1_800_000_000_000.0
	mach := &fakeAgyMachine{looked: true, agy: map[string]string{"box/t3": agyFallbackConv1}}

	newCS := func(store *herdrtranscript.AgyBindingStore) *CoreSessions {
		cc := NewCoreClaude(CoreClaudeDeps{Home: t.TempDir(), ConfigDirs: func() []string { return nil }, Now: func() float64 { return now }})
		return NewCoreSessions(CoreSessionsDeps{
			Home:        t.TempDir(),
			Claude:      cc,
			Machines:    func() []NamedMachine { return []NamedMachine{{Name: "box", Machine: mach}} },
			AgyBindings: store,
			Now:         func() float64 { return now },
		})
	}

	term := func(addr string, pid float64, agent string) *jsonx.Object {
		argv := []any{"zsh"}
		if agent != "" {
			argv = []any{agent}
		}
		return obj(
			"address", addr,
			"cwd", "/w/proj",
			"state", "live",
			"foreground", obj("pid", pid, "argv", argv, "cwd", "/w/proj"),
		)
	}

	// Run 1: box/t3 discovered via RemoteMachine.AgySession and persisted.
	cs1 := newCS(herdrtranscript.NewAgyBindingStore(bindFile))
	t3 := term("box/t3", 700, "agy")
	cs1.FindSessions([]*jsonx.Object{t3})
	if sess := cs1.SessionOf(t3, "agy"); sess == nil || sess.Val("value") != agyFallbackConv1 {
		t.Fatalf("initial remote SessionOf = %v, want %s", sess, agyFallbackConv1)
	}

	// Transient discovery gap on box: same live terminal (pid 700) still resolves via fallback.
	mach.agy = map[string]string{}
	cs1.FindSessions([]*jsonx.Object{t3})
	if sess := cs1.SessionOf(t3, "agy"); sess == nil || sess.Val("value") != agyFallbackConv1 {
		t.Fatalf("discovery gap SessionOf = %v, want %s", sess, agyFallbackConv1)
	}

	// Restart recovery: new CoreSessions reloads agy-sessions.json while remote discovery is empty.
	now += 30_000
	cs2 := newCS(herdrtranscript.NewAgyBindingStore(bindFile))
	cs2.FindSessions([]*jsonx.Object{t3})
	if sess := cs2.SessionOf(t3, "agy"); sess == nil || sess.Val("value") != agyFallbackConv1 {
		t.Fatalf("post-restart SessionOf = %v, want %s", sess, agyFallbackConv1)
	}

	// Another pane box/t4 claims agyFallbackConv1: box/t3 must NOT reuse it.
	mach.agy = map[string]string{"box/t4": agyFallbackConv1}
	t4 := term("box/t4", 701, "agy")
	cs2.FindSessions([]*jsonx.Object{t3, t4})
	if sess := cs2.SessionOf(t3, "agy"); sess != nil {
		t.Fatalf("box/t3 wrongly reused session claimed by box/t4: %v", sess)
	}
	if sess := cs2.SessionOf(t4, "agy"); sess == nil || sess.Val("value") != agyFallbackConv1 {
		t.Fatalf("box/t4 SessionOf = %v, want %s", sess, agyFallbackConv1)
	}

	// Re-bind box/t3 on agyFallbackConv2 (pid 700), then change its foreground pid to 800.
	mach.agy = map[string]string{"box/t3": agyFallbackConv2}
	cs2.FindSessions([]*jsonx.Object{t3})
	mach.agy = map[string]string{}
	t3New := term("box/t3", 800, "agy")
	cs2.FindSessions([]*jsonx.Object{t3New})
	if sess := cs2.SessionOf(t3New, "agy"); sess != nil {
		t.Fatalf("relaunched box/t3 (pid 800) wrongly reused pid 700 binding: %v", sess)
	}

	// Exiting agy back to shell prunes the persisted binding.
	mach.agy = map[string]string{"box/t3": agyFallbackConv2}
	cs2.FindSessions([]*jsonx.Object{t3})
	mach.agy = map[string]string{}
	t3Shell := term("box/t3", 50, "")
	cs2.FindSessions([]*jsonx.Object{t3Shell})
	cs3 := newCS(herdrtranscript.NewAgyBindingStore(bindFile))
	cs3.FindSessions([]*jsonx.Object{t3})
	if sess := cs3.SessionOf(t3, "agy"); sess != nil {
		t.Fatalf("pruned binding came back after exit: %v", sess)
	}
}

func writeAgyTestTranscript(t *testing.T, home, id, prompt, reply string) {
	t.Helper()
	file := filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join([]string{
		`{"step_index":0,"status":"DONE","created_at":"2026-12-28T01:00:00Z","source":"USER_EXPLICIT","type":"USER_INPUT","content":` + jsonx.MarshalString(prompt) + `}`,
		`{"step_index":1,"status":"DONE","created_at":"2026-12-28T01:00:02Z","source":"MODEL","type":"PLANNER_RESPONSE","content":` + jsonx.MarshalString(reply) + `}`,
	}, "\n") + "\n"
	if err := os.WriteFile(file, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
}

// End-to-end regression for #796: GET /api/herdr/chat?pane=<pane> keeps
// resolving a live idle/done agy pane across presence-lock/discovery gaps and
// across an Alma restart without guessing from another pane in the same folder.
func TestAgyChatRouteSurvivesDiscoveryGapAndRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	repo := t.TempDir()
	bindFile := filepath.Join(t.TempDir(), "agy-sessions.json")
	writeAgyTestTranscript(t, home, agyFallbackConv1, "first pane question", "first pane answer")
	writeAgyTestTranscript(t, home, agyFallbackConv2, "second pane question", "second pane answer")

	now := 1_800_000_000_000.0
	var mu sync.Mutex
	look := herdrtranscript.AgyLook{
		Conversations: []herdrtranscript.AgyPair{
			{Key: "hc:t1", Value: agyFallbackConv1},
			{Key: "hc:t2", Value: agyFallbackConv2},
		},
		Panes:    []string{"hc:t1", "hc:t2"},
		PanePids: map[string][]int{"hc:t1": {501}, "hc:t2": {502}},
		ConvPids: map[string]int{"hc:t1": 501, "hc:t2": 502},
	}
	panePids := map[string]int{"hc:t1": 501, "hc:t2": 502}
	alivePids := map[int]bool{501: true, 502: true}

	makeEnv := func() (*router.Registry, *HubState, *PaneSources, *func()) {
		state := &HubState{}
		state.SetOnline(true, nil)
		var trigger func()
		var src *PaneSources
		src = NewPaneSources(PaneSourcesOptions{
			Home:    home,
			Getenv:  func(string) string { return "" },
			GOOS:    "darwin",
			HasCore: true,
			Sleep:   NewHerdrSleep("", nil),
			Redecorate: func() {
				if snap, changed, _, ok := state.Redecorate(now); ok && changed {
					src.Snapshot(snap)
				}
			},
			Snapshot: state.Snapshot,
			AgyLook: func() herdrtranscript.AgyLook {
				mu.Lock()
				defer mu.Unlock()
				return look
			},
			AgyRecent:   func() []herdrtranscript.AgyRecent { return nil },
			AgyBindings: herdrtranscript.NewAgyBindingStore(bindFile),
			AgyPaneProcess: func(paneID string) (int, []int) {
				mu.Lock()
				defer mu.Unlock()
				p := panePids[paneID]
				if p == 0 {
					return 0, nil
				}
				return p, []int{p}
			},
			PidAlive: func(pid int) bool {
				mu.Lock()
				defer mu.Unlock()
				return alivePids[pid]
			},
			Now:   func() float64 { return now },
			Spawn: func(f func()) { f() },
			After: func(_ float64, f func()) func() {
				trigger = f
				return func() { trigger = nil }
			},
		})
		state.PaneExtras = src.Extras

		pt := NewPaneTranscripts(PaneTranscriptsOptions{
			PaneSession: src.PaneSession,
			Remote:      src.RemoteAddress,
			Home:        home,
			Getenv:      func(string) string { return "" },
		})
		svc := &Service{
			DataDir: t.TempDir(),
			Transcript: func(_ context.Context, pane string) (string, string, string, string, bool, error) {
				f := pt.For(pane)
				return f.Path, f.Format, f.SessionID, f.Code, true, nil
			},
		}
		reg := router.New("")
		svc.Register(reg)
		return reg, state, src, &trigger
	}

	rawSnap := func(status1 string) *jsonx.Object {
		return jobj(t, `{"panes":[`+
			`{"pane_id":"hc:t1","tab_id":"hc:tab1","workspace_id":"hc:w1","agent":"agy","agent_status":`+jsonx.MarshalString(status1)+`,"cwd":`+jsonx.MarshalString(repo)+`},`+
			`{"pane_id":"hc:t2","tab_id":"hc:tab2","workspace_id":"hc:w1","agent":"agy","agent_status":"working","cwd":`+jsonx.MarshalString(repo)+`}`+
			`]}`)
	}

	// 1. Initial discovery: both panes load their respective conversations.
	reg1, state1, src1, trigger1 := makeEnv()
	if snap, changed, _ := state1.Apply(rawSnap("working"), now); changed {
		src1.Snapshot(snap)
	}
	p1 := routetest.Obj(t, reg1, "GET", "/api/herdr/chat?pane=hc:t1", "", 200)
	if p1.Val("session_id") != agyFallbackConv1 {
		t.Fatalf("initial hc:t1 chat = %s", jsonx.MarshalString(p1))
	}
	p2 := routetest.Obj(t, reg1, "GET", "/api/herdr/chat?pane=hc:t2", "", 200)
	if p2.Val("session_id") != agyFallbackConv2 {
		t.Fatalf("initial hc:t2 chat = %s", jsonx.MarshalString(p2))
	}

	// 2. hc:t1 goes idle/done and presence discovery disappears while PTY stays live.
	mu.Lock()
	look = herdrtranscript.AgyLook{
		Conversations: []herdrtranscript.AgyPair{{Key: "hc:t2", Value: agyFallbackConv2}},
		Panes:         []string{"hc:t1", "hc:t2"},
		PanePids:      map[string][]int{"hc:t1": {501}, "hc:t2": {502}},
		ConvPids:      map[string]int{"hc:t2": 502},
	}
	mu.Unlock()
	if snap, changed, _ := state1.Apply(rawSnap("done"), now+5_000); changed {
		src1.Snapshot(snap)
	}
	if *trigger1 != nil {
		(*trigger1)()
	}
	p1Gap := routetest.Obj(t, reg1, "GET", "/api/herdr/chat?pane=hc:t1", "", 200)
	if p1Gap.Val("session_id") != agyFallbackConv1 || p1Gap.Val("error") != nil {
		t.Fatalf("idle/done discovery gap hc:t1 chat = %s, want session %s", jsonx.MarshalString(p1Gap), agyFallbackConv1)
	}

	// 3. Alma restart: fresh runtime loads agy-sessions.json while discovery still misses hc:t1.
	now += 60_000
	mu.Lock()
	look = herdrtranscript.AgyLook{
		Conversations: []herdrtranscript.AgyPair{{Key: "hc:t2", Value: agyFallbackConv2}},
		Panes:         []string{"hc:t2"},
		PanePids:      map[string][]int{"hc:t2": {502}},
		ConvPids:      map[string]int{"hc:t2": 502},
	}
	mu.Unlock()
	reg2, state2, src2, _ := makeEnv()
	if snap, changed, _ := state2.Apply(rawSnap("idle"), now); changed {
		src2.Snapshot(snap)
	}
	p1Restart := routetest.Obj(t, reg2, "GET", "/api/herdr/chat?pane=hc:t1", "", 200)
	if p1Restart.Val("session_id") != agyFallbackConv1 || p1Restart.Val("error") != nil {
		t.Fatalf("post-restart hc:t1 chat = %s, want session %s", jsonx.MarshalString(p1Restart), agyFallbackConv1)
	}

	// 4. After restart, if hc:t1's agy was replaced by a new process (pid 901),
	// chat must NOT return stale agyFallbackConv1 or guess agyFallbackConv2.
	mu.Lock()
	delete(alivePids, 501)
	alivePids[901] = true
	panePids["hc:t1"] = 901
	mu.Unlock()
	reg3, state3, src3, _ := makeEnv()
	if snap, changed, _ := state3.Apply(rawSnap("idle"), now+10_000); changed {
		src3.Snapshot(snap)
	}
	p1Stale := routetest.Obj(t, reg3, "GET", "/api/herdr/chat?pane=hc:t1", "", 200)
	if routeField(p1Stale, "error", "code") != "no_agent_session" {
		t.Fatalf("relaunched hc:t1 chat = %s, want no_agent_session", jsonx.MarshalString(p1Stale))
	}
}
