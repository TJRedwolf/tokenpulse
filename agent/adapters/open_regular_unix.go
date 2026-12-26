//go:build unix

package adapters

import (
	"io/fs"
	"os"
	"syscall"
)

// openRegularReadOnly opens path strictly read-only after verifying via Lstat and fstat
// that it is a regular file (rejecting symlinks, FIFOs, sockets, and device nodes).
// O_NOFOLLOW|O_NONBLOCK prevents TOCTOU swaps to symlinks or FIFOs from blocking in open(2).
func openRegularReadOnly(path string) (*os.File, fs.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, errNotRegularFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, errNotRegularFile
	}
	return f, finfo, nil
}
