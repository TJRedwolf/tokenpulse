//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// acquireInstanceLock ensures only one agent run process manages a given state path on Unix systems.
func acquireInstanceLock(statePath string, waitTimeout time.Duration) (func(), bool, error) {
	p := strings.TrimSpace(statePath)
	if p == "" {
		p = "default"
	}
	lockPath := filepath.Clean(p) + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, false, err
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}

	deadline := time.Now().Add(waitTimeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, false, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, false, err
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, true, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}
