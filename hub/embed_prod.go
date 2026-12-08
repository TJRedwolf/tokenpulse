//go:build embed_web

package main

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embeddedWebDist embed.FS

func webFS() fs.FS {
	sub, err := fs.Sub(embeddedWebDist, "dist")
	if err != nil {
		return nil
	}
	return sub
}
