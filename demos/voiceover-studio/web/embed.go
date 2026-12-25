// Package web embeds the templates and static files of the server.
package web

import "embed"

// FS holds the templates/ and static/ folders.
//
//go:embed templates static
var FS embed.FS
