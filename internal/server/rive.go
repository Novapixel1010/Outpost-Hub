package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/novapixel1010/outpost-hub/web"
)

// The animated header badge. Its files are only requested by
// static/motion.js, which the page includes only while animations are
// enabled in the Admin panel and the visitor hasn't turned them off.
const (
	// riveRuntimePath is versioned, so its files can be cached forever.
	riveRuntimePath = "/rive/canvas-lite-" + web.RiveRuntimeVersion + "/"
	// riveBadgePath serves <data dir>/assets/badge.riv if it exists, or
	// else the built-in badge.
	riveBadgePath = "/rive/badge.riv"
	// customBadge is relative to the data folder.
	customBadge = "assets/badge.riv"
	// maxCustomBadge caps a custom .riv file.
	maxCustomBadge = 16 << 20
)

// riveRuntimeFiles are the files of web/rive/runtime that are served.
var riveRuntimeFiles = map[string]bool{
	"rive.js":            true,
	"rive.wasm":          true,
	"rive_fallback.wasm": true,
	"LICENSE":            true,
}

// riveSettings is what the page needs to load the animation; nil when
// animations are off, so the page has no trace of them.
type riveSettings struct {
	Runtime      string
	Wasm         string
	WasmFallback string
	Badge        string
}

func (s *Server) riveSettings() *riveSettings {
	if !s.db.Get().EnableRive {
		return nil
	}
	return &riveSettings{
		Runtime:      riveRuntimePath + "rive.js",
		Wasm:         riveRuntimePath + "rive.wasm",
		WasmFallback: riveRuntimePath + "rive_fallback.wasm",
		Badge:        riveBadgePath,
	}
}

// handleRiveRuntime serves the vendored Rive web runtime.
func (s *Server) handleRiveRuntime(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if !riveRuntimeFiles[name] {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(web.Rive, "runtime/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	switch filepath.Ext(name) {
	case ".js":
		h.Set("Content-Type", "text/javascript; charset=utf-8")
	case ".wasm":
		// Needed for WebAssembly.instantiateStreaming.
		h.Set("Content-Type", "application/wasm")
	default:
		h.Set("Content-Type", "text/plain; charset=utf-8")
	}
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

// builtinBadge is the embedded default badge and its ETag.
var builtinBadge, builtinBadgeETag = func() ([]byte, string) {
	data, err := fs.ReadFile(web.Rive, "outpost.riv")
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return data, `"` + hex.EncodeToString(sum[:8]) + `"`
}()

// handleRiveBadge serves the badge animation: the admin's own
// <data dir>/assets/badge.riv if there is one, else the built-in one.
// Browsers revalidate it on each load (a cheap 304), so replacing the
// custom file shows up without a restart.
func (s *Server) handleRiveBadge(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "no-cache")
	if f, fi, ok := s.openCustomBadge(); ok {
		defer f.Close()
		h.Set("ETag", `"`+strconv.FormatInt(fi.ModTime().UnixNano(), 36)+"-"+strconv.FormatInt(fi.Size(), 36)+`"`)
		http.ServeContent(w, r, "badge.riv", fi.ModTime(), f)
		return
	}
	h.Set("ETag", builtinBadgeETag)
	http.ServeContent(w, r, "badge.riv", time.Time{}, bytes.NewReader(builtinBadge))
}

// openCustomBadge opens <data dir>/assets/badge.riv if it's a regular
// file of a sensible size.
func (s *Server) openCustomBadge() (*os.File, os.FileInfo, bool) {
	f, err := os.Open(filepath.Join(s.db.Dir(), customBadge))
	if err != nil {
		return nil, nil, false
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > maxCustomBadge {
		if err == nil && fi.Mode().IsRegular() && fi.Size() > maxCustomBadge {
			s.log.Warn("ignoring the custom badge: it's too big", "path", f.Name(), "bytes", fi.Size(), "max", maxCustomBadge)
		}
		f.Close()
		return nil, nil, false
	}
	return f, fi, true
}
