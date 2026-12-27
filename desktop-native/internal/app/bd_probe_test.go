package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func bdTestPump(t *testing.T) (*App, func(string, func() bool)) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	ch := make(chan func(), 64)
	a := New()
	t.Cleanup(a.cancel)
	a.post = func(fn func()) { ch <- fn }
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case fn := <-ch:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	return a, until
}

// TestBdStUsesActiveRemoteHost ensures opening Boards from the Alma side
// while viewing a remote computer targets that computer instead of getting
// stuck on the local host (which has no backend in client-only mode).
func TestBdStUsesActiveRemoteHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/remote/h1/api/boards":
			_ = json.NewEncoder(w).Encode(map[string]any{"boards": []bdBoard{{ID: "b1", Name: "Remote"}}})
		case "/remote/h1/api/boards/b1":
			_ = json.NewEncoder(w).Encode(map[string]any{"board": bdBoard{ID: "b1", Name: "Remote"}, "cards": []bdCard{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBase := bdRemoteBase
	bdRemoteBase = func(host string) string { return srv.URL + "/remote/" + host }
	defer func() { bdRemoteBase = oldBase }()

	a, until := bdTestPump(t)
	a.rc.sel = "h1"

	// Reading the dock's local boards before Boards is opened must not
	// pin a.bd.cur to the local host.
	_ = a.bdDockSt()
	if a.bd.cur != nil {
		t.Fatalf("bdDockSt() leaked cur=%q before Boards was opened", a.bd.cur.host)
	}

	st := a.bdSt()
	if st.host != "h1" {
		t.Fatalf("bdSt().host = %q, want %q", st.host, "h1")
	}

	a.bdProbe()
	until("remote boards probed", func() bool { return st.probed })
	if !st.avail || len(st.boards) != 1 || st.boards[0].ID != "b1" {
		t.Fatalf("boards=%+v avail=%v", st.boards, st.avail)
	}

	// A remote child App must also default to its own host.
	kid, _ := bdTestPump(t)
	kid.rc.parent = a
	kid.rc.host = "h1"
	if got := kid.bdSt().host; got != "h1" {
		t.Fatalf("remote child bdSt().host = %q, want %q", got, "h1")
	}
}

// TestBdProbeTimeoutAndRetry ensures a missing backend does not spin on
// Connecting forever, and Retry reconnects once the backend is ready.
func TestBdProbeTimeoutAndRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/remote/h1/api/boards":
			_ = json.NewEncoder(w).Encode(map[string]any{"boards": []bdBoard{{ID: "b1", Name: "Recovered"}}})
		case "/remote/h1/api/boards/b1":
			_ = json.NewEncoder(w).Encode(map[string]any{"board": bdBoard{ID: "b1", Name: "Recovered"}, "cards": []bdCard{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var ready atomic.Bool
	oldBase := bdRemoteBase
	bdRemoteBase = func(host string) string {
		if !ready.Load() {
			return ""
		}
		return srv.URL + "/remote/" + host
	}
	defer func() { bdRemoteBase = oldBase }()

	oldTimeout := bdConnectTimeout
	bdConnectTimeout = 20 * time.Millisecond
	defer func() { bdConnectTimeout = oldTimeout }()

	a, until := bdTestPump(t)
	st := a.bdUse("h1")

	a.bdProbeOf(st)
	if st.probed {
		t.Fatal("probe finished before connect timeout")
	}
	time.Sleep(30 * time.Millisecond)
	a.bdProbeOf(st)
	if !st.probed || st.avail || st.probeErr == "" {
		t.Fatalf("after timeout: probed=%v avail=%v probeErr=%q", st.probed, st.avail, st.probeErr)
	}

	ready.Store(true)
	a.bdRetry(st)
	until("retried remote boards", func() bool { return st.probed && !st.probing })
	if !st.avail || st.probeErr != "" || len(st.boards) != 1 {
		t.Fatalf("after retry: avail=%v probeErr=%q boards=%+v", st.avail, st.probeErr, st.boards)
	}
}

// TestBdProbeErrorAndRetry verifies a failed probe records its error for
// display and Retry recovers when the server answers again.
func TestBdProbeErrorAndRetry(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
			return
		}
		switch r.URL.Path {
		case "/remote/h2/api/boards":
			_ = json.NewEncoder(w).Encode(map[string]any{"boards": []bdBoard{{ID: "b2", Name: "Back"}}})
		case "/remote/h2/api/boards/b2":
			_ = json.NewEncoder(w).Encode(map[string]any{"board": bdBoard{ID: "b2", Name: "Back"}, "cards": []bdCard{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBase := bdRemoteBase
	bdRemoteBase = func(host string) string { return srv.URL + "/remote/" + host }
	defer func() { bdRemoteBase = oldBase }()

	a, until := bdTestPump(t)
	st := a.bdUse("h2")
	a.bdProbeOf(st)
	until("failed probe", func() bool { return st.probed && !st.probing })
	if st.avail || st.probeErr != "upstream down" {
		t.Fatalf("failed probe: avail=%v probeErr=%q", st.avail, st.probeErr)
	}

	fail.Store(false)
	a.bdRetry(st)
	until("recovered probe", func() bool { return st.probed && !st.probing })
	if !st.avail || st.probeErr != "" || len(st.boards) != 1 || st.boards[0].ID != "b2" {
		t.Fatalf("recovered probe: avail=%v probeErr=%q boards=%+v", st.avail, st.probeErr, st.boards)
	}
	if a.bdDefaultHost() != herdr.LocalHostID {
		t.Fatalf("default host = %q, want %q", a.bdDefaultHost(), herdr.LocalHostID)
	}
}
