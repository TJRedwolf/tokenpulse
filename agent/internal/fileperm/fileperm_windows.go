//go:build windows

package fileperm

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32DLL                   = syscall.NewLazyDLL("advapi32.dll")
	procConvertStringSDToSDW      = advapi32DLL.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procConvertSDToStringSDW      = advapi32DLL.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
	procGetSecurityDescriptorDacl = advapi32DLL.NewProc("GetSecurityDescriptorDacl")
	procSetSecurityInfo           = advapi32DLL.NewProc("SetSecurityInfo")
	procGetSecurityInfo           = advapi32DLL.NewProc("GetSecurityInfo")
)

const (
	sddlRevision1                    = 1
	seFileObject                     = 1
	daclSecurityInformation          = 0x00000004
	protectedDaclSecurityInformation = 0x80000000
	fileReadAttributes               = 0x00000080
	readControl                      = 0x00020000
	writeDAC                         = 0x00040000

	winErrInvalidFunction syscall.Errno = 1
	winErrNotSupported    syscall.Errno = 50
)

func currentUserSIDString() (string, error) {
	tok, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", fmt.Errorf("open process token: %w", err)
	}
	defer tok.Close()

	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get token user: %w", err)
	}
	if tu == nil || tu.User.Sid == nil {
		return "", fmt.Errorf("empty process token user SID")
	}
	return tu.User.Sid.String()
}

func buildOwnerOnlySDDL(userSID string) string {
	var b strings.Builder
	b.WriteString("D:P")
	if userSID != "S-1-5-18" && userSID != "S-1-5-32-544" {
		b.WriteString("(A;;FA;;;")
		b.WriteString(userSID)
		b.WriteByte(')')
	}
	b.WriteString("(A;;FA;;;SY)(A;;FA;;;BA)")
	return b.String()
}

func buildOwnerOnlyDirSDDL(userSID string) string {
	var b strings.Builder
	b.WriteString("D:P")
	if userSID != "S-1-5-18" && userSID != "S-1-5-32-544" {
		b.WriteString("(A;OICI;FA;;;")
		b.WriteString(userSID)
		b.WriteByte(')')
	}
	b.WriteString("(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	return b.String()
}

// RestrictOwnerOnly sets a protected NTFS DACL on a regular file disabling inheritance and
// granting full access exclusively to the current process user, SYSTEM, and Administrators.
// On non-NTFS filesystems (e.g. FAT32/exFAT) where DACLs are unsupported, it degrades gracefully.
func RestrictOwnerOnly(f *os.File) error {
	if f == nil {
		return fmt.Errorf("nil file")
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", f.Name())
	}
	userSID, err := currentUserSIDString()
	if err != nil {
		return err
	}
	return restrictPathWithSDDL(f.Name(), info, buildOwnerOnlySDDL(userSID))
}

// RestrictDirOwnerOnly sets a protected NTFS DACL on dir disabling inheritance and granting
// full access exclusively to the current process user, SYSTEM, and Administrators, without
// following symlinks. On non-NTFS filesystems it degrades gracefully.
func RestrictDirOwnerOnly(dir string) error {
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
	userSID, err := currentUserSIDString()
	if err != nil {
		return err
	}
	return restrictPathWithSDDL(dir, info, buildOwnerOnlyDirSDDL(userSID))
}

// Ordinary file handles may lack WRITE_DAC. Reopen without following reparse
// points and bind the ACL operation to the checked handle even across a rename.
func openSecurityFile(path string, want os.FileInfo, access uint32) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, access|fileReadAttributes,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s for security info: %w", path, err)
	}
	f := os.NewFile(uintptr(h), path)
	info, err := f.Stat()
	if err == nil && (info.Mode().Type() != want.Mode().Type() || !os.SameFile(want, info)) {
		err = fmt.Errorf("%s does not name the expected file", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func restrictPathWithSDDL(path string, info os.FileInfo, sddl string) error {
	sddlPtr, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return err
	}

	var sd uintptr
	r1, _, callErr := procConvertStringSDToSDW.Call(
		uintptr(unsafe.Pointer(sddlPtr)),
		sddlRevision1,
		uintptr(unsafe.Pointer(&sd)),
		0,
	)
	if r1 == 0 {
		return fmt.Errorf("convert SDDL to security descriptor: %w", callErr)
	}
	defer func() {
		_, _ = syscall.LocalFree(syscall.Handle(sd))
	}()

	var daclPresent int32
	var dacl uintptr
	var daclDefaulted int32
	r1, _, callErr = procGetSecurityDescriptorDacl.Call(
		sd,
		uintptr(unsafe.Pointer(&daclPresent)),
		uintptr(unsafe.Pointer(&dacl)),
		uintptr(unsafe.Pointer(&daclDefaulted)),
	)
	if r1 == 0 {
		return fmt.Errorf("extract DACL from security descriptor: %w", callErr)
	}
	if daclPresent == 0 || dacl == 0 {
		return fmt.Errorf("constructed security descriptor has no DACL")
	}

	f, err := openSecurityFile(path, info, readControl|writeDAC)
	if err != nil {
		return err
	}
	defer f.Close()
	ret, _, _ := procSetSecurityInfo.Call(
		f.Fd(),
		seFileObject,
		daclSecurityInformation|protectedDaclSecurityInformation,
		0,
		0,
		dacl,
		0,
	)
	if ret != 0 {
		errno := syscall.Errno(ret)
		// Non-NTFS volumes (FAT32/exFAT) do not support DACLs.
		if errno == winErrNotSupported || errno == winErrInvalidFunction {
			return nil
		}
		return fmt.Errorf("set protected DACL on %s: %w", path, errno)
	}
	return nil
}

// readDACLSDDL reads the on-disk NTFS DACL of path and converts it to an SDDL string.
func readDACLSDDL(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	f, err := openSecurityFile(path, info, readControl)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var sd uintptr
	ret, _, _ := procGetSecurityInfo.Call(
		f.Fd(),
		seFileObject,
		daclSecurityInformation,
		0,
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&sd)),
	)
	if ret != 0 {
		return "", fmt.Errorf("get security info for %s: %w", path, syscall.Errno(ret))
	}
	defer func() {
		_, _ = syscall.LocalFree(syscall.Handle(sd))
	}()

	var strPtr *uint16
	var strLen uint32
	r1, _, callErr := procConvertSDToStringSDW.Call(
		sd,
		sddlRevision1,
		daclSecurityInformation,
		uintptr(unsafe.Pointer(&strPtr)),
		uintptr(unsafe.Pointer(&strLen)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("convert security descriptor to SDDL: %w", callErr)
	}
	defer func() {
		_, _ = syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(strPtr))))
	}()
	if strPtr == nil || strLen == 0 {
		return "", fmt.Errorf("empty SDDL returned for %s", path)
	}
	return syscall.UTF16ToString(unsafe.Slice(strPtr, strLen)), nil
}

// VerifyOwnerOnlyReadable verifies a runtime credential file is restricted to its owner. On
// Windows read-only vs read/write is not distinguished, so it matches VerifyOwnerOnly.
func VerifyOwnerOnlyReadable(path string) error {
	return VerifyOwnerOnly(path)
}

// VerifyOwnerOnly verifies that path has a protected NTFS DACL (D:P) with no inherited ACEs
// and grants access exclusively to the current process user, SYSTEM (SY), and Administrators (BA).
func VerifyOwnerOnly(path string) error {
	userSID, err := currentUserSIDString()
	if err != nil {
		return err
	}
	sddl, err := readDACLSDDL(path)
	if err != nil {
		return err
	}
	if err := validateOwnerOnlySDDL(sddl, userSID); err != nil {
		return fmt.Errorf("%w on %s", err, path)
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
