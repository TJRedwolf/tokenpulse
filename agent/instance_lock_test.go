package main

import (
	"os"
	"path/filepath"
	"runtime"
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

func TestAcquireInstanceLockRejectsSymlinkAndTightensMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix O_NOFOLLOW and chmod lock test")
	}
	dir := t.TempDir()

	// 1. Symlink at lock path must fail.
	target := filepath.Join(dir, "victim")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateWithSym := filepath.Join(dir, "sym.json")
	if err := os.Symlink(target, stateWithSym+".lock"); err != nil {
		t.Fatal(err)
	}
	if release, _, err := acquireInstanceLock(stateWithSym, 0); err == nil {
		if release != nil {
			release()
		}
		t.Fatal("expected acquireInstanceLock to reject symlink lock path")
	}

	// 2. Existing lock file with loose mode (0644) is tightened to 0600.
	stateLoose := filepath.Join(dir, "loose.json")
	lockLoose := stateLoose + ".lock"
	if err := os.WriteFile(lockLoose, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockLoose, 0o644); err != nil {
		t.Fatal(err)
	}
	release, alreadyRunning, err := acquireInstanceLock(stateLoose, 0)
	if err != nil || alreadyRunning {
		t.Fatalf("acquireInstanceLock(loose) failed: alreadyRunning=%v err=%v", alreadyRunning, err)
	}
	defer release()
	info, err := os.Stat(lockLoose)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected lock file mode 0600, got %#o", perm)
	}
}
