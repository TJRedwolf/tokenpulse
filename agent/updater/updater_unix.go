//go:build !windows

package updater

import (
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

func cleanupOldBinary(exe string) {
	_ = os.Remove(exe + ".old")
}

func applyAndRestart(tmpPath, exePath string) (ApplyResult, error) {
	return installAndRestart(tmpPath, exePath, os.Rename, restartExecutable)
}

func restartExecutable(exePath string) (ApplyResult, error) {
	if isRunningUnderServiceManager() {
		return ApplyResult{RestartViaExit: true}, nil
	}

	execFn := execFunc
	if execFn == nil {
		execFn = syscall.Exec
	}
	return ApplyResult{}, execFn(exePath, os.Args, os.Environ())
}
