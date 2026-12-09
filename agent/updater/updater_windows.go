//go:build windows

package updater

import (
	"os"
	"os/exec"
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
	cmd.SysProcAttr = buildRestartSysProcAttr()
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
