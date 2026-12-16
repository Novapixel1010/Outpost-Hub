package server

// Rive animations: the header badge (a Rive "theme pack") and per-card
// animations. Nothing here is needed for the dashboard to work: the page
// only references these files while Rive is enabled in the Admin panel's
// Theme tab, and static/motion.js only fetches them if the visitor allows
// motion.
//
// HOW TO SWAP A CARD ANIMATION
//
//   - In Edit mode, click a card's ✨ button and pick a built-in animation
//     or upload a .riv file. Uploads go to <data dir>/rive/<name>.riv
//     (/data/rive in Docker) and are referenced as "custom:<name>.riv".
//   - Or replace that file directly: uploading (or copying in) a file with
//     the same name swaps the animation everywhere it's used. Its URL
//     carries ?v=<modified time and size>, so browsers fetch the new one
//     on the next load.
//   - Built-in animations live in web/rive/cards/ and are made by
//     tools/rivgen.
//
// A card animation plays the file's state machine "card" (or its first
// one) and sets its bool input "active" while the card is hovered or
// focused, or all the time (see config.RiveTriggers).

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/service"
	"github.com/novapixel1010/outpost-hub/web"
)

const (
	// riveRuntimePath is versioned, so its files can be cached forever.
	riveRuntimePath = "/rive/canvas-lite-" + web.RiveRuntimeVersion + "/"
	// riveBadgePath serves the header badge of the selected Rive theme, or
	// <data dir>/assets/badge.riv if it exists.
	riveBadgePath = "/rive/badge.riv"
	// customBadge is relative to the data folder.
	customBadge = "assets/badge.riv"
	// riveCardsPath serves built-in card animations (web/rive/cards).
	riveCardsPath = "/rive/cards/"
	// riveCustomPath serves uploaded card animations (<data dir>/rive).
	riveCustomPath = "/rive/custom/"
	// customRiveDir is relative to the data folder.
	customRiveDir = "rive"
	// MaxRiveUpload caps an uploaded .riv file (and a custom badge).
	MaxRiveUpload = 8 << 20
)

// riveRuntimeFiles are the files of web/rive/runtime that are served.
var riveRuntimeFiles = map[string]bool{
	"rive.js":            true,
	"rive.wasm":          true,
	"rive_fallback.wasm": true,
	"LICENSE":            true,
}

// riveBadges maps a Rive theme to its header badge in web/rive; "none"
// has no badge.
var riveBadges = map[string]string{
	"default":   "outpost.riv",
	"halloween": "outpost-halloween.riv",
}

// riveSettings is what the page needs to load animations; nil when Rive
// is off or nothing on the page is animated, so the page has no trace of
// Rive.
type riveSettings struct {
	Runtime      string
	Wasm         string
	WasmFallback string
	// Badge is the header badge URL, "" when the Rive theme is "none".
	Badge string
}

// cardRive is one card's animation, as the page needs it.
type cardRive struct {
	URL string
	// Loop is the effective playback mode (see config.CardRiveLoops).
	Loop string
	// State is the state machine to play.
	State string
}

// riveLoopOf is the theme-level playback mode in effect: the Admin
// panel's choice, else the theme's theme.json "rive_loop", else
// config.DefaultRiveLoop.
func riveLoopOf(cfg config.Config, theme themeInfo) string {
	if config.ValidRiveLoop(cfg.RiveLoop) {
		return cfg.RiveLoop
	}
	if config.ValidRiveLoop(theme.RiveLoop) {
		return theme.RiveLoop
	}
	return config.DefaultRiveLoop
}

// pageRive works out the page's Rive settings and the animated cards.
// Each card's own playback mode wins over the theme-level one; a card
// whose animation is off, or whose file is missing or broken, gets
// nothing and shows its normal icon.
func (s *Server) pageRive(cfg config.Config, theme themeInfo, d service.Dashboard) (*riveSettings, map[string]*cardRive) {
	if !cfg.EnableRive {
		return nil, nil
	}
	themeLoop := riveLoopOf(cfg, theme)
	cards := map[string]*cardRive{}
	for _, g := range d.Groups {
		for _, it := range g.Services {
			r := it.CardRive()
			loop := r.EffectiveLoop(themeLoop)
			if loop == "" {
				continue
			}
			if url, ok := s.riveAssetURL(r.Asset); ok {
				cards[it.Host] = &cardRive{URL: url, Loop: loop, State: firstNonEmpty(r.State, config.DefaultRiveState)}
			}
		}
	}
	badge := ""
	if _, ok := riveBadges[cfg.RiveTheme]; ok {
		badge = riveBadgePath
	}
	if badge == "" && len(cards) == 0 {
		return nil, nil
	}
	return &riveSettings{
		Runtime:      riveRuntimePath + "rive.js",
		Wasm:         riveRuntimePath + "rive.wasm",
		WasmFallback: riveRuntimePath + "rive_fallback.wasm",
		Badge:        badge,
	}, cards
}

// themeTitle is a theme's display name: "halloween" → "Halloween".
func themeTitle(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// riveLoopLabel describes a playback mode in the Admin panel.
func riveLoopLabel(mode string) string {
	switch mode {
	case config.RiveLoopVisible:
		return "While on screen (recommended)"
	case config.RiveLoopAlways:
		return "Always, even off screen"
	case config.RiveLoopHover:
		return "On hover or focus"
	case config.RiveLoopFocus:
		return "On keyboard focus only"
	case config.RiveLoopDisabled:
		return "Off for every card"
	}
	return mode
}

// riveThemeLabel describes a Rive theme in the Theme tab.
func riveThemeLabel(name string) string {
	switch name {
	case "none":
		return "None (no header animation)"
	case "default":
		return "Default (blue badge)"
	}
	return themeTitle(name) + " badge"
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// riveAsset is a resolved card animation file.
type riveAsset struct {
	Ref     string // "movie-watcher.riv" or "custom:my-file.riv"
	Name    string // the file name
	URL     string // with ?v= so a changed file gets a new URL
	Version string
	Custom  bool
	Size    int64
	ModTime time.Time
}

// builtinCards are the embedded card animations and their versions.
var builtinCards = func() map[string]string {
	out := map[string]string{}
	entries, err := fs.ReadDir(web.Rive, "cards")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if !config.ValidRiveFileName(e.Name()) {
			continue
		}
		data, err := fs.ReadFile(web.Rive, "cards/"+e.Name())
		if err != nil {
			panic(err)
		}
		out[e.Name()] = shortHash(data)
	}
	return out
}()

func shortHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:6])
}

// resolveRive finds the file a card animation reference names.
func (s *Server) resolveRive(ref string) (riveAsset, bool) {
	ref, err := config.CleanRiveAsset(ref)
	if err != nil || ref == "" {
		return riveAsset{}, false
	}
	if name, ok := strings.CutPrefix(ref, config.RiveCustomPrefix); ok {
		fi, err := os.Stat(s.customRivePath(name))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > MaxRiveUpload {
			return riveAsset{}, false
		}
		v := strconv.FormatInt(fi.ModTime().UnixNano(), 36) + "-" + strconv.FormatInt(fi.Size(), 36)
		return riveAsset{Ref: ref, Name: name, URL: riveCustomPath + name + "?v=" + v, Version: v,
			Custom: true, Size: fi.Size(), ModTime: fi.ModTime()}, true
	}
	v, ok := builtinCards[ref]
	if !ok {
		return riveAsset{}, false
	}
	return riveAsset{Ref: ref, Name: ref, URL: riveCardsPath + ref + "?v=" + v, Version: v}, true
}

// riveAssetURL returns the URL of a card animation reference.
func (s *Server) riveAssetURL(ref string) (string, bool) {
	a, ok := s.resolveRive(ref)
	return a.URL, ok
}

// riveAssetExists checks references saved from Edit mode.
func (s *Server) riveAssetExists(ref string) bool {
	_, ok := s.resolveRive(ref)
	return ok
}

// customRivePath is where an uploaded animation named name (already
// checked with config.ValidRiveFileName) is kept.
func (s *Server) customRivePath(name string) string {
	return filepath.Join(s.db.Dir(), customRiveDir, filepath.Base(name))
}

// setRiveCaching lets browsers keep a versioned URL forever; anything
// else is revalidated.
func setRiveCaching(w http.ResponseWriter, r *http.Request, version string) {
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("ETag", `"`+version+`"`)
	if r.URL.Query().Get("v") == version {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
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
	switch path.Ext(name) {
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

// handleRiveBadge serves the header badge: the admin's own
// <data dir>/assets/badge.riv if there is one, else the selected Rive
// theme's. Browsers revalidate it on each load (a cheap 304), so a new
// file or theme shows up without a restart.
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
	name := riveBadges[s.db.Get().RiveTheme]
	if name == "" {
		name = riveBadges[config.DefaultRiveTheme]
	}
	data, err := fs.ReadFile(web.Rive, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h.Set("ETag", `"`+shortHash(data)+`"`)
	http.ServeContent(w, r, "badge.riv", time.Time{}, bytes.NewReader(data))
}

// openCustomBadge opens <data dir>/assets/badge.riv if it's a regular
// file of a sensible size.
func (s *Server) openCustomBadge() (*os.File, os.FileInfo, bool) {
	f, err := os.Open(filepath.Join(s.db.Dir(), customBadge))
	if err != nil {
		return nil, nil, false
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > MaxRiveUpload {
		if err == nil && fi.Mode().IsRegular() && fi.Size() > MaxRiveUpload {
			s.log.Warn("ignoring the custom badge: it's too big", "path", f.Name(), "bytes", fi.Size(), "max", MaxRiveUpload)
		}
		f.Close()
		return nil, nil, false
	}
	return f, fi, true
}

// handleRiveCard serves a built-in card animation.
func (s *Server) handleRiveCard(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	v, ok := builtinCards[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(web.Rive, "cards/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	setRiveCaching(w, r, v)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

// handleRiveCustom serves an uploaded card animation. Only plain file
// names ending in .riv are accepted, so nothing outside <data dir>/rive
// can be reached.
func (s *Server) handleRiveCustom(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !config.ValidRiveFileName(name) || filepath.Base(name) != name {
		http.NotFound(w, r)
		return
	}
	a, ok := s.resolveRive(config.RiveCustomPrefix + name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(s.customRivePath(name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	setRiveCaching(w, r, a.Version)
	http.ServeContent(w, r, name, a.ModTime, f)
}

// riveAssetJSON describes an animation for Edit mode's picker.
type riveAssetJSON struct {
	Asset    string `json:"asset"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Custom   bool   `json:"custom"`
	Bytes    int64  `json:"bytes,omitempty"`
	Modified string `json:"modified,omitempty"`
}

func assetJSON(a riveAsset) riveAssetJSON {
	j := riveAssetJSON{Asset: a.Ref, Name: a.Name, URL: a.URL, Custom: a.Custom}
	if a.Custom {
		j.Bytes = a.Size
		j.Modified = a.ModTime.UTC().Format(time.RFC3339)
	}
	return j
}

// handleListRive lists the card animations to choose from: the built-in
// ones and those uploaded to <data dir>/rive.
func (s *Server) handleListRive(w http.ResponseWriter, r *http.Request) {
	list := []riveAssetJSON{}
	names := make([]string, 0, len(builtinCards))
	for n := range builtinCards {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if a, ok := s.resolveRive(n); ok {
			list = append(list, assetJSON(a))
		}
	}
	entries, _ := os.ReadDir(filepath.Join(s.db.Dir(), customRiveDir))
	for _, e := range entries {
		if !config.ValidRiveFileName(e.Name()) {
			continue
		}
		if a, ok := s.resolveRive(config.RiveCustomPrefix + e.Name()); ok {
			list = append(list, assetJSON(a))
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"assets": list,
		// Where uploads are kept, for the editor's hint.
		"folder":   filepath.Join(s.db.Dir(), customRiveDir),
		"max_size": MaxRiveUpload,
		"loops":    config.CardRiveLoops,
	})
}

// handleUploadRive stores an uploaded card animation (multipart field
// "file") as <data dir>/rive/<name>.riv, the name made from the file's
// name. Uploading a file with the same name replaces it, which swaps the
// animation on every card that uses it.
func (s *Server) handleUploadRive(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRiveUpload+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, `expected a multipart/form-data upload with a "file" field`)
		return
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			writeError(w, http.StatusBadRequest, "No .riv file was uploaded.")
			return
		}
		if err != nil {
			s.riveReadError(w, err)
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		defer part.Close()
		name, err := riveFileName(part.FileName())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		data, err := io.ReadAll(io.LimitReader(part, MaxRiveUpload+1))
		if err != nil {
			s.riveReadError(w, err)
			return
		}
		switch {
		case len(data) == 0:
			writeError(w, http.StatusBadRequest, "That file is empty.")
			return
		case len(data) > MaxRiveUpload:
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("That file is too big (at most %d MB).", MaxRiveUpload>>20))
			return
		case !bytes.HasPrefix(data, []byte("RIVE")) || len(data) < 5:
			writeError(w, http.StatusBadRequest, "That isn't a Rive file: export it from Rive as a .riv runtime file.")
			return
		case data[4] != 7:
			writeError(w, http.StatusBadRequest, fmt.Sprintf("That Rive file uses format version %d; this runtime reads version 7. Export it again from a current Rive editor.", data[4]))
			return
		}
		_, replaced := s.resolveRive(config.RiveCustomPrefix + name)
		if err := s.saveCustomRive(name, data); err != nil {
			s.log.Error("save rive upload", "err", err)
			writeError(w, http.StatusInternalServerError, "Couldn't save the file: "+err.Error())
			return
		}
		a, _ := s.resolveRive(config.RiveCustomPrefix + name)
		s.log.Info("rive animation uploaded", "file", name, "bytes", len(data), "replaced", replaced)
		res := assetJSON(a)
		writeJSON(w, http.StatusOK, map[string]any{"asset": res, "replaced": replaced})
		return
	}
}

func (s *Server) riveReadError(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("That file is too big (at most %d MB).", MaxRiveUpload>>20))
		return
	}
	writeError(w, http.StatusBadRequest, "Couldn't read the upload: "+err.Error())
}

// riveFileName makes a safe file name from an uploaded file's name:
// "Movie Watcher (v2).riv" becomes "movie-watcher-v2.riv".
func riveFileName(upload string) (string, error) {
	base := filepath.Base(strings.ReplaceAll(upload, `\`, "/"))
	stem, ok := strings.CutSuffix(strings.ToLower(base), ".riv")
	if !ok {
		return "", errors.New("Choose a .riv file (exported from Rive).")
	}
	var b strings.Builder
	dash := false
	for _, r := range stem {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
			dash = false
		case unicode.IsSpace(r) || unicode.IsPunct(r) || r == '-':
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	name := strings.Trim(b.String(), "-_")
	if len(name) > config.MaxRiveNameLen {
		name = strings.TrimRight(name[:config.MaxRiveNameLen], "-_")
	}
	if name == "" {
		name = "animation"
	}
	name += ".riv"
	if !config.ValidRiveFileName(name) {
		return "", errors.New("Rename the file using letters, digits and dashes, then try again.")
	}
	return name, nil
}

// saveCustomRive writes data to <data dir>/rive/name atomically, so a
// visitor never gets half a file.
func (s *Server) saveCustomRive(name string, data []byte) error {
	dir := filepath.Join(s.db.Dir(), customRiveDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*.riv")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.customRivePath(name))
}
