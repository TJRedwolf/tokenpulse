//go:build !windows

package updates

import (
	"errors"
	"os"
	"syscall"
)

func isRunningUnderServiceManager() bool {
	if os.Getenv("INVOCATION_ID") != "" {
		return true
	}
	if xpc := os.Getenv("XPC_SERVICE_NAME"); xpc != "" && xpc != "0" {
		return true
	}
	return false
}

// WaitForPreviousProcess is a no-op on Unix where syscall.Exec replaces the process in-place.
func WaitForPreviousProcess() {}

func replaceBinaryWithBackup(tmpPath, execPath string) (bool, error) {
	oldPath := execPath + ".old"
	_ = os.Remove(oldPath)

	hadOld := false
	if err := os.Rename(execPath, oldPath); err == nil {
		hadOld = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	if err := os.Rename(tmpPath, execPath); err != nil {
		if hadOld {
			_ = os.Rename(oldPath, execPath)
		}
		return false, err
	}
	return hadOld, nil
}

func (s *Service) restartProcess(execPath string, hadOld bool) error {
	if s.exitFuncCustom || isRunningUnderServiceManager() {
		if s.exitFunc != nil {
			s.exitFunc()
		}
		return nil
	}

	execFn := s.execFunc
	if execFn == nil {
		execFn = syscall.Exec
	}
	if err := execFn(execPath, os.Args, os.Environ()); err != nil {
		if hadOld {
			_ = os.Rename(execPath+".old", execPath)
		}
		return err
	}
	return nil
}
