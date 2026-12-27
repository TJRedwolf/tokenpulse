package fileperm

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRestrictOwnerOnlyAndRename(t *testing.T) {
	dir := t.TempDir()
	tmp, err := os.CreateTemp(dir, "secret-*.tmp")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := RestrictOwnerOnly(tmp); err != nil {
		_ = tmp.Close()
		t.Fatalf("RestrictOwnerOnly: %v", err)
	}
	if _, err := tmp.WriteString("sensitive-token-fixture\n"); err != nil {
		_ = tmp.Close()
		t.Fatalf("WriteString: %v", err)
	}
	if err := tmp.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := VerifyOwnerOnly(tmpName); err != nil {
		t.Fatalf("VerifyOwnerOnly on temp file failed: %v", err)
	}

	finalPath := filepath.Join(dir, "secret.yaml")
	if err := os.Rename(tmpName, finalPath); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := VerifyOwnerOnly(finalPath); err != nil {
		t.Fatalf("VerifyOwnerOnly after rename failed: %v", err)
	}
}

func TestRestrictDirOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "private")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RestrictDirOwnerOnly(sub); err != nil {
		t.Fatalf("RestrictDirOwnerOnly: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(sub)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("expected 0700 on restricted dir, got %#o", perm)
		}

		// Symlink directory should be ignored rather than chmodding the target.
		target := filepath.Join(dir, "target")
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(target, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if err := RestrictDirOwnerOnly(link); err != nil {
			t.Fatalf("RestrictDirOwnerOnly(symlink): %v", err)
		}
		tinfo, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if tinfo.Mode().Perm() != 0o755 {
			t.Fatalf("symlink target permissions were unexpectedly altered to %#o", tinfo.Mode().Perm())
		}
	}

	// Regular file returns an error.
	f := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestrictDirOwnerOnly(f); err == nil {
		t.Fatal("expected error when calling RestrictDirOwnerOnly on a regular file")
	}
}

func TestVerifyOwnerOnlyReadableAccepts0400And0600ButVerifyOwnerOnlyStaysStrict(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	dir := t.TempDir()
	cases := []struct {
		mode       os.FileMode
		readableOK bool
		strictOK   bool
	}{
		{0o600, true, true},
		{0o400, true, false},
		{0o640, false, false},
		{0o604, false, false},
		{0o644, false, false},
		{0o700, false, false},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.mode.String())
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, tc.mode); err != nil {
			t.Fatal(err)
		}
		if err := VerifyOwnerOnlyReadable(p); (err == nil) != tc.readableOK {
			t.Fatalf("VerifyOwnerOnlyReadable(%v) err=%v, wantOK=%v", tc.mode, err, tc.readableOK)
		}
		if err := VerifyOwnerOnly(p); (err == nil) != tc.strictOK {
			t.Fatalf("VerifyOwnerOnly(%v) err=%v, wantOK=%v", tc.mode, err, tc.strictOK)
		}
	}
}
