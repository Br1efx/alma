package nupdate

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWindowsSwapHelperScript(t *testing.T) {
	for _, want := range []string{
		"Set-Location -LiteralPath $parentDir",
		"Wait-Process -Id $procId",
		"Get-CimInstance Win32_Process -ErrorAction Stop",
		"Get-Process -ErrorAction Stop",
		"Stop-Process -Id $id -Force",
		"taskkill.exe",
		"function Move-Retry($from, $to)",
		"function Fail-Swap($reason)",
		"$script:lastMoveErr",
		"Fail-Swap 'move aside failed'",
		"Fail-Swap 'swap failed'",
	} {
		if !strings.Contains(windowsHelper, want) {
			t.Errorf("windowsHelper missing %q", want)
		}
	}
	idxGate := strings.Index(windowsHelper, "on-quit-only")
	idxDrain := strings.Index(windowsHelper, "Get-TargetPids")
	idxMoveAside := strings.Index(windowsHelper, "Move-Retry $target")
	idxMoveNew := strings.Index(windowsHelper, "Move-Retry $new $target")
	if !(idxGate >= 0 && idxGate < idxDrain && idxDrain < idxMoveAside && idxMoveAside < idxMoveNew) {
		t.Fatalf("unexpected windowsHelper ordering: gate=%d drain=%d moveAside=%d moveNew=%d",
			idxGate, idxDrain, idxMoveAside, idxMoveNew)
	}
	for _, bad := range []string{" && ", " || ", " ?? "} {
		if strings.Contains(windowsHelper, bad) {
			t.Errorf("windowsHelper contains non-PS5.1 token %q", bad)
		}
	}
	for _, shell := range []string{"powershell.exe", "pwsh"} {
		if exe, err := exec.LookPath(shell); err == nil {
			path := filepath.Join(t.TempDir(), "swap.ps1")
			if err := os.WriteFile(path, []byte(windowsHelper), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(exe, "-NoProfile", "-Command", "$null = [scriptblock]::Create((Get-Content -Raw '"+path+"'))").CombinedOutput(); err != nil {
				t.Fatalf("%s cannot parse windowsHelper: %v\n%s", shell, err, out)
			}
			break
		}
	}
}

func TestWindowsSwapMoveAsideFailedRelaunchesAndRecordsError(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell helper")
	}
	self, err := os.Executable()
	must(t, err)

	for _, relaunch := range []bool{true, false} {
		name := "relaunch=false"
		if relaunch {
			name = "relaunch=true"
		}
		t.Run(name, func(t *testing.T) {
			// Include non-ASCII characters in the install path as reported in #574.
			base := t.TempDir()
			dir := filepath.Join(base, "安装目录")
			target := filepath.Join(dir, "Alma Native")
			work := filepath.Join(dir, ".Alma Native.update-1")
			newApp := filepath.Join(work, "new", "Alma Native")
			must(t, os.MkdirAll(target, 0o755))
			must(t, os.MkdirAll(newApp, 0o755))
			must(t, os.WriteFile(filepath.Join(target, "VERSION"), []byte("1.0.0"), 0o644))
			must(t, os.WriteFile(filepath.Join(newApp, "VERSION"), []byte("1.1.0"), 0o644))
			must(t, os.WriteFile(filepath.Join(work, "update.zip"), []byte("dummy-zip"), 0o644))

			// Keep the batch marker path ASCII because cmd.exe reads .bat files
			// in the ANSI codepage, while target/work/exe exercise non-ASCII paths.
			marker := filepath.Join(base, "reopened")
			bat := "@echo x>\"" + marker + "\"\r\n"
			must(t, os.WriteFile(filepath.Join(target, "Alma.bat"), []byte(bat), 0o644))
			must(t, os.WriteFile(filepath.Join(newApp, "Alma.bat"), []byte(bat), 0o644))
			must(t, os.WriteFile(filepath.Join(work, ge1GateFile), nil, 0o644))
			if relaunch {
				must(t, os.WriteFile(filepath.Join(work, "relaunch"), nil, 0o644))
			} else {
				must(t, os.WriteFile(filepath.Join(work, ge1QuitFile), nil, 0o644))
			}

			script := filepath.Join(work, "swap.ps1")
			must(t, os.WriteFile(script, []byte(windowsHelper), 0o644))

			// Hold an external CWD handle on target (executable lives outside target,
			// matching herdr-core.exe holding Alma's install dir as its CWD in #574).
			holder := exec.Command(self)
			holder.Dir = target
			holder.Env = append(os.Environ(), "K2_SLEEP=1")
			must(t, holder.Start())
			t.Cleanup(func() {
				_ = holder.Process.Kill()
				_ = holder.Wait()
			})

			cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
				ge1DeadPid(t), target, newApp, work, filepath.Join(target, "Alma.bat"))
			cmd.Env = append(os.Environ(), "ALMA_SWAP_MOVE_RETRIES=3")
			out, runErr := cmd.CombinedOutput()
			if runErr == nil {
				t.Fatalf("expected swap.ps1 to fail while target is locked, output:\n%s", out)
			}

			failedMsg := ge1Read(filepath.Join(work, "failed"))
			if !strings.HasPrefix(failedMsg, "move aside failed: ") || len(failedMsg) <= len("move aside failed: ") {
				t.Fatalf("failed file = %q, want prefix 'move aside failed: <error>'", failedMsg)
			}
			if got := ge1Read(filepath.Join(target, "VERSION")); got != "1.0.0" {
				t.Fatalf("old target VERSION = %q, want 1.0.0", got)
			}
			if _, err := os.Stat(filepath.Join(work, "update.zip")); !os.IsNotExist(err) {
				t.Errorf("update.zip should be removed on failure: %v", err)
			}
			if _, err := os.Stat(filepath.Join(work, "new")); !os.IsNotExist(err) {
				t.Errorf("unpacked new dir should be removed on failure: %v", err)
			}

			deadline := time.Now().Add(5 * time.Second)
			if !relaunch {
				deadline = time.Now().Add(500 * time.Millisecond)
			}
			opened := false
			for !opened && time.Now().Before(deadline) {
				_, err := os.Stat(marker)
				opened = err == nil
				if !opened {
					time.Sleep(50 * time.Millisecond)
				}
			}
			if opened != relaunch {
				t.Errorf("reopened=%v, want %v", opened, relaunch)
			}
		})
	}
}

func TestWindowsSwapTransientLockRetriesAndSucceeds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell helper")
	}
	self, err := os.Executable()
	must(t, err)

	dir := t.TempDir()
	target := filepath.Join(dir, "Alma Native")
	work := filepath.Join(dir, ".Alma Native.update-1")
	newApp := filepath.Join(work, "new", "Alma Native")
	must(t, os.MkdirAll(target, 0o755))
	must(t, os.MkdirAll(newApp, 0o755))
	must(t, os.WriteFile(filepath.Join(target, "VERSION"), []byte("1.0.0"), 0o644))
	must(t, os.WriteFile(filepath.Join(newApp, "VERSION"), []byte("1.1.0"), 0o644))
	marker := filepath.Join(dir, "reopened")
	bat := "@echo x>\"" + marker + "\"\r\n"
	must(t, os.WriteFile(filepath.Join(target, "Alma.bat"), []byte(bat), 0o644))
	must(t, os.WriteFile(filepath.Join(newApp, "Alma.bat"), []byte(bat), 0o644))
	must(t, os.WriteFile(filepath.Join(work, ge1GateFile), nil, 0o644))
	must(t, os.WriteFile(filepath.Join(work, "relaunch"), nil, 0o644))

	script := filepath.Join(work, "swap.ps1")
	must(t, os.WriteFile(script, []byte(windowsHelper), 0o644))

	// Hold a brief CWD lock on target and release it while swap.ps1 retries.
	holder := exec.Command(self)
	holder.Dir = target
	holder.Env = append(os.Environ(), "K2_SLEEP=1")
	must(t, holder.Start())
	time.AfterFunc(800*time.Millisecond, func() {
		_ = holder.Process.Kill()
		_ = holder.Wait()
	})
	t.Cleanup(func() {
		_ = holder.Process.Kill()
		_ = holder.Wait()
	})

	ge1PS(t, script, ge1DeadPid(t), target, newApp, work, filepath.Join(target, "Alma.bat"))
	ge1Check(t, ge1Case{gated: true, relaunch: true}, ge1Read(filepath.Join(target, "VERSION")) == "1.1.0", work, marker)
}

func TestWindowsSwapDrainsChildProcessInTarget(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell helper")
	}
	self, err := os.Executable()
	must(t, err)
	bin, err := os.ReadFile(self)
	must(t, err)

	dir := t.TempDir()
	target := filepath.Join(dir, "Alma Native")
	sidecarDir := filepath.Join(target, "alma-server", "go")
	work := filepath.Join(dir, ".Alma Native.update-1")
	newApp := filepath.Join(work, "new", "Alma Native")
	must(t, os.MkdirAll(sidecarDir, 0o755))
	must(t, os.MkdirAll(newApp, 0o755))
	must(t, os.WriteFile(filepath.Join(target, "VERSION"), []byte("1.0.0"), 0o644))
	must(t, os.WriteFile(filepath.Join(newApp, "VERSION"), []byte("1.1.0"), 0o644))
	marker := filepath.Join(dir, "reopened")
	bat := "@echo x>\"" + marker + "\"\r\n"
	must(t, os.WriteFile(filepath.Join(target, "Alma.bat"), []byte(bat), 0o644))
	must(t, os.WriteFile(filepath.Join(newApp, "Alma.bat"), []byte(bat), 0o644))
	must(t, os.WriteFile(filepath.Join(work, ge1GateFile), nil, 0o644))
	must(t, os.WriteFile(filepath.Join(work, "relaunch"), nil, 0o644))

	sidecarExe := filepath.Join(sidecarDir, "alma-server.exe")
	must(t, os.WriteFile(sidecarExe, bin, 0o755))
	child := exec.Command(sidecarExe)
	child.Env = append(os.Environ(), "K2_SLEEP=1")
	must(t, child.Start())
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})

	script := filepath.Join(work, "swap.ps1")
	must(t, os.WriteFile(script, []byte(windowsHelper), 0o644))

	ge1PS(t, script, ge1DeadPid(t), target, newApp, work, filepath.Join(target, "Alma.bat"))
	ge1Check(t, ge1Case{gated: true, relaunch: true}, ge1Read(filepath.Join(target, "VERSION")) == "1.1.0", work, marker)
}

func TestWindowsSwapMoveNewFailedRollsBackAndRelaunches(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell helper")
	}
	self, err := os.Executable()
	must(t, err)

	dir := t.TempDir()
	target := filepath.Join(dir, "Alma Native")
	work := filepath.Join(dir, ".Alma Native.update-1")
	newApp := filepath.Join(work, "new", "Alma Native")
	must(t, os.MkdirAll(target, 0o755))
	must(t, os.MkdirAll(newApp, 0o755))
	must(t, os.WriteFile(filepath.Join(target, "VERSION"), []byte("1.0.0"), 0o644))
	must(t, os.WriteFile(filepath.Join(newApp, "VERSION"), []byte("1.1.0"), 0o644))
	marker := filepath.Join(dir, "reopened")
	bat := "@echo x>\"" + marker + "\"\r\n"
	must(t, os.WriteFile(filepath.Join(target, "Alma.bat"), []byte(bat), 0o644))
	must(t, os.WriteFile(filepath.Join(newApp, "Alma.bat"), []byte(bat), 0o644))
	must(t, os.WriteFile(filepath.Join(work, ge1GateFile), nil, 0o644))
	must(t, os.WriteFile(filepath.Join(work, "relaunch"), nil, 0o644))

	script := filepath.Join(work, "swap.ps1")
	must(t, os.WriteFile(script, []byte(windowsHelper), 0o644))

	// Lock newApp so moving target aside succeeds, moving newApp into target
	// fails, and swap.ps1 must roll old back into target and relaunch it.
	holder := exec.Command(self)
	holder.Dir = newApp
	holder.Env = append(os.Environ(), "K2_SLEEP=1")
	must(t, holder.Start())
	t.Cleanup(func() {
		_ = holder.Process.Kill()
		_ = holder.Wait()
	})

	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		ge1DeadPid(t), target, newApp, work, filepath.Join(target, "Alma.bat"))
	cmd.Env = append(os.Environ(), "ALMA_SWAP_MOVE_RETRIES=3")
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		t.Fatalf("expected swap.ps1 to fail while newApp is locked, output:\n%s", out)
	}

	failedMsg := ge1Read(filepath.Join(work, "failed"))
	if !strings.HasPrefix(failedMsg, "swap failed: ") || len(failedMsg) <= len("swap failed: ") {
		t.Fatalf("failed file = %q, want prefix 'swap failed: <error>'", failedMsg)
	}
	if got := ge1Read(filepath.Join(target, "VERSION")); got != "1.0.0" {
		t.Fatalf("rolled-back target VERSION = %q, want 1.0.0", got)
	}

	deadline := time.Now().Add(5 * time.Second)
	opened := false
	for !opened && time.Now().Before(deadline) {
		_, err := os.Stat(marker)
		opened = err == nil
		if !opened {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !opened {
		t.Errorf("reopened=false, want true after rollback")
	}
}

func TestCleanLeftoversLogsPreviousFailure(t *testing.T) {
	dir := t.TempDir()
	oldRoot := ad1WorkRoot
	ad1WorkRoot = func() (string, error) { return filepath.Join(dir, "none"), nil }
	t.Cleanup(func() { ad1WorkRoot = oldRoot })

	target := filepath.Join(dir, "Alma")
	failedWork := filepath.Join(dir, ".Alma.update-failed")
	must(t, os.MkdirAll(failedWork, 0o755))
	must(t, os.WriteFile(filepath.Join(failedWork, "failed"), []byte("move aside failed: access denied"), 0o644))

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	u := &Updater{Config: &Config{Target: target}}
	u.CleanLeftovers()

	if !strings.Contains(buf.String(), "move aside failed: access denied") {
		t.Fatalf("CleanLeftovers did not log previous failure, got: %q", buf.String())
	}
}
