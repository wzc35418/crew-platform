// Package web embeds the Crew Platform single-page web UI into the crewserver
// binary. The UI is plain HTML/CSS/JS with no build step:
//
//	index.html  - single page shell (login + chat + admin views)
//	app.js      - all client logic (vanilla JS, no dependencies)
//	style.css   - styling
//
// All dynamic text is rendered with textContent; user content is never
// interpreted as HTML.
package web

import "embed"

// Assets holds the embedded web UI files at the root of the filesystem.
//
//go:embed index.html app.js style.css
var Assets embed.FS
