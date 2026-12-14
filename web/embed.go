// Package web embeds the built Vue frontend so a single forgecid binary serves
// both the API and the UI. Run `make web` (or `npm run build` in web/) to
// produce web/dist; without it a small "not built" page is embedded instead.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist all:fallback
var files embed.FS

// FS returns the frontend files rooted at dist/, falling back to the bundled
// placeholder page when the UI has not been built.
func FS() (fs.FS, error) {
	if _, err := fs.Stat(files, "dist/index.html"); err == nil {
		return fs.Sub(files, "dist")
	}
	return fs.Sub(files, "fallback")
}
