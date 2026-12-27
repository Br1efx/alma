package sidecar

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSameOrUnderDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "安装", "Alma")
	sub := filepath.Join(root, "alma-server")
	sibling := filepath.Join(filepath.Dir(root), "AlmaOther")

	if !sameOrUnderDir(root, root) {
		t.Errorf("sameOrUnderDir(%q, %q) = false, want true", root, root)
	}
	if !sameOrUnderDir(sub, root) {
		t.Errorf("sameOrUnderDir(%q, %q) = false, want true", sub, root)
	}
	if sameOrUnderDir(sibling, root) {
		t.Errorf("sameOrUnderDir(%q, %q) = true, want false", sibling, root)
	}
	if sameOrUnderDir(filepath.Dir(root), root) {
		t.Errorf("sameOrUnderDir(parent, root) = true, want false")
	}
}

func TestWorkDirForLaunchAvoidsInstallDirOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows CWD lock prevention")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	installDir := filepath.Join(t.TempDir(), "Alma")
	bundleDir := filepath.Join(installDir, "alma-server")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	// Register Chdir cleanup after TempDir so the test process leaves temp dirs
	// before t.TempDir() tries to remove them on Windows.
	t.Cleanup(func() { _ = os.Chdir(wd) })

	if err := os.Chdir(installDir); err != nil {
		t.Fatal(err)
	}

	got := workDirForLaunch(&Launch{Bundled: true, BundleDir: bundleDir})
	if got == "" {
		t.Fatal("workDirForLaunch kept install dir as CWD")
	}
	if sameOrUnderDir(got, installDir) {
		t.Fatalf("workDirForLaunch = %q, still inside %q", got, installDir)
	}

	// Non-bundled (dev) launches keep the inherited CWD.
	if dev := workDirForLaunch(&Launch{Bundled: false}); dev != "" {
		t.Fatalf("dev workDirForLaunch = %q, want \"\"", dev)
	}

	// Running from outside the install dir keeps the inherited CWD.
	if err := os.Chdir(other); err != nil {
		t.Fatal(err)
	}
	if outside := workDirForLaunch(&Launch{Bundled: true, BundleDir: bundleDir}); outside != "" {
		t.Fatalf("outside workDirForLaunch = %q, want \"\"", outside)
	}
}
