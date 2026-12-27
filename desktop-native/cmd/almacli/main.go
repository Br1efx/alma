// Command almacli is a thin native Windows launcher for the `alma` CLI.
// It resolves the target runtime and script from the sibling alma.cmd (or the
// bundled layout) and execs them directly with os.Args so multiline arguments
// and shell metacharacters never pass through cmd.exe's %* expansion.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "alma: %v\n", err)
		os.Exit(1)
	}
	rt, source, electron, ok := resolveTarget(exe)
	if !ok {
		fmt.Fprintln(os.Stderr, "alma: cannot locate Alma runtime (missing alma.cmd)")
		os.Exit(1)
	}
	args := make([]string, 0, len(os.Args))
	args = append(args, source)
	args = append(args, os.Args[1:]...)
	cmd := exec.Command(rt, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if electron {
		cmd.Env = append(os.Environ(), "ELECTRON_RUN_AS_NODE=1")
	}
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "alma: %v\n", err)
		os.Exit(1)
	}
}

func resolveTarget(exe string) (rt, source string, electron, ok bool) {
	dir := filepath.Dir(exe)
	if b, err := os.ReadFile(filepath.Join(dir, "alma.cmd")); err == nil {
		if rt, source, electron, ok = parseCmdWrapper(string(b)); ok {
			return rt, source, electron, true
		}
	}
	cli := filepath.Join(dir, "alma")
	bun := filepath.Join(dir, "..", "bun", "bun.exe")
	if isFile(cli) && isFile(bun) {
		return bun, cli, false, true
	}
	return "", "", false, false
}

func parseCmdWrapper(data string) (rt, source string, electron, ok bool) {
	for _, raw := range strings.Split(data, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.EqualFold(line, "@echo off") || strings.EqualFold(line, "setlocal") {
			continue
		}
		if strings.EqualFold(line, `set "ELECTRON_RUN_AS_NODE=1"`) {
			electron = true
			continue
		}
		if !strings.HasPrefix(line, `"`) {
			continue
		}
		rest := line[1:]
		i := strings.IndexByte(rest, '"')
		if i < 0 {
			continue
		}
		rt = strings.ReplaceAll(rest[:i], "%%", "%")
		rest = strings.TrimLeft(rest[i+1:], " \t")
		if !strings.HasPrefix(rest, `"`) {
			continue
		}
		rest = rest[1:]
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			continue
		}
		source = strings.ReplaceAll(rest[:j], "%%", "%")
		if tail := strings.TrimSpace(rest[j+1:]); tail != "%*" && tail != "" {
			continue
		}
		if rt != "" && source != "" {
			return rt, source, electron, true
		}
	}
	return "", "", false, false
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
