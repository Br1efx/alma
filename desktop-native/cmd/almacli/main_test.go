package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseCmdWrapper(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		rt       string
		source   string
		electron bool
		ok       bool
	}{
		{
			name:   "fa6 bun wrapper",
			in:     "@echo off\r\n\"C:\\Program Files\\Alma\\alma-server\\resources\\bun\\bun.exe\" \"C:\\Program Files\\Alma\\alma-server\\resources\\cli\\alma\" %*\r\n",
			rt:     `C:\Program Files\Alma\alma-server\resources\bun\bun.exe`,
			source: `C:\Program Files\Alma\alma-server\resources\cli\alma`,
			ok:     true,
		},
		{
			name:     "g28 dev wrapper with percent escaping",
			in:       "@echo off\r\nsetlocal\r\nset \"ELECTRON_RUN_AS_NODE=1\"\r\n\"C:\\Apps\\100%% Alma\\node.exe\" \"C:\\Apps\\bin\\alma\" %*\r\n",
			rt:       `C:\Apps\100% Alma\node.exe`,
			source:   `C:\Apps\bin\alma`,
			electron: true,
			ok:       true,
		},
		{
			name: "missing target",
			in:   "@echo off\r\nsetlocal\r\n",
			ok:   false,
		},
		{
			name: "malformed trailing args",
			in:   "@echo off\r\n\"a\" \"b\" --extra\r\n",
			ok:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, src, el, ok := parseCmdWrapper(tc.in)
			if ok != tc.ok || rt != tc.rt || src != tc.source || el != tc.electron {
				t.Fatalf("got (%q, %q, %v, %v), want (%q, %q, %v, %v)", rt, src, el, ok, tc.rt, tc.source, tc.electron, tc.ok)
			}
		})
	}
}

func TestResolveTargetFallbackToBundledLayout(t *testing.T) {
	res := filepath.Join(t.TempDir(), "resources")
	cli := filepath.Join(res, "cli", "alma")
	bun := filepath.Join(res, "bun", "bun.exe")
	for _, p := range []string{cli, bun} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(res, "cli", "alma.exe")
	rt, src, el, ok := resolveTarget(exe)
	if !ok || rt != bun || src != cli || el {
		t.Fatalf("got (%q, %q, %v, %v), want (%q, %q, false, true)", rt, src, el, ok, bun, cli)
	}
}

func TestAlmaCLINativeMultilineAndSpecialChars(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows native alma.exe test")
	}
	bunExe, err := exec.LookPath("bun.exe")
	if err != nil {
		t.Skip("no bun on PATH")
	}
	tmp := t.TempDir()
	launcher := filepath.Join(tmp, "alma.exe")
	build := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", launcher, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build almacli: %v\n%s", err, out)
	}
	script := filepath.Join(tmp, "cli dir", "alma")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	js := `
if (process.argv[2] === '--exit-code') process.exit(Number(process.argv[3]));
console.log(JSON.stringify({ argv: process.argv.slice(2), electron: process.env.ELECTRON_RUN_AS_NODE || '' }));
`
	if err := os.WriteFile(script, []byte(js), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapper := "@echo off\r\nsetlocal\r\nset \"ELECTRON_RUN_AS_NODE=1\"\r\n\"" + bunExe + "\" \"" + script + "\" %*\r\n"
	if err := os.WriteFile(filepath.Join(tmp, "alma.cmd"), []byte(wrapper), 0o644); err != nil {
		t.Fatal(err)
	}

	body := "line1\nline2 & echo boom | more ^ < >\r\nline3 %PATH% !FOO! \"quoted\" 'single' 中文 🚀\ntrail\\"
	out, err := exec.Command(launcher, "board", "add", "b_1", "title", "--body", body, "").Output()
	if err != nil {
		t.Fatalf("run alma.exe: %v", err)
	}
	got := strings.TrimSpace(string(out))
	want := `{"argv":["board","add","b_1","title","--body","line1\nline2 & echo boom | more ^ < >\r\nline3 %PATH% !FOO! \"quoted\" 'single' 中文 🚀\ntrail\\",""],"electron":"1"}`
	if got != want {
		t.Fatalf("output mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	err = exec.Command(launcher, "--exit-code", "42").Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 42 {
		t.Fatalf("exit code = %v, want 42", err)
	}
}
