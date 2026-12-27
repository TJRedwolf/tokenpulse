//go:build !windows

package fileperm

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// RestrictOwnerOnly restricts a regular file to owner read/write (0600).
func RestrictOwnerOnly(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", f.Name())
	}
	current, err := os.Lstat(f.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return fmt.Errorf("%s does not name the open file", f.Name())
	}
	return f.Chmod(0o600)
}

// RestrictDirOwnerOnly restricts dir to owner rwx (0700) on POSIX platforms without following symlinks.
func RestrictDirOwnerOnly(dir string) error {
	// A trailing slash would make Lstat follow a directory symlink.
	if trimmed := strings.TrimRight(dir, "/"); trimmed != "" {
		dir = trimmed
	}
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
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	current, err := d.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return fmt.Errorf("%s changed while opening directory", dir)
	}
	return d.Chmod(0o700)
}

func regularFileMode(path string) (os.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("%s is not a regular file", path)
	}
	return info.Mode(), nil
}

// VerifyOwnerOnly requires a regular file with mode 0600.
func VerifyOwnerOnly(path string) error {
	mode, err := regularFileMode(path)
	if err != nil {
		return err
	}
	if mode != 0o600 {
		return fmt.Errorf("expected 0600 permissions on %s, got %v", path, mode)
	}
	return nil
}

// VerifyOwnerOnlyReadable requires a regular file with mode 0600 or 0400.
func VerifyOwnerOnlyReadable(path string) error {
	mode, err := regularFileMode(path)
	if err != nil {
		return err
	}
	if mode != 0o600 && mode != 0o400 {
		return fmt.Errorf("expected owner-only permissions (0600 or 0400) on %s, got %v", path, mode)
	}
	return nil
}
