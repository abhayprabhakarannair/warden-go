// Package web is the control plane's page: a Svelte app that `npm run build` compiles into dist.
package web

import (
	"embed"
	"io/fs"
)

// The placeholder is always there, so that Go builds without the page, too.
//
//go:embed all:dist
var dist embed.FS

// Page is what was built, or nil if nothing was.
func Page() fs.FS {
	if _, err := dist.Open("dist/index.html"); err != nil {
		return nil
	}
	page, _ := fs.Sub(dist, "dist")
	return page
}
