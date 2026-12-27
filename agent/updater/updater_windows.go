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
	"unsafe"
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

func applyAndRestart(tmpPath, exePath string) (ApplyResult, error) {
	return installAndRestart(tmpPath, exePath, replaceExecutable, restartExecutable)
}

// A running image can block MoveFileEx. On supporting Windows filesystems,
// FileRenameInfoEx lets existing handles keep the old image while replacing
// its name. If unsupported, leave the running executable in place.
func replaceExecutable(from, to string) error {
	err := os.Rename(from, to)
	if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) && !errors.Is(err, syscall.Errno(32)) { // ERROR_SHARING_VIOLATION
		return err
	}
	if fallbackErr := renameOpenExecutable(from, to); fallbackErr != nil {
		return errors.Join(err, fmt.Errorf("rename open executable: %w", fallbackErr))
	}
	return nil
}

func renameOpenExecutable(from, to string) error {
	const (
		deleteAccess     = 0x10000
		fileRenameInfoEx = 22
		replaceIfExists  = 0x1
		posixSemantics   = 0x2
	)
	// FILE_RENAME_INFO has a pointer-sized, naturally aligned RootDirectory.
	var info struct {
		flags         uint32
		rootDirectory syscall.Handle
		nameLength    uint32
		name          [32768]uint16
	}
	target, err := filepath.Abs(to)
	if err != nil {
		return err
	}
	name, err := syscall.UTF16FromString(target)
	if err != nil || len(name) > len(info.name) {
		return os.ErrInvalid
	}
	info.flags = replaceIfExists | posixSemantics
	info.nameLength = uint32((len(name) - 1) * 2)
	copy(info.name[:], name)
	source, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	handle, err := syscall.CreateFile(source, deleteAccess, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(handle)
	setInfo := syscall.NewLazyDLL("kernel32.dll").NewProc("SetFileInformationByHandle")
	size := unsafe.Offsetof(info.name) + uintptr(len(name))*2
	ok, _, callErr := setInfo.Call(uintptr(handle), fileRenameInfoEx, uintptr(unsafe.Pointer(&info)), size)
	if ok == 0 {
		return callErr
	}
	return nil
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
