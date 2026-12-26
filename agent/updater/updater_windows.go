//go:build windows

package updater

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
		// Re-launch via Windows Task Scheduler after a brief delay so the current task exits cleanly
		// and remains managed by Task Scheduler (avoiding orphaned processes and KeepAlive lock contention).
		cmd := exec.Command(
			resolvePowerShellPath(),
			"-NoProfile",
			"-NonInteractive",
			"-WindowStyle", "Hidden",
			"-Command",
			"Start-Sleep -Seconds 2; Start-ScheduledTask -TaskName $env:TOKENPULSE_WINDOWS_TASK_NAME",
		)
		cmd.Env = append(os.Environ(), "TOKENPULSE_WINDOWS_TASK_NAME="+taskName)
		cmd.SysProcAttr = buildRestartSysProcAttr()
		return cmd
	}

	cmd := exec.Command(exePath, os.Args[1:]...)
	cmd.SysProcAttr = buildRestartSysProcAttr()
	return cmd
}

func applyAndRestart(tmpPath, exePath string) (ApplyResult, error) {
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)

	if err := os.Rename(exePath, oldPath); err != nil {
		return ApplyResult{}, err
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		return ApplyResult{}, err
	}

	cmd := buildRestartCommand(exePath)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(exePath)
		_ = os.Rename(oldPath, exePath)
		return ApplyResult{}, err
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}

	return ApplyResult{RestartViaExit: true}, nil
}
