package main

import (
	"os"
	"path/filepath"
	"runtime"
)

// alma.exe (cmd/almacli) is staged into alma-server/resources/cli/alma.exe on
// Windows: sidecar.Fa6InstallCLI copies it to %LOCALAPPDATA%\Alma\bin\alma.exe
// and server-go's bashCliDir copies it next to alma.cmd so multiline arguments
// bypass cmd.exe's %* expansion.
func (p *packer) cliStage(rs string) error {
	if p.goos != "windows" {
		return nil
	}
	if !exists(filepath.Join(rs, "cli", "alma")) {
		return nil
	}
	out := filepath.Join(rs, "cli", "alma.exe")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	logf("Building alma.exe for %s/%s", p.goos, p.goarch)
	env := []string{"GOOS=" + p.goos, "GOARCH=" + p.goarch, "CGO_ENABLED=0", "GOTOOLCHAIN=" + runtime.Version()}
	if err := command(p.wt, env, "go", "build", "-trimpath", "-ldflags=-s -w", "-o", out, "./cmd/almacli"); err != nil {
		return err
	}
	return p.fa6SignServer(out) // fa6_win.go: as the bundled Node
}
