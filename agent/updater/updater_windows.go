//go:build windows

package updater

import (
	"os"
	"os/exec"
	"syscall"
)

const platformBinaryName = "tokenpulse-agent.exe"

const (
	windowsDetachedProcess       = 0x00000008
	windowsCreateNewProcessGroup = 0x00000200
)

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

	cmd := exec.Command(exePath, os.Args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windowsDetachedProcess | windowsCreateNewProcessGroup,
	}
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
