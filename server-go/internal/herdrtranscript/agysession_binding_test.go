package herdrtranscript

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const (
	testAgyConv1 = "11111111-2222-4333-8444-555555555551"
	testAgyConv2 = "11111111-2222-4333-8444-555555555552"
)

func TestAgyBindingStorePersistenceAndValidation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "agy-sessions.json")
	now := 1_800_000_000_000.0
	dirA := t.TempDir()
	dirB := t.TempDir()

	store1 := NewAgyBindingStore(file)
	store1.Record(AgyBinding{
		Pane:      "hc:t1",
		SessionID: testAgyConv1,
		Pid:       501,
		FgPid:     501,
		Cwd:       dirA,
		UpdatedAt: now,
	})
	store1.Record(AgyBinding{
		Pane:      "hc:t2",
		SessionID: testAgyConv2,
		Pid:       502,
		FgPid:     502,
		Cwd:       dirA,
		UpdatedAt: now,
	})

	// Reload from disk (Alma restart recovery).
	store2 := NewAgyBindingStore(file)
	alive := func(pid int) bool { return pid == 501 || pid == 502 }

	// Valid match for the same pane and live process.
	b, ok := store2.Validate("hc:t1", AgyBindingCheck{
		Cwd:      dirA,
		FgPid:    501,
		LivePids: []int{501},
		PidAlive: alive,
		Now:      now + 10_000,
		MaxAgeMs: AgyBindingMaxAgeMs,
	})
	if !ok || b.SessionID != testAgyConv1 {
		t.Fatalf("expected valid binding for hc:t1, got (%+v, %v)", b, ok)
	}

	// Claimed by another pane: must reject and prune.
	if _, ok := store2.Validate("hc:t1", AgyBindingCheck{
		Cwd:            dirA,
		FgPid:          501,
		PidAlive:       alive,
		ClaimedByOther: func(sid string) bool { return sid == testAgyConv1 },
		Now:            now + 10_000,
		MaxAgeMs:       AgyBindingMaxAgeMs,
	}); ok {
		t.Fatal("must not reuse binding claimed by another pane")
	}
	if _, exists := store2.Get("hc:t1"); exists {
		t.Fatal("claimed binding should have been pruned")
	}

	// Recording the same conversation on another pane evicts any previous owner.
	store2.Record(AgyBinding{Pane: "hc:t1", SessionID: testAgyConv1, Pid: 501, FgPid: 501, Cwd: dirA, UpdatedAt: now})
	store2.Record(AgyBinding{Pane: "hc:t3", SessionID: testAgyConv1, Pid: 503, FgPid: 503, Cwd: dirA, UpdatedAt: now})
	if _, exists := store2.Get("hc:t1"); exists {
		t.Fatal("recording conversation on hc:t3 should evict hc:t1")
	}

	// Different foreground PID (agy exited and relaunched in same pane): reject.
	if _, ok := store2.Validate("hc:t2", AgyBindingCheck{
		Cwd:      dirA,
		FgPid:    999,
		LivePids: []int{999},
		PidAlive: func(pid int) bool { return pid == 999 },
		Now:      now + 10_000,
		MaxAgeMs: AgyBindingMaxAgeMs,
	}); ok {
		t.Fatal("must reject binding when foreground pid changed")
	}

	// Dead PID: reject.
	store2.Record(AgyBinding{Pane: "hc:t4", SessionID: testAgyConv2, Pid: 504, FgPid: 0, Cwd: dirA, UpdatedAt: now})
	if _, ok := store2.Validate("hc:t4", AgyBindingCheck{
		Cwd:      dirA,
		PidAlive: func(int) bool { return false },
		Now:      now + 10_000,
		MaxAgeMs: AgyBindingMaxAgeMs,
	}); ok {
		t.Fatal("must reject binding when process pid is dead")
	}

	// Cwd mismatch: reject.
	store2.Record(AgyBinding{Pane: "hc:t5", SessionID: testAgyConv2, Pid: 505, FgPid: 505, Cwd: dirA, UpdatedAt: now})
	if _, ok := store2.Validate("hc:t5", AgyBindingCheck{
		Cwd:      dirB,
		FgPid:    505,
		PidAlive: func(pid int) bool { return pid == 505 },
		Now:      now + 10_000,
		MaxAgeMs: AgyBindingMaxAgeMs,
	}); ok {
		t.Fatal("must reject binding when cwd changed")
	}

	// Expired binding: reject.
	store2.Record(AgyBinding{Pane: "hc:t6", SessionID: testAgyConv2, Pid: 506, FgPid: 506, Cwd: dirA, UpdatedAt: now})
	if _, ok := store2.Validate("hc:t6", AgyBindingCheck{
		Cwd:      dirA,
		FgPid:    506,
		PidAlive: func(pid int) bool { return pid == 506 },
		Now:      now + AgyBindingMaxAgeMs + 1,
		MaxAgeMs: AgyBindingMaxAgeMs,
	}); ok {
		t.Fatal("must reject expired binding")
	}

	// Disk-loaded binding with no PID proof must not be trusted after restart.
	store2.Record(AgyBinding{Pane: "hc:t7", SessionID: testAgyConv2, Cwd: dirA, UpdatedAt: now})
	store3 := NewAgyBindingStore(file)
	if _, ok := store3.Validate("hc:t7", AgyBindingCheck{
		Cwd:      dirA,
		Now:      now + 1_000,
		MaxAgeMs: AgyBindingMaxAgeMs,
	}); ok {
		t.Fatal("must reject disk-loaded binding that lacks process identity")
	}
}

func TestAgySessionsFallbackOnMissingDiscovery(t *testing.T) {
	sharedDir := t.TempDir()
	now := 1_800_000_000_000.0

	var mu sync.Mutex
	look := AgyLook{
		Conversations: []AgyPair{
			{Key: "hc:t1", Value: testAgyConv1},
			{Key: "hc:t2", Value: testAgyConv2},
		},
		Panes:    []string{"hc:t1", "hc:t2"},
		PanePids: map[string][]int{"hc:t1": {501}, "hc:t2": {502}},
		ConvPids: map[string]int{"hc:t1": 501, "hc:t2": 502},
	}
	alivePids := map[int]bool{501: true, 502: true}
	var trigger func()

	s := NewAgySessions(func() {}, AgySessionsOpts{
		Look: func() AgyLook {
			mu.Lock()
			defer mu.Unlock()
			return look
		},
		Recent: func() []AgyRecent {
			return []AgyRecent{
				{ID: testAgyConv2, Workspaces: []string{sharedDir}, At: now},
				{ID: testAgyConv1, Workspaces: []string{sharedDir}, At: now - 10_000},
			}
		},
		Now:   func() float64 { return now },
		Spawn: func(f func()) { f() },
		After: func(_ time.Duration, f func()) func() {
			trigger = f
			return func() { trigger = nil }
		},
		PidAlive: func(pid int) bool {
			mu.Lock()
			defer mu.Unlock()
			return alivePids[pid]
		},
	})

	panes := []AgyPane{
		{ID: "hc:t1", Cwd: sharedDir, FgPid: 501, Pids: []int{501}},
		{ID: "hc:t2", Cwd: sharedDir, FgPid: 502, Pids: []int{502}},
	}
	s.Panes(panes)
	if f, ok := s.Get("hc:t1"); !ok || f != (AgyFound{ID: testAgyConv1, Sure: true}) {
		t.Fatalf("initial hc:t1 = (%+v, %v)", f, ok)
	}
	if f, ok := s.Get("hc:t2"); !ok || f != (AgyFound{ID: testAgyConv2, Sure: true}) {
		t.Fatalf("initial hc:t2 = (%+v, %v)", f, ok)
	}

	// Idle/done presence-lock gap: hc:t1 process is still alive (pid 501), lock missing.
	mu.Lock()
	look = AgyLook{
		Conversations: []AgyPair{{Key: "hc:t2", Value: testAgyConv2}},
		Panes:         []string{"hc:t1", "hc:t2"},
		PanePids:      map[string][]int{"hc:t1": {501}, "hc:t2": {502}},
		ConvPids:      map[string]int{"hc:t2": 502},
	}
	mu.Unlock()
	trigger()
	if f, ok := s.Get("hc:t1"); !ok || f != (AgyFound{ID: testAgyConv1, Sure: true}) {
		t.Fatalf("presence-lock gap hc:t1 = (%+v, %v), want preserved %s", f, ok, testAgyConv1)
	}

	// Complete transient discovery miss for hc:t1 (ps/pgrep missed it), PTY still live.
	mu.Lock()
	look = AgyLook{
		Conversations: []AgyPair{{Key: "hc:t2", Value: testAgyConv2}},
		Panes:         []string{"hc:t2"},
		PanePids:      map[string][]int{"hc:t2": {502}},
		ConvPids:      map[string]int{"hc:t2": 502},
	}
	mu.Unlock()
	trigger()
	if f, ok := s.Get("hc:t1"); !ok || f != (AgyFound{ID: testAgyConv1, Sure: true}) {
		t.Fatalf("full discovery gap hc:t1 = (%+v, %v), want preserved %s", f, ok, testAgyConv1)
	}

	// Another pane claims testAgyConv1: hc:t1 must drop its fallback instead of misbinding.
	mu.Lock()
	look = AgyLook{
		Conversations: []AgyPair{{Key: "hc:t2", Value: testAgyConv1}},
		Panes:         []string{"hc:t1", "hc:t2"},
		PanePids:      map[string][]int{"hc:t1": {501}, "hc:t2": {502}},
		ConvPids:      map[string]int{"hc:t2": 502},
	}
	mu.Unlock()
	trigger()
	if f, ok := s.Get("hc:t1"); ok {
		t.Fatalf("hc:t1 kept session %+v after hc:t2 claimed it", f)
	}

	// Re-bind hc:t1 to testAgyConv1, then simulate agy exit + relaunch with new PID 901.
	mu.Lock()
	look = AgyLook{
		Conversations: []AgyPair{
			{Key: "hc:t1", Value: testAgyConv1},
			{Key: "hc:t2", Value: testAgyConv2},
		},
		Panes:    []string{"hc:t1", "hc:t2"},
		PanePids: map[string][]int{"hc:t1": {501}, "hc:t2": {502}},
		ConvPids: map[string]int{"hc:t1": 501, "hc:t2": 502},
	}
	mu.Unlock()
	trigger()
	if f, ok := s.Get("hc:t1"); !ok || f.ID != testAgyConv1 {
		t.Fatalf("rebound hc:t1 = (%+v, %v)", f, ok)
	}

	mu.Lock()
	delete(alivePids, 501)
	alivePids[901] = true
	look = AgyLook{
		Conversations: []AgyPair{{Key: "hc:t2", Value: testAgyConv2}},
		Panes:         []string{"hc:t1", "hc:t2"},
		PanePids:      map[string][]int{"hc:t1": {901}, "hc:t2": {502}},
		ConvPids:      map[string]int{"hc:t2": 502},
	}
	mu.Unlock()
	s.Panes([]AgyPane{
		{ID: "hc:t1", Cwd: sharedDir, FgPid: 901, Pids: []int{901}},
		{ID: "hc:t2", Cwd: sharedDir, FgPid: 502, Pids: []int{502}},
	})
	trigger()
	if f, ok := s.Get("hc:t1"); ok {
		t.Fatalf("relaunched agy in hc:t1 wrongly reused old session %+v", f)
	}
}

func TestAgySessionsRestartRecovery(t *testing.T) {
	file := filepath.Join(t.TempDir(), "agy-sessions.json")
	dir := t.TempDir()
	now := 1_800_000_000_000.0

	// Run 1: discover and persist hc:t1 -> testAgyConv1 (pid 501).
	s1 := NewAgySessions(func() {}, AgySessionsOpts{
		Look: func() AgyLook {
			return AgyLook{
				Conversations: []AgyPair{{Key: "hc:t1", Value: testAgyConv1}},
				Panes:         []string{"hc:t1"},
				PanePids:      map[string][]int{"hc:t1": {501}},
				ConvPids:      map[string]int{"hc:t1": 501},
			}
		},
		Recent:   func() []AgyRecent { return nil },
		Now:      func() float64 { return now },
		Spawn:    func(f func()) { f() },
		After:    func(time.Duration, func()) func() { return func() {} },
		Bindings: NewAgyBindingStore(file),
		PidAlive: func(pid int) bool { return pid == 501 },
	})
	s1.Panes([]AgyPane{{ID: "hc:t1", Cwd: dir, FgPid: 501, Pids: []int{501}}})
	if f, ok := s1.Get("hc:t1"); !ok || f != (AgyFound{ID: testAgyConv1, Sure: true}) {
		t.Fatalf("pre-restart hc:t1 = (%+v, %v)", f, ok)
	}

	// Run 2 (after Alma restart): discovery returns empty for idle/done pane,
	// same agy process (pid 501) is still alive.
	s2 := NewAgySessions(func() {}, AgySessionsOpts{
		Look:     func() AgyLook { return AgyLook{} },
		Recent:   func() []AgyRecent { return nil },
		Now:      func() float64 { return now + 60_000 },
		Spawn:    func(f func()) { f() },
		After:    func(time.Duration, func()) func() { return func() {} },
		Bindings: NewAgyBindingStore(file),
		PidAlive: func(pid int) bool { return pid == 501 },
	})
	s2.Panes([]AgyPane{{ID: "hc:t1", Cwd: dir, FgPid: 501, Pids: []int{501}}})
	if f, ok := s2.Get("hc:t1"); !ok || f != (AgyFound{ID: testAgyConv1, Sure: true}) {
		t.Fatalf("post-restart hc:t1 = (%+v, %v), want %s", f, ok, testAgyConv1)
	}

	// Run 3 (after restart, but agy was relaunched with a new PID 888):
	// persisted binding for pid 501 must NOT be reused.
	s3 := NewAgySessions(func() {}, AgySessionsOpts{
		Look:     func() AgyLook { return AgyLook{} },
		Recent:   func() []AgyRecent { return nil },
		Now:      func() float64 { return now + 120_000 },
		Spawn:    func(f func()) { f() },
		After:    func(time.Duration, func()) func() { return func() {} },
		Bindings: NewAgyBindingStore(file),
		PidAlive: func(pid int) bool { return pid == 888 },
	})
	s3.Panes([]AgyPane{{ID: "hc:t1", Cwd: dir, FgPid: 888, Pids: []int{888}}})
	if f, ok := s3.Get("hc:t1"); ok {
		t.Fatalf("post-restart relaunched hc:t1 wrongly reused %+v", f)
	}
}
