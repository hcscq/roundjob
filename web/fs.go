// Package web embeds the console assets.
package web

import "embed"

// FS holds the console files served by the scheduler.
//
//go:embed index.html app.css app.js
var FS embed.FS
