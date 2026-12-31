// Package web embeds the frontend assets; the server is one binary.
package web

import "embed"

//go:embed index.html support.html style.css app.js postmortem.html static seo blog
var FS embed.FS
