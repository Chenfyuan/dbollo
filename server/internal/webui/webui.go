// Package webui embeds the built web console (web/dist copied here by the build).
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the console files.
func FS() fs.FS {
	f, _ := fs.Sub(dist, "dist")
	return f
}
