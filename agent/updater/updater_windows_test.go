//go:build windows

package updater

import "testing"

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
