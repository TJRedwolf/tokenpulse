//go:build windows

package updates

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	windowsDetachedProcess       = 0x00000008
	windowsCreateNewProcessGroup = 0x00000200
	windowsSynchronize           = 0x00100000
	waitPreviousPIDEnv           = "TOKENPULSE_WAIT_PID"
)

// WaitForPreviousProcess waits briefly for a previous Hub process (set via TOKENPULSE_WAIT_PID)
// to exit and release listening ports after a Windows binary self-update.
func WaitForPreviousProcess() {
	raw := strings.TrimSpace(os.Getenv(waitPreviousPIDEnv))
	if raw == "" {
		return
	}
	_ = os.Unsetenv(waitPreviousPIDEnv)
	pid, err := strconv.Atoi(raw)
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return
	}
	h, err := syscall.OpenProcess(windowsSynchronize, false, uint32(pid))
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	_, _ = syscall.WaitForSingleObject(h, 5000)
	// Brief grace delay for socket teardown after process exit.
	time.Sleep(150 * time.Millisecond)
}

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
	cmd.Env = append(os.Environ(), waitPreviousPIDEnv+"="+strconv.Itoa(os.Getpid()))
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
