package app

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func setTestTempDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMPDIR", tmp)
	return tmp
}

func TestSideLocalCopySanitizesWindowsIllegalNames(t *testing.T) {
	setTestTempDir(t)
	payload := []byte("xlsx-binary-content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/files-abs-binary" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
	}))
	t.Cleanup(srv.Close)

	a := New()
	sd := rcSide{remote: true, cl: api.NewClient(srv.URL), host: "mac-host", name: "Mac"}

	cases := []struct {
		remotePath string
		wantBase   string
	}{
		{"/Users/alice/outputs/Q1:report?.xlsx", "Q1_report_.xlsx"},
		{`/Users/alice/outputs/a<b>c"d|e*f.txt`, "a_b_c_d_e_f.txt"},
		{"/Users/alice/outputs/bad\x01\x1fname.bin", "bad__name.bin"},
		{"/Users/alice/outputs/trailing... ", "trailing"},
		{"/Users/alice/outputs/CON.xlsx", "_CON.xlsx"},
		{"/Users/alice/outputs/nul", "_nul"},
		{"/Users/alice/outputs/COM1.csv", "_COM1.csv"},
		{"/Users/alice/outputs/LPT9.pdf", "_LPT9.pdf"},
		{"/Users/alice/outputs/...", "file"},
		{"/Users/alice/outputs/预算表_2026.xlsx", "预算表_2026.xlsx"},
	}

	for _, tc := range cases {
		local, err := a.sideLocalCopy(sd, tc.remotePath)
		if err != nil {
			t.Fatalf("sideLocalCopy(%q) failed: %v", tc.remotePath, err)
		}
		if got := filepath.Base(local); got != tc.wantBase {
			t.Errorf("sideLocalCopy(%q) base = %q, want %q", tc.remotePath, got, tc.wantBase)
		}
		gotBytes, err := os.ReadFile(local)
		if err != nil {
			t.Fatalf("read %q: %v", local, err)
		}
		if !bytes.Equal(gotBytes, payload) {
			t.Fatalf("sideLocalCopy(%q) content = %q, want %q", tc.remotePath, gotBytes, payload)
		}
	}
}

func TestSideLocalCopyLockedTargetFallback(t *testing.T) {
	setTestTempDir(t)
	var reqCount atomic.Int32
	v1 := []byte("first-version-xlsx")
	v2 := []byte("second-version-xlsx")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/files-abs-binary" {
			http.NotFound(w, r)
			return
		}
		n := reqCount.Add(1)
		w.Header().Set("Content-Type", "application/octet-stream")
		if n == 1 {
			_, _ = w.Write(v1)
			return
		}
		_, _ = w.Write(v2)
	}))
	t.Cleanup(srv.Close)

	a := New()
	sd := rcSide{remote: true, cl: api.NewClient(srv.URL), host: "mac-host", name: "Mac"}
	remotePath := "/Users/alice/outputs/report.xlsx"

	first, err := a.sideLocalCopy(sd, remotePath)
	if err != nil {
		t.Fatalf("first sideLocalCopy failed: %v", err)
	}

	// Hold the cached file open/unreplaceable to simulate Windows Explorer Preview
	// Pane or Office locking the target file without FILE_SHARE_DELETE.
	if runtime.GOOS == "windows" {
		lock, err := os.Open(first)
		if err != nil {
			t.Fatalf("open cached file to lock it: %v", err)
		}
		t.Cleanup(func() { _ = lock.Close() })
	} else {
		// On POSIX, replacing a non-empty directory with rename returns an *os.LinkError.
		if err := os.Remove(first); err != nil {
			t.Fatalf("remove first: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(first, "held"), 0o700); err != nil {
			t.Fatalf("mkdir blocker: %v", err)
		}
	}

	second, err := a.sideLocalCopy(sd, remotePath)
	if err != nil {
		t.Fatalf("second sideLocalCopy with locked target failed: %v", err)
	}
	if second == first {
		t.Fatalf("expected fallback temp cache slot distinct from locked path %q", first)
	}
	if filepath.Base(second) != "report.xlsx" {
		t.Fatalf("fallback basename = %q, want report.xlsx", filepath.Base(second))
	}
	gotBytes, err := os.ReadFile(second)
	if err != nil {
		t.Fatalf("read fallback %q: %v", second, err)
	}
	if !bytes.Equal(gotBytes, v2) {
		t.Fatalf("fallback content = %q, want %q", gotBytes, v2)
	}
}

func TestSideRevealRemoteKidAppToastAndReveal(t *testing.T) {
	setTestTempDir(t)
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	var failMode atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		_, _ = w.Write([]byte("hello-remote"))
	}))
	t.Cleanup(srv.Close)

	root := New()
	var updateCount atomic.Int32
	var inUpdate atomic.Bool
	root.post = func(fn func()) {
		updateCount.Add(1)
		inUpdate.Store(true)
		defer inUpdate.Store(false)
		fn()
	}
	kid := root.rcMake("mac-host")
	kid.client = api.NewClient(srv.URL)
	kid.client.Remote = true

	// Success path: sideReveal and sideOpenPath must invoke shell helpers off a.update.
	prevShow := rcShellShowInFolder
	prevOpen := rcShellOpenPath
	t.Cleanup(func() {
		rcShellShowInFolder = prevShow
		rcShellOpenPath = prevOpen
	})

	revealedCh := make(chan string, 1)
	var revealInUpdate atomic.Bool
	rcShellShowInFolder = func(p string) {
		revealInUpdate.Store(inUpdate.Load())
		revealedCh <- p
	}
	openedCh := make(chan string, 1)
	var openInUpdate atomic.Bool
	rcShellOpenPath = func(p string) error {
		openInUpdate.Store(inUpdate.Load())
		openedCh <- p
		return nil
	}

	kid.sideReveal(kid.rcSide(), "/Users/alice/outputs/report.xlsx")
	select {
	case local := <-revealedCh:
		if got, err := os.ReadFile(local); err != nil || string(got) != "hello-remote" {
			t.Fatalf("revealed file %q: content=%q err=%v", local, got, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for sideReveal shell call")
	}
	if revealInUpdate.Load() || updateCount.Load() != 0 {
		t.Fatalf("sideReveal invoked shell inside a.update (inUpdate=%v updateCount=%d)", revealInUpdate.Load(), updateCount.Load())
	}

	if err := kid.sideOpenPath(kid.rcSide(), "/Users/alice/outputs/report.xlsx"); err != nil {
		t.Fatalf("sideOpenPath: %v", err)
	}
	select {
	case local := <-openedCh:
		if got, err := os.ReadFile(local); err != nil || string(got) != "hello-remote" {
			t.Fatalf("opened file %q: content=%q err=%v", local, got, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for sideOpenPath shell call")
	}
	if openInUpdate.Load() || updateCount.Load() != 0 {
		t.Fatalf("sideOpenPath invoked shell inside a.update (inUpdate=%v updateCount=%d)", openInUpdate.Load(), updateCount.Load())
	}

	// Error path: sideFileError must route toast to root.toasts (not stranded on kid.toasts).
	failMode.Store(true)
	kid.sideReveal(kid.rcSide(), "/Users/alice/outputs/missing.xlsx")
	deadline := time.Now().Add(3 * time.Second)
	for len(root.toasts) == 0 && len(kid.toasts) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if updateCount.Load() == 0 {
		t.Fatalf("expected sideFileError to dispatch through a.update")
	}
	if len(root.toasts) != 1 {
		t.Fatalf("expected error toast on root app; root=%d kid=%d", len(root.toasts), len(kid.toasts))
	}
	if len(kid.toasts) != 0 {
		t.Fatalf("expected no error toast stranded on remote kid app; kid=%d", len(kid.toasts))
	}
	if !strings.Contains(root.toasts[0].title, "missing.xlsx") {
		t.Fatalf("unexpected toast title: %q", root.toasts[0].title)
	}
}

func TestArtRowMenuSkipsRevealOnRemoteDirectory(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	root := New()
	kid := root.rcMake("mac-host")
	kid.client = api.NewClient("http://127.0.0.1:1")
	kid.client.Remote = true

	s := kid.artS()
	s.wsID = "ws-remote"
	s.wsPath = "/Users/alice/proj"
	s.files.loaded = true
	s.files.expanded = map[string]bool{"outputs": true}
	s.files.tree = []*api.ArtFileNode{
		{
			Name: "outputs",
			Path: "outputs",
			Type: "directory",
			Children: []*api.ArtFileNode{
				{Name: "report.xlsx", Path: "outputs/report.xlsx", Type: "file"},
			},
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		p := kid.palette(c)
		ui.Column(c).Fill().Children(func() { kid.artTree(c, p, s) })
	}, 400, 300)
	tt.Frame()

	// Remote directory row must NOT show Reveal in File Explorer / Finder.
	if err := tt.RightClick("outputs"); err != nil {
		t.Fatalf("right-click remote dir: %v", err)
	}
	if slices.Contains(tt.Menu(), artRevealLabel()) {
		t.Fatalf("remote directory context menu must not include %q; got %v", artRevealLabel(), tt.Menu())
	}
	tt.CloseMenu()

	// Remote file row MUST still show Reveal in File Explorer / Finder.
	if err := tt.RightClick("report.xlsx"); err != nil {
		t.Fatalf("right-click remote file: %v", err)
	}
	if !slices.Contains(tt.Menu(), artRevealLabel()) {
		t.Fatalf("remote file context menu must include %q; got %v", artRevealLabel(), tt.Menu())
	}
	tt.CloseMenu()

	// Direct artRevealInFolder call on a remote directory is a no-op.
	var hooked []string
	artRevealHook = func(p string) { hooked = append(hooked, p) }
	t.Cleanup(func() { artRevealHook = nil })
	kid.artRevealInFolder(s, "outputs")
	if len(hooked) != 0 {
		t.Fatalf("artRevealInFolder should skip remote directory; hooked=%v", hooked)
	}

	// Local directory row MUST still show Reveal in File Explorer / Finder.
	local := New()
	ls := local.artS()
	ls.wsID = "ws-local"
	ls.wsPath = t.TempDir()
	ls.files.loaded = true
	ls.files.expanded = map[string]bool{}
	ls.files.tree = []*api.ArtFileNode{
		{Name: "outputs", Path: "outputs", Type: "directory"},
	}
	ltt := ui.NewTester(func(c *ui.Context) {
		p := local.palette(c)
		ui.Column(c).Fill().Children(func() { local.artTree(c, p, ls) })
	}, 400, 300)
	ltt.Frame()
	if err := ltt.RightClick("outputs"); err != nil {
		t.Fatalf("right-click local dir: %v", err)
	}
	if !slices.Contains(ltt.Menu(), artRevealLabel()) {
		t.Fatalf("local directory context menu must include %q; got %v", artRevealLabel(), ltt.Menu())
	}
	ltt.CloseMenu()
}
