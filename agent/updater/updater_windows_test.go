//go:build windows

package updater

import (
	"path/filepath"
	"testing"
)

func TestBuildRestartSysProcAttrHidesWindow(t *testing.T) {
	attr := buildRestartSysProcAttr()
	if attr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	if !attr.HideWindow {
		t.Fatal("expected HideWindow=true")
	}
	wantFlags := uint32(windowsCreateNoWindow | windowsCreateNewProcessGroup)
	if attr.CreationFlags != wantFlags {
		t.Fatalf("CreationFlags = %#x, want %#x", attr.CreationFlags, wantFlags)
	}
}

func TestResolvePowerShellPath(t *testing.T) {
	t.Setenv("SystemRoot", `C:\Windows`)
	want := filepath.Join(`C:\Windows`, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if got := resolvePowerShellPath(); got != want {
		t.Fatalf("resolvePowerShellPath() = %q, want %q", got, want)
	}

	t.Setenv("SystemRoot", "")
	if got := resolvePowerShellPath(); got != "powershell.exe" {
		t.Fatalf("resolvePowerShellPath() fallback = %q, want %q", got, "powershell.exe")
	}
}
