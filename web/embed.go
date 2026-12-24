// Package web is the control plane's page. It has no build step and no dependencies.
package web

import "embed"

// Files are served as they are.
//
//go:embed index.html style.css favicon.svg icon.png manifest.json app.js chart.js dom.js logic.js
var Files embed.FS
