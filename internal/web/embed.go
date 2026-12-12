// Package web embeds the installable PWA shell served by the same process.
package web

import "embed"

// Static is the web root. Paths are static/index.html and so on.
//
//go:embed static/*
var Static embed.FS
