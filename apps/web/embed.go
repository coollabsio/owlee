// Package web embeds the built React app. `dist` is the build output and is
// not in git. `dist-placeholder` is, so the server compiles before the first
// `bun run build`.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist*
var files embed.FS

// Dist is the built app, or the placeholder page when `dist` has no index.html.
func Dist() fs.FS {
	if _, err := fs.Stat(files, "dist/index.html"); err == nil {
		dist, _ := fs.Sub(files, "dist")
		return dist
	}
	placeholder, _ := fs.Sub(files, "dist-placeholder")
	return placeholder
}
