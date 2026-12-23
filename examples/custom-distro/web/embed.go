package customweb

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawFS embed.FS

// FS holds the custom compiled frontend bundle replacing the default RoundJob web UI.
var FS fs.ReadFileFS = mustSub(rawFS, "dist")

func mustSub(parent fs.FS, dir string) fs.ReadFileFS {
	sub, err := fs.Sub(parent, dir)
	if err != nil {
		panic(err)
	}
	return sub.(fs.ReadFileFS)
}
