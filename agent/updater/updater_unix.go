//go:build !windows

package updater

import (
	"errors"
	"os"
	"syscall"
)

const platformBinaryName = "tokenpulse-agent"

func isRunningUnderServiceManager() bool {
	if os.Getenv("INVOCATION_ID") != "" {
		return true
	}
	if xpc := os.Getenv("XPC_SERVICE_NAME"); xpc != "" && xpc != "0" {
		return true
	}
	return false
}

func applyAndRestart(tmpPath, exePath string) (ApplyResult, error) {
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)

	hadOld := false
	if err := os.Rename(exePath, oldPath); err == nil {
		hadOld = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return ApplyResult{}, err
	}

	if err := os.Rename(tmpPath, exePath); err != nil {
		if hadOld {
			_ = os.Rename(oldPath, exePath)
		}
		return ApplyResult{}, err
	}

	if isRunningUnderServiceManager() {
		return ApplyResult{RestartViaExit: true}, nil
	}

	execFn := execFunc
	if execFn == nil {
		execFn = syscall.Exec
	}
	if err := execFn(exePath, os.Args, os.Environ()); err != nil {
		if hadOld {
			_ = os.Rename(oldPath, exePath)
		}
		return ApplyResult{}, err
	}
	return ApplyResult{}, nil
}
