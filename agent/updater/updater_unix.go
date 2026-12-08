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

func applyAndRestart(tmpPath, exePath string) (ApplyResult, error) {
	if err := os.Rename(tmpPath, exePath); err != nil {
		return ApplyResult{}, err
	}

	if isRunningUnderServiceManager() {
		return ApplyResult{RestartViaExit: true}, nil
	}

	if err := syscall.Exec(exePath, os.Args, os.Environ()); err != nil {
		return ApplyResult{}, err
	}
	return ApplyResult{}, nil
}
