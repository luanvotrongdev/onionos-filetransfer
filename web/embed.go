// Package web holds the page served to the PC's browser. It is plain HTML,
// CSS and JavaScript with no build step, embedded into the binary.
package web

import "embed"

//go:embed index.html style.css app.js
var FS embed.FS
