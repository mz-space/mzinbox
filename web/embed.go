// Package web embeds the static frontend assets (HTML, CSS, JS, fonts, and
// i18n locale files) into the single Go binary.
package web

import "embed"

// FS holds all static web assets served by the HTTP server.
//
//go:embed *.html *.css *.js favicon.svg manifest.webmanifest fonts i18n
var FS embed.FS
