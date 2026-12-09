//go:build !windows

package main

import "time"

func acquireInstanceLock(statePath string, waitTimeout time.Duration) (func(), bool, error) {
	return func() {}, false, nil
}
