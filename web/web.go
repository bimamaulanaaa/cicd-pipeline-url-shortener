package web

import "embed"

// Files holds all embedded web assets (templates + static files).
//
//go:embed templates static
var Files embed.FS
