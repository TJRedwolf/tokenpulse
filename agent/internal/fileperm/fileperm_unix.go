//go:build !windows

package fileperm

import (
	"fmt"
	"os"
	"strconv"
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
		return fmt.Errorf("%s is a symlink", dir)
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

func validateOwnerOnlySDDL(sddl, userSID string) error {
	if !strings.HasPrefix(sddl, "D:P") {
		return fmt.Errorf("expected protected DACL (D:P), got %q", sddl)
	}
	start := strings.IndexByte(sddl, '(')
	if start < 0 {
		return fmt.Errorf("no ACEs found in DACL %q", sddl)
	}
	userMatchesTrustee := func(trustee string) bool {
		if trustee == userSID || (userSID == "S-1-5-18" && trustee == "SY") || (userSID == "S-1-5-32-544" && trustee == "BA") {
			return true
		}
		return strings.HasSuffix(userSID, "-500") && trustee == "LA"
	}
	allowedTrustee := func(trustee string) bool {
		if userMatchesTrustee(trustee) {
			return true
		}
		switch trustee {
		case "SY", "S-1-5-18", "BA", "S-1-5-32-544":
			return true
		default:
			return false
		}
	}
	fullAccess := func(rights string) bool {
		if rights == "FA" || rights == "GA" {
			return true
		}
		if len(rights) < 3 || !strings.EqualFold(rights[:2], "0x") {
			return false
		}
		mask, err := strconv.ParseUint(rights[2:], 16, 32)
		return err == nil && uint32(mask)&0x001f01ff == 0x001f01ff
	}
	hasCurrentUser := false
	rest := sddl[start:]
	for len(rest) > 0 {
		if rest[0] != '(' {
			return fmt.Errorf("unexpected SDDL syntax %q", sddl)
		}
		end := strings.IndexByte(rest, ')')
		if end < 0 {
			return fmt.Errorf("unterminated ACE in SDDL %q", sddl)
		}
		ace := rest[1:end]
		rest = rest[end+1:]
		fields := strings.Split(ace, ";")
		if len(fields) != 6 {
			return fmt.Errorf("malformed ACE %q in SDDL %q", ace, sddl)
		}
		aceType, aceFlags, rights, trustee := fields[0], fields[1], fields[2], fields[5]
		if aceType != "A" {
			return fmt.Errorf("unexpected ACE type %q in SDDL %q", aceType, sddl)
		}
		if fields[3] != "" || fields[4] != "" {
			return fmt.Errorf("object ACE fields are not allowed in SDDL %q", sddl)
		}
		if strings.Contains(aceFlags, "ID") {
			return fmt.Errorf("unexpected inherited ACE %q in SDDL %q", ace, sddl)
		}
		if !fullAccess(rights) {
			return fmt.Errorf("insufficient ACE permissions %q in SDDL %q", rights, sddl)
		}
		if !allowedTrustee(trustee) {
			return fmt.Errorf("unexpected trustee %q in SDDL %q", trustee, sddl)
		}
		if userMatchesTrustee(trustee) {
			hasCurrentUser = true
		}
	}
	if !hasCurrentUser {
		return fmt.Errorf("current user SID %s missing from DACL %q", userSID, sddl)
	}
	return nil
}
