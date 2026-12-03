// Package web holds the dashboard's HTML templates and static assets,
// embedded so the server ships as a single binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed templates static
var embedded embed.FS

// Templates is the html/template source tree.
var Templates = mustSub("templates")

// Static is served under /static/.
var Static = mustSub("static")

func mustSub(dir string) fs.FS {
	sub, err := fs.Sub(embedded, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
