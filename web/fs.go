// Package web embeds the compiled console assets from web/dist.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawFS embed.FS

// FS holds the console static files served by the scheduler.
var FS fs.ReadFileFS = mustSub(rawFS, "dist")

func mustSub(parent fs.FS, dir string) fs.ReadFileFS {
	sub, err := fs.Sub(parent, dir)
	if err != nil {
		panic(err)
	}
	return sub.(fs.ReadFileFS)
}
