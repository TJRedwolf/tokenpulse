//go:build !unix

package adapters

import (
	"io/fs"
	"os"
)

// openRegularReadOnly opens path strictly read-only after verifying via Lstat and fstat
// that it is a regular file (rejecting symlinks, FIFOs, sockets, and device nodes).
func openRegularReadOnly(path string) (*os.File, fs.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, errNotRegularFile
	}
	f, err := os.Open(path)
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
