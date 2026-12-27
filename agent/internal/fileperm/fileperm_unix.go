//go:build !windows

package fileperm

import (
	"fmt"
	"os"
)

// RestrictOwnerOnly restricts f to owner read/write (0600) on POSIX platforms.
func RestrictOwnerOnly(f *os.File) error {
	return f.Chmod(0o600)
}

// RestrictDirOwnerOnly restricts dir to owner rwx (0700) on POSIX platforms without following symlinks.
func RestrictDirOwnerOnly(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	return os.Chmod(dir, 0o700)
}

// VerifyOwnerOnly verifies that path has strict owner-only permissions (0600) on POSIX platforms.
func VerifyOwnerOnly(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("expected 0600 permissions on %s, got %#o", path, perm)
	}
	return nil
}

// VerifyOwnerOnlyReadable verifies that a runtime credential file is not accessible to group or
// others on POSIX platforms. Unlike VerifyOwnerOnly it accepts any owner-only mode (e.g. a
// read-only 0400 Docker/Kubernetes secret as well as 0600).
func VerifyOwnerOnlyReadable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if perm := info.Mode().Perm(); perm&0o177 != 0 {
		return fmt.Errorf("expected owner-only permissions (0600 or 0400) on %s, got %#o", path, perm)
	}
	return nil
}
