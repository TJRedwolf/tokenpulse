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
