//go:build windows

package sidecar

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestFa6EnsureUserPath adds a folder to the real user's PATH and puts the
// value (and its type) back afterwards.
func TestFa6EnsureUserPath(t *testing.T) {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	old, typ, err := k.GetStringValue("Path")
	had := err == nil
	t.Cleanup(func() { // after the deferred Close: its own key
		k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.SET_VALUE)
		if err != nil {
			t.Errorf("PATH not restored: %v", err)
			return
		}
		defer k.Close()
		switch {
		case !had:
			_ = k.DeleteValue("Path")
		case typ == registry.SZ:
			_ = k.SetStringValue("Path", old)
		default:
			_ = k.SetExpandStringValue("Path", old)
		}
	})
	dir := filepath.Join(t.TempDir(), "Alma", "bin")
	fa6EnsureUserPath(dir)
	fa6EnsureUserPath(dir + `\`) // already there: no second entry
	v, typ2, err := k.GetStringValue("Path")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.ToLower(v), strings.ToLower(dir)); n != 1 {
		t.Fatalf("PATH has %s %d times: %q", dir, n, v)
	}
	if had && (!strings.HasPrefix(v, strings.TrimRight(old, ";")+";") || typ2 != typ) {
		t.Fatalf("PATH %q (type %d), was %q (type %d)", v, typ2, old, typ)
	}
}

// TestFa6CLIWrapperRuns runs the alma.cmd wrapper with a real bun and a
// stand-in CLI, from a bundle path with spaces.
func TestFa6CLIWrapperRuns(t *testing.T) {
	bunExe, err := exec.LookPath("bun.exe")
	if err != nil {
		t.Skip("no bun on PATH")
	}
	bundle := filepath.Join(t.TempDir(), "Program Files", "Alma", "alma-server")
	res := filepath.Join(bundle, "resources")
	for _, d := range []string{"cli", "bun"} {
		if err := os.MkdirAll(filepath.Join(res, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(bunExe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(res, "bun", "bun.exe"), b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(res, "cli", "alma"), []byte("console.log('args:' + JSON.stringify(process.argv.slice(2)))\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	path, content, ok := fa6CLIWrapper(bundle, `C:\nohome`, local, "windows", "")
	if !ok || path != filepath.Join(local, "Alma", "bin", "alma.cmd") {
		t.Fatalf("wrapper %q %v", path, ok)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("cmd", "/c", path, "capture", "--json", "two words").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != `args:["capture","--json","two words"]` {
		t.Fatalf("output %q", got)
	}

	// Build and install the native alma.exe launcher alongside alma.cmd:
	// PATHEXT picks alma.exe and multiline/special-char args survive intact.
	bundledExe := filepath.Join(res, "cli", "alma.exe")
	build := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", bundledExe, "../../cmd/almacli")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build almacli: %v\n%s", err, out)
	}
	binDir := filepath.Dir(path)
	fa6InstallWinExe(bundle, binDir)
	t.Setenv("PATH", binDir+";"+os.Getenv("PATH"))
	found, err := exec.LookPath("alma")
	if err != nil || !strings.EqualFold(filepath.Ext(found), ".exe") {
		t.Fatalf("LookPath(alma) = %q (%v), want alma.exe", found, err)
	}
	body := "line1\nline2 & echo boom | more %PATH% \"quoted\"\n中文 🚀"
	out, err = exec.Command(found, "board", "add", "b_1", "title", "--body", body).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := `args:["board","add","b_1","title","--body","line1\nline2 & echo boom | more %PATH% \"quoted\"\n中文 🚀"]`
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("native alma.exe output %q, want %q", got, want)
	}
}
