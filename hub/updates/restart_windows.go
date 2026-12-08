//go:build windows

package updates

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const (
	windowsDetachedProcess       = 0x00000008
	windowsCreateNewProcessGroup = 0x00000200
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

	cmd := exec.Command(execPath, os.Args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windowsDetachedProcess | windowsCreateNewProcessGroup,
	}
	if err := cmd.Start(); err != nil {
		_ = os.Remove(execPath)
		if hadOld {
			_ = os.Rename(execPath+".old", execPath)
		}
		return err
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}

	if s.exitFunc != nil {
		s.exitFunc()
	}
	return nil
}
