// Package web embeds the built admin dashboard.
package web

import "embed"

//go:embed dist
var Assets embed.FS
