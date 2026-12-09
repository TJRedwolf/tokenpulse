//go:build windows

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

var (
	kernel32DLL     = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutex = kernel32DLL.NewProc("CreateMutexW")
)

const winErrAlreadyExists syscall.Errno = 183

func instanceMutexName(statePath string) string {
	norm := strings.ToLower(filepath.Clean(strings.TrimSpace(statePath)))
	if norm == "" {
		norm = "default"
	}
	return "Local\\TokenPulseAgent-" + protocol.HashOneWay(norm)
}

func tryCreateMutex(name string) (syscall.Handle, bool, error) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false, err
	}
	r1, _, callErr := procCreateMutex.Call(
		0,
		0,
		uintptr(unsafe.Pointer(namePtr)),
	)
	handle := syscall.Handle(r1)
	if handle == 0 {
		return 0, false, callErr
	}
	if callErr == winErrAlreadyExists {
		_ = syscall.CloseHandle(handle)
		return 0, true, nil
	}
	return handle, false, nil
}

// acquireInstanceLock ensures only one agent run process manages a given state path on Windows.
func acquireInstanceLock(statePath string, waitTimeout time.Duration) (func(), bool, error) {
	name := instanceMutexName(statePath)
	deadline := time.Now().Add(waitTimeout)
	for {
		handle, exists, err := tryCreateMutex(name)
		if err != nil {
			return nil, false, err
		}
		if !exists {
			return func() {
				_ = syscall.CloseHandle(handle)
			}, false, nil
		}
		if time.Now().After(deadline) {
			return nil, true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}
