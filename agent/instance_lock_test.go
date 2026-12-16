package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireInstanceLock(t *testing.T) {
	dir := t.TempDir()
	stateA := filepath.Join(dir, "a", "state.json")
	stateB := filepath.Join(dir, "b", "state.json")

	releaseA, alreadyRunning, err := acquireInstanceLock(stateA, 0)
	if err != nil {
		t.Fatalf("acquireInstanceLock(stateA) failed: %v", err)
	}
	if alreadyRunning {
		t.Fatal("expected alreadyRunning=false for first lock")
	}

	// Second acquisition for the same state path should report alreadyRunning=true.
	releaseDup, alreadyRunningDup, err := acquireInstanceLock(stateA, 150*time.Millisecond)
	if err != nil {
		releaseA()
		t.Fatalf("acquireInstanceLock(dup) failed: %v", err)
	}
	if !alreadyRunningDup {
		if releaseDup != nil {
			releaseDup()
		}
		releaseA()
		t.Fatal("expected alreadyRunning=true while first lock is held")
	}

	// Different state path should not conflict.
	releaseB, alreadyRunningB, err := acquireInstanceLock(stateB, 0)
	if err != nil {
		releaseA()
		t.Fatalf("acquireInstanceLock(stateB) failed: %v", err)
	}
	if alreadyRunningB {
		releaseA()
		t.Fatal("expected alreadyRunning=false for different state path")
	}
	releaseB()

	// Releasing first lock allows re-acquisition.
	releaseA()
	releaseA2, alreadyRunningA2, err := acquireInstanceLock(stateA, 0)
	if err != nil {
		t.Fatalf("acquireInstanceLock(stateA after release) failed: %v", err)
	}
	if alreadyRunningA2 {
		t.Fatal("expected alreadyRunning=false after release")
	}
	releaseA2()
}
