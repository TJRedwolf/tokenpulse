//go:build windows

package updater

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const platformBinaryName = "tokenpulse-agent.exe"

const (
	windowsCreateNoWindow        = 0x08000000
	windowsCreateNewProcessGroup = 0x00000200
)

func buildRestartSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windowsCreateNoWindow | windowsCreateNewProcessGroup,
	}
}

func scheduledTaskName() string {
	name := strings.TrimSpace(os.Getenv("TOKENPULSE_WINDOWS_TASK_NAME"))
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return ""
	}
	return name
}

func resolvePowerShellPath() string {
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		return filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	}
	return "powershell.exe"
}

func buildRestartCommand(exePath string) *exec.Cmd {
	if taskName := scheduledTaskName(); taskName != "" {
		// The task uses IgnoreNew. Wait for the previous instance to exit in
		// the detached helper, then check the new instance and retry via schtasks.
		cmd := exec.Command(
			resolvePowerShellPath(),
			"-NoProfile",
			"-NonInteractive",
			"-WindowStyle", "Hidden",
			"-Command",
			`$ErrorActionPreference = 'Stop'
$name = $env:TOKENPULSE_WINDOWS_TASK_NAME
try {
    for ($i = 0; $i -lt 5; $i++) {
        Start-Sleep -Seconds 2
        if ((Get-ScheduledTask -TaskName $name).State -ne 'Running') {
            Start-ScheduledTask -TaskName $name
            Start-Sleep -Seconds 1
            if ((Get-ScheduledTask -TaskName $name).State -eq 'Running') { exit 0 }
            break
        }
    }
} catch {}
& (Join-Path $env:SystemRoot 'System32\schtasks.exe') /Run /TN $name
exit $LASTEXITCODE`,
		)
		cmd.Env = append(os.Environ(), "TOKENPULSE_WINDOWS_TASK_NAME="+taskName)
		cmd.SysProcAttr = buildRestartSysProcAttr()
		return cmd
	}

	cmd := exec.Command(exePath, os.Args[1:]...)
	cmd.SysProcAttr = buildRestartSysProcAttr()
	return cmd
}

func cleanupOldBinary(exe string) {
	if exe == "" {
		return
	}
	if info, err := os.Lstat(exe + ".old"); err == nil && info.Mode().IsRegular() {
		_ = os.Remove(exe + ".old")
	}

	dir := filepath.Dir(exe)
	prefix := filepath.Base(exe) + ".old."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || entry.IsDir() {
			continue
		}
		if !isNumericBackupSuffix(strings.TrimPrefix(name, prefix)) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func isNumericBackupSuffix(suffix string) bool {
	if suffix == "" {
		return false
	}
	parts := strings.Split(suffix, ".")
	if len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

func applyAndRestart(tmpPath, exePath string) (ApplyResult, error) {
	return installAndRestartWindows(tmpPath, exePath, os.Rename, restartExecutable)
}

func isWindowsRenameLockError(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, syscall.Errno(32)) // ERROR_SHARING_VIOLATION
}

// Windows forbids deleting or overwriting a running executable image (even with
// FileRenameInfoEx + POSIX semantics), but allows renaming the running .exe to
// another name on the same volume. Move exePath aside before moving tmpPath in.
func backupRunningExecutable(exePath string, rename func(string, string) error) (string, error) {
	oldPath := exePath + ".old"
	err := rename(exePath, oldPath)
	if err == nil {
		return oldPath, nil
	}
	if isWindowsRenameLockError(err) {
		if oldInfo, statErr := os.Lstat(oldPath); statErr == nil && oldInfo.Mode().IsRegular() {
			candidates := []string{
				fmt.Sprintf("%s.old.%d", exePath, os.Getpid()),
				fmt.Sprintf("%s.old.%d.%d", exePath, os.Getpid(), time.Now().UnixNano()),
			}
			for _, candidate := range candidates {
				if fallbackErr := rename(exePath, candidate); fallbackErr == nil {
					return candidate, nil
				}
			}
		}
	}
	return "", err
}

func installAndRestartWindows(
	tmpPath, exePath string,
	rename func(string, string) error,
	restart func(string) (ApplyResult, error),
) (ApplyResult, error) {
	info, err := os.Lstat(exePath)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("inspect executable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return ApplyResult{}, errors.New("backup executable: executable is not a regular file")
	}

	tmpInfo, err := os.Lstat(tmpPath)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("install failed, executable unchanged: %w", err)
	}
	if !tmpInfo.Mode().IsRegular() {
		return ApplyResult{}, errors.New("install failed, executable unchanged: staged binary is not a regular file")
	}

	oldPath, err := backupRunningExecutable(exePath, rename)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("backup executable: %w", err)
	}

	if err := rename(tmpPath, exePath); err != nil {
		if rollbackErr := rename(oldPath, exePath); rollbackErr != nil {
			return ApplyResult{}, errors.Join(fmt.Errorf("install failed: %w", err), fmt.Errorf("rollback failed: %w", rollbackErr))
		}
		return ApplyResult{}, fmt.Errorf("install failed, executable unchanged: %w", err)
	}

	result, err := restart(exePath)
	if err == nil {
		return result, nil
	}
	if rollbackErr := rename(oldPath, exePath); rollbackErr != nil {
		return ApplyResult{}, errors.Join(fmt.Errorf("restart failed: %w", err), fmt.Errorf("rollback failed: %w", rollbackErr))
	}
	return ApplyResult{}, fmt.Errorf("restart failed, original executable restored: %w", err)
}

func restartExecutable(exePath string) (ApplyResult, error) {
	cmd := buildRestartCommand(exePath)
	if err := cmd.Start(); err != nil {
		return ApplyResult{}, err
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}

	return ApplyResult{RestartViaExit: true}, nil
}
