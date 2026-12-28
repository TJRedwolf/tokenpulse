//go:build windows

package updater

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testSleepHelperEnv = "TOKENPULSE_TEST_RUNNING_EXE_HELPER"

func TestRunningExeHelperProcess(t *testing.T) {
	if os.Getenv(testSleepHelperEnv) != "1" {
		return
	}
	fmt.Fprintln(os.Stdout, "ready")
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
	}
	os.Exit(0)
}

func startRunningExecutableCopy(t *testing.T, dstPath string) (stop func()) {
	t.Helper()
	selfPath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	src, err := os.Open(selfPath)
	if err != nil {
		t.Fatalf("open test executable: %v", err)
	}
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		_ = src.Close()
		t.Fatalf("create copied executable: %v", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = src.Close()
		_ = dst.Close()
		t.Fatalf("copy test executable: %v", err)
	}
	if err := errors.Join(src.Close(), dst.Close()); err != nil {
		t.Fatalf("close copied executable: %v", err)
	}

	cmd := exec.Command(dstPath, "-test.run=^TestRunningExeHelperProcess$")
	cmd.Env = append(os.Environ(), testSleepHelperEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start copied executable: %v", err)
	}

	readyCh := make(chan error, 1)
	go func() {
		line, readErr := bufio.NewReader(stdout).ReadString('\n')
		if readErr != nil {
			readyCh <- readErr
			return
		}
		if strings.TrimSpace(line) != "ready" {
			readyCh <- fmt.Errorf("unexpected helper output %q", line)
			return
		}
		readyCh <- nil
	}()
	select {
	case err := <-readyCh:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("wait for helper ready: %v", err)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("timed out waiting for running executable helper")
	}

	stopped := false
	stopFn := func() {
		if stopped {
			return
		}
		stopped = true
		_ = stdin.Close()
		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()
		select {
		case <-waitCh:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-waitCh
		}
	}
	t.Cleanup(stopFn)
	return stopFn
}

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

func TestReplaceRunningExecutableWindows(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, platformBinaryName)
	backup := exe + ".old"
	staged := filepath.Join(dir, "staged.exe")

	stop := startRunningExecutableCopy(t, exe)
	origBytes, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read original exe: %v", err)
	}
	nextBytes := []byte("new-windows-binary")
	if err := os.WriteFile(staged, nextBytes, 0o755); err != nil {
		t.Fatalf("write staged binary: %v", err)
	}
	// Pre-populate an unlocked stale .old file to verify it is cleanly overwritten.
	if err := os.WriteFile(backup, []byte("stale-old"), 0o755); err != nil {
		t.Fatalf("write stale backup: %v", err)
	}

	restartedPath := ""
	res, err := installAndRestartWindows(staged, exe, os.Rename, func(path string) (ApplyResult, error) {
		restartedPath = path
		return ApplyResult{RestartViaExit: true}, nil
	})
	if err != nil {
		t.Fatalf("installAndRestartWindows on running exe failed: %v", err)
	}
	if !res.RestartViaExit || restartedPath != exe {
		t.Fatalf("unexpected restart result: res=%+v, path=%q", res, restartedPath)
	}
	gotExe, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(gotExe, nextBytes) {
		t.Fatalf("updated exe mismatch: len=%d, err=%v", len(gotExe), err)
	}
	gotOld, err := os.ReadFile(backup)
	if err != nil || !bytes.Equal(gotOld, origBytes) {
		t.Fatalf("backup exe mismatch: len=%d, err=%v", len(gotOld), err)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged file to be moved, got err=%v", err)
	}

	stop()
	cleanupOldBinary(exe)
	if _, err := os.Stat(backup); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cleanupOldBinary to remove %s, got err=%v", backup, err)
	}
}

func TestReplaceRunningExecutableWindowsLockedOldFallback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, platformBinaryName)
	backup := exe + ".old"
	staged := filepath.Join(dir, "staged.exe")

	stopOld := startRunningExecutableCopy(t, backup)
	stopExe := startRunningExecutableCopy(t, exe)
	nextBytes := []byte("next-with-locked-old")
	if err := os.WriteFile(staged, nextBytes, 0o755); err != nil {
		t.Fatalf("write staged binary: %v", err)
	}

	res, err := installAndRestartWindows(staged, exe, os.Rename, func(string) (ApplyResult, error) {
		return ApplyResult{RestartViaExit: true}, nil
	})
	if err != nil || !res.RestartViaExit {
		t.Fatalf("expected locked .old fallback to succeed: res=%+v, err=%v", res, err)
	}
	gotExe, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(gotExe, nextBytes) {
		t.Fatalf("updated exe mismatch: %q, err=%v", gotExe, err)
	}

	userBackup := exe + ".old.bak"
	if err := os.WriteFile(userBackup, []byte("manual-backup"), 0o644); err != nil {
		t.Fatalf("write user backup: %v", err)
	}

	stopExe()
	stopOld()
	cleanupOldBinary(exe)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 2 || names[0] != platformBinaryName || names[1] != platformBinaryName+".old.bak" {
		t.Fatalf("expected only %s and user backup after cleanup, found %v", platformBinaryName, names)
	}
}

func TestInstallAndRestartWindowsRecovery(t *testing.T) {
	t.Run("directory blocks backup", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, platformBinaryName)
		staged := filepath.Join(dir, "staged.exe")
		stop := startRunningExecutableCopy(t, exe)
		defer stop()
		if err := os.WriteFile(staged, []byte("next"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(exe+".old", 0o700); err != nil {
			t.Fatal(err)
		}

		_, err := installAndRestartWindows(staged, exe, os.Rename, func(string) (ApplyResult, error) {
			t.Fatal("restart should not be called when backup fails")
			return ApplyResult{}, nil
		})
		if err == nil || !strings.Contains(err.Error(), "backup executable") {
			t.Fatalf("expected backup executable error, got %v", err)
		}
		if _, err := os.Stat(exe); err != nil {
			t.Fatalf("original running exe should remain intact: %v", err)
		}
	})

	t.Run("install rename failure rolls back running exe", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, platformBinaryName)
		staged := filepath.Join(dir, "staged.exe")
		stop := startRunningExecutableCopy(t, exe)
		defer stop()
		origBytes, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, []byte("next"), 0o755); err != nil {
			t.Fatal(err)
		}

		installErr := errors.New("staged rename failed")
		rename := func(from, to string) error {
			if from == staged && to == exe {
				return installErr
			}
			return os.Rename(from, to)
		}
		_, err = installAndRestartWindows(staged, exe, rename, func(string) (ApplyResult, error) {
			t.Fatal("restart should not be called after install failure")
			return ApplyResult{}, nil
		})
		if !errors.Is(err, installErr) || !strings.Contains(err.Error(), "executable unchanged") {
			t.Fatalf("expected install rollback error, got %v", err)
		}
		gotExe, err := os.ReadFile(exe)
		if err != nil || !bytes.Equal(gotExe, origBytes) {
			t.Fatalf("original exe not restored: len=%d, err=%v", len(gotExe), err)
		}
		if _, err := os.Stat(exe + ".old"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected backup to be moved back, got err=%v", err)
		}
	})

	t.Run("restart failure restores running exe", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, platformBinaryName)
		staged := filepath.Join(dir, "staged.exe")
		stop := startRunningExecutableCopy(t, exe)
		defer stop()
		origBytes, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, []byte("next"), 0o755); err != nil {
			t.Fatal(err)
		}

		restartErr := errors.New("launch failed")
		_, err = installAndRestartWindows(staged, exe, os.Rename, func(string) (ApplyResult, error) {
			return ApplyResult{}, restartErr
		})
		if !errors.Is(err, restartErr) || !strings.Contains(err.Error(), "original executable restored") {
			t.Fatalf("expected restart rollback error, got %v", err)
		}
		gotExe, err := os.ReadFile(exe)
		if err != nil || !bytes.Equal(gotExe, origBytes) {
			t.Fatalf("original exe not restored: len=%d, err=%v", len(gotExe), err)
		}
		if _, err := os.Stat(exe + ".old"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected backup to be moved back, got err=%v", err)
		}
	})

	t.Run("restart and rollback failure joins both errors", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, platformBinaryName)
		staged := filepath.Join(dir, "staged.exe")
		if err := os.WriteFile(exe, []byte("current"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, []byte("next"), 0o755); err != nil {
			t.Fatal(err)
		}

		restartErr := errors.New("launch failed")
		rollbackErr := errors.New("restore failed")
		rename := func(from, to string) error {
			if from == exe+".old" && to == exe {
				return rollbackErr
			}
			return os.Rename(from, to)
		}
		_, err := installAndRestartWindows(staged, exe, rename, func(string) (ApplyResult, error) {
			return ApplyResult{}, restartErr
		})
		if !errors.Is(err, restartErr) || !errors.Is(err, rollbackErr) || !strings.Contains(err.Error(), "rollback failed") {
			t.Fatalf("expected joined restart+rollback error, got %v", err)
		}
	})
}
