// Package web embeds the built React UI (see /web). Run `make ui` to build it.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the built UI (dist/app). dist/.gitkeep keeps the embed valid before the UI is built.
func FS() fs.FS {
	sub, _ := fs.Sub(dist, "dist/app")
	return sub
}
