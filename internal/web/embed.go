// Package web holds the compiled dashboard assets.
//
// The Vue application is built by `pnpm build` in web/ with its Vite output
// directory pointed at internal/web/dist, so the whole dashboard ships inside
// the Go binary. A placeholder index.html is committed so that the module
// compiles before the frontend has ever been built.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// Dist returns the embedded dashboard files rooted at the dist directory.
func Dist() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}

// Built reports whether the embedded dashboard looks like a real Vite build
// rather than the bare .gitkeep that a fresh clone carries.
func Built() bool {
	entries, err := fs.ReadDir(distFS, "dist/assets")
	return err == nil && len(entries) > 0
}
