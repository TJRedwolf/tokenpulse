//go:build !embed_web

package main

import (
	"io/fs"
	"os"
)

func webFS() fs.FS {
	if info, err := os.Stat("web/dist/index.html"); err == nil && !info.IsDir() {
		return os.DirFS("web/dist")
	}
	return nil
}
