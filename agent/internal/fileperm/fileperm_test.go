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

		// Symlink directories must be rejected rather than redirecting the ACL change.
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
		if err := RestrictDirOwnerOnly(link); err == nil {
			t.Fatal("RestrictDirOwnerOnly accepted a symlink directory")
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

func TestVerifyOwnerOnlyInvalidModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	path := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0, 0o200, 0o620, 0o610, 0o602, 0o601, 0o440, 0o404} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if VerifyOwnerOnly(path) == nil || VerifyOwnerOnlyReadable(path) == nil {
			t.Errorf("accepted invalid mode %#o", mode)
		}
	}
}

func TestInvalidPermissionPaths(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{"", filepath.Join(dir, "missing")} {
		if RestrictDirOwnerOnly(path) == nil || VerifyOwnerOnly(path) == nil || VerifyOwnerOnlyReadable(path) == nil {
			t.Errorf("accepted invalid path %q", path)
		}
	}
	if err := RestrictDirOwnerOnly(dir); err != nil {
		t.Fatal(err)
	}
	d, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if RestrictOwnerOnly(d) == nil {
		t.Error("accepted directory handle")
	}
	if runtime.GOOS != "windows" {
		if err := d.Chmod(0o600); err != nil {
			t.Fatal(err)
		}
		defer d.Chmod(0o700)
	}
	if VerifyOwnerOnly(dir) == nil || VerifyOwnerOnlyReadable(dir) == nil {
		t.Error("accepted directory as a regular file")
	}
}

func TestRestrictOwnerOnlyInvalidHandles(t *testing.T) {
	if err := RestrictOwnerOnly(nil); err == nil {
		t.Error("accepted nil file")
	} else if runtime.GOOS == "windows" && err.Error() != "nil file" {
		t.Errorf("unexpected nil file error: %v", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if RestrictOwnerOnly(w) == nil {
		t.Error("accepted pipe")
	}
	f, err := os.CreateTemp(t.TempDir(), "data")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if RestrictOwnerOnly(f) == nil {
		t.Error("accepted closed file")
	}
}

func TestOwnerOnlyRejectsFileSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "data")
	link := filepath.Join(dir, "link")
	f, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := RestrictOwnerOnly(f); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if VerifyOwnerOnly(link) == nil || VerifyOwnerOnlyReadable(link) == nil {
		t.Error("accepted symlink to a restricted file")
	}
	alias, err := os.Open(link)
	if err != nil {
		t.Fatal(err)
	}
	defer alias.Close()
	if RestrictOwnerOnly(alias) == nil {
		t.Error("accepted file opened through a symlink")
	}
}

func TestRestrictOwnerOnlyAfterPathReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows may prevent replacing an open file")
	}
	dir := t.TempDir()
	old, err := os.CreateTemp(dir, "old")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	next := filepath.Join(dir, "next")
	if err := os.WriteFile(next, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, old.Name()); err != nil {
		t.Fatal(err)
	}
	if RestrictOwnerOnly(old) == nil {
		t.Error("accepted stale handle after replacement")
	}
	if info, err := os.Stat(old.Name()); err != nil || info.Mode().Perm() != 0o400 {
		t.Fatalf("replacement file changed: %v, %v", info, err)
	}
}

func TestRestrictDirOwnerOnlySymlinkTrailingSlash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path and permission bits")
	}
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := RestrictDirOwnerOnly(link + "/"); err == nil {
		t.Fatal("RestrictDirOwnerOnly accepted a symlink directory with a trailing slash")
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("symlink target changed: %v, %v", info, err)
	}
}

func TestRestrictDirOwnerOnlyRejectsReadOnlyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(path, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := RestrictDirOwnerOnly(path); err == nil {
		t.Fatal("accepted read-only file as a directory")
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode() != before.Mode() {
		t.Errorf("file mode changed from %v to %v", before.Mode(), after.Mode())
	}
}

func TestValidateOwnerOnlySDDL(t *testing.T) {
	userSID := "S-1-5-21-1000"
	valid := "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + userSID + ")"
	for _, tc := range []struct {
		name string
		sddl string
		ok   bool
	}{
		{name: "valid", sddl: valid, ok: true},
		{name: "numeric full access", sddl: "D:P(A;;0x001f01ff;;;" + userSID + ")", ok: true},
		{name: "deny", sddl: "D:P(D;;FA;;;" + userSID + ")", ok: false},
		{name: "read only", sddl: "D:P(A;;FR;;;" + userSID + ")", ok: false},
		{name: "object ace", sddl: "D:P(OA;;FA;;;" + userSID + ")", ok: false},
		{name: "callback ace", sddl: "D:P(XA;;FA;;;" + userSID + ")", ok: false},
		{name: "object guid", sddl: "D:P(A;;FA;00000000-0000-0000-0000-000000000000;;" + userSID + ")", ok: false},
		{name: "inherited", sddl: "D:P(A;ID;FA;;;" + userSID + ")", ok: false},
		{name: "unexpected trustee", sddl: "D:P(A;;FA;;;S-1-5-32-545)", ok: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateOwnerOnlySDDL(tc.sddl, userSID); (err == nil) != tc.ok {
				t.Fatalf("validateOwnerOnlySDDL() error = %v, want success %v", err, tc.ok)
			}
		})
	}
}
