// Package web holds the dashboard's HTML templates and static assets,
// embedded so the server ships as a single binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed templates static rive themes
var embedded embed.FS

// Templates is the html/template source tree.
var Templates = mustSub("templates")

// Static is served under /static/.
var Static = mustSub("static")

// Rive holds the optional header animation: the default badge
// (outpost.riv, made by tools/rivgen) and the Rive web runtime in
// runtime/, the unmodified files of the npm package
// @rive-app/canvas-lite at RiveRuntimeVersion.
var Rive = mustSub("rive")

// Themes holds the built-in themes (default, christmas, halloween), one
// folder each with theme.css and theme.json. They're copied to
// <data dir>/themes on startup where missing, and served from there.
var Themes = mustSub("themes")

// RiveRuntimeVersion is the vendored @rive-app/canvas-lite version.
const RiveRuntimeVersion = "2.57.1"

func mustSub(dir string) fs.FS {
	sub, err := fs.Sub(embedded, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
