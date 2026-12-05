package server

// Themes are plain CSS files kept in <data dir>/themes/<slug>/:
//
//	theme.css   required: CSS custom properties (and any extra rules),
//	            linked after static/style.css
//	theme.json  optional: {"name", "description", "snow", "swatch",
//	            "rive_loop"} (rive_loop: the default card animation
//	            playback, see config.RiveLoops)
//	*.png …     optional images and fonts the CSS refers to
//
// The built-in themes (web/themes) are copied there on startup where a
// file is missing, so an edited built-in is never overwritten. Uploads
// from the Admin panel (a .css file, or a .zip of a theme folder) land
// there too. static/style.css carries the Default palette, so the page
// still looks right if a theme file is missing or broken.

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/web"
)

const (
	// themesDir is relative to the data folder.
	themesDir = "themes"
	// themesPath serves theme files: /themes/<slug>/<file>.
	themesPath = "/themes/"
	// MaxThemeUpload caps an uploaded .css or .zip file, and a theme's
	// files together once unpacked.
	MaxThemeUpload = 2 << 20
	// maxThemeFiles caps the files in an uploaded .zip.
	maxThemeFiles = 50
	// maxThemeJSON caps theme.json.
	maxThemeJSON = 16 << 10
	// maxThemeNameLen caps a theme's display name and description.
	maxThemeNameLen, maxThemeDescLen = 60, 200
)

// themeFileTypes are the files a theme folder may hold and serve.
var themeFileTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".json":  "application/json",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".webp":  "image/webp",
	".gif":   "image/gif",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

// builtinThemes lists the themes in web/themes; uploads can't replace them.
var builtinThemes = func() map[string]bool {
	out := map[string]bool{}
	entries, err := fs.ReadDir(web.Themes, ".")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if e.IsDir() && config.ValidThemeSlug(e.Name()) {
			out[e.Name()] = true
		}
	}
	return out
}()

// themeMeta is theme.json.
type themeMeta struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Snow        bool     `json:"snow"`
	Swatch      []string `json:"swatch"`
	// RiveLoop is the theme's default card animation playback mode (see
	// config.RiveLoops), used until one is chosen in the Admin panel.
	RiveLoop string `json:"rive_loop"`
}

// themeInfo describes an installed theme.
type themeInfo struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Builtin     bool   `json:"builtin"`
	Snow        bool   `json:"snow"` // snow by default
	// RiveLoop is the theme's default animation playback mode, "" for
	// none (then config.DefaultRiveLoop).
	RiveLoop string   `json:"rive_loop,omitempty"`
	Swatch   []string `json:"swatch,omitempty"`
	URL      string   `json:"url"` // theme.css, with ?v= so a change gets a new URL
	Version  string   `json:"-"`
}

func (s *Server) themesRoot() string { return filepath.Join(s.db.Dir(), themesDir) }

// seedThemes copies the built-in themes to <data dir>/themes, writing
// only files that don't exist yet.
func (s *Server) seedThemes() error {
	root := s.themesRoot()
	return fs.WalkDir(web.Themes, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		dst := filepath.Join(root, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := fs.ReadFile(web.Themes, p)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			return s.upgradeThemeFile(p, dst, data)
		}
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return err
		}
		s.log.Debug("seeded theme file", "path", dst)
		return f.Close()
	})
}

// shippedThemeFiles holds the SHA-256 of every earlier version of a
// built-in theme file. A file on disk that still matches one was never
// edited, so seeding replaces it with the current version; any other
// file is the admin's and is left alone. Add the old hash here whenever a
// built-in file changes.
var shippedThemeFiles = map[string][]string{
	"christmas/theme.css": {
		"5c2baae036ca8f91e8467397ae0957bbe15f5b3fbc9cfe7cee4f6ebadbad8ff2", // v1: no frosted cards
	},
}

// upgradeThemeFile replaces dst with data when dst is an unedited earlier
// version of the built-in file p.
func (s *Server) upgradeThemeFile(p, dst string, data []byte) error {
	old := shippedThemeFiles[p]
	if len(old) == 0 {
		return nil // kept as the admin left it
	}
	fi, err := os.Lstat(dst)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > MaxThemeUpload {
		return nil
	}
	cur, err := os.ReadFile(dst)
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(cur)
	if !slices.Contains(old, hex.EncodeToString(sum[:])) {
		return nil // edited: the admin's version wins
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".upgrade-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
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
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return err
	}
	s.log.Info("updated built-in theme file", "path", dst)
	return nil
}

// themeFile opens a file of a theme folder, refusing anything but a plain
// file (no symlinks, folders or devices) with an allowed name.
func (s *Server) themeFile(slug, name string) (*os.File, os.FileInfo, error) {
	if !config.ValidThemeSlug(slug) || !validThemeFileName(name) {
		return nil, nil, fs.ErrNotExist
	}
	p := filepath.Join(s.themesRoot(), slug, name)
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > MaxThemeUpload {
		return nil, nil, fs.ErrNotExist
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, err
	}
	return f, fi, nil
}

// validThemeFileName allows plain names like "theme.css" or "snow-2.png":
// letters, digits, "-", "_" and ".", not starting with "." and with an
// allowed extension. It can't contain a path.
func validThemeFileName(name string) bool {
	if name == "" || len(name) > 100 || name[0] == '.' || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	_, ok := themeFileTypes[strings.ToLower(path.Ext(name))]
	return ok
}

func fileVersion(fi os.FileInfo) string {
	return strconv.FormatInt(fi.ModTime().UnixNano(), 36) + "-" + strconv.FormatInt(fi.Size(), 36)
}

// readTheme describes the installed theme slug; false if it has no usable
// theme.css.
func (s *Server) readTheme(slug string) (themeInfo, bool) {
	f, fi, err := s.themeFile(slug, "theme.css")
	if err != nil {
		return themeInfo{}, false
	}
	f.Close()
	if fi.Size() == 0 {
		return themeInfo{}, false
	}
	v := fileVersion(fi)
	info := themeInfo{
		Slug: slug, Name: themeTitle(slug), Builtin: builtinThemes[slug],
		URL: themesPath + slug + "/theme.css?v=" + v, Version: v,
	}
	if jf, _, err := s.themeFile(slug, "theme.json"); err == nil {
		var m themeMeta
		err := json.NewDecoder(io.LimitReader(jf, maxThemeJSON)).Decode(&m)
		jf.Close()
		if err != nil {
			s.log.Warn("ignoring theme.json", "theme", slug, "err", err)
		} else {
			if n := cleanText(m.Name, maxThemeNameLen); n != "" {
				info.Name = n
			}
			info.Description = cleanText(m.Description, maxThemeDescLen)
			info.Snow = m.Snow
			if config.ValidRiveLoop(m.RiveLoop) {
				info.RiveLoop = m.RiveLoop
			}
			for _, c := range m.Swatch {
				if len(info.Swatch) < 4 && validCSSColor(c) {
					info.Swatch = append(info.Swatch, c)
				}
			}
		}
	}
	return info, true
}

// cleanText trims text and drops control characters, capping its length.
func cleanText(v string, max int) string {
	v = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(v))
	if utf8.RuneCountInString(v) > max {
		v = string([]rune(v)[:max])
	}
	return v
}

// validCSSColor accepts #rgb, #rrggbb and #rrggbbaa, for swatches.
func validCSSColor(c string) bool {
	if len(c) != 4 && len(c) != 7 && len(c) != 9 || c[0] != '#' {
		return false
	}
	for _, r := range c[1:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

// listThemes returns the installed themes: built-ins first, then the
// others by name.
func (s *Server) listThemes() []themeInfo {
	entries, _ := os.ReadDir(s.themesRoot())
	out := []themeInfo{}
	for _, e := range entries {
		if !e.IsDir() || !config.ValidThemeSlug(e.Name()) {
			continue
		}
		if info, ok := s.readTheme(e.Name()); ok {
			out = append(out, info)
		}
	}
	order := map[string]int{"default": 0, "christmas": 1, "halloween": 2}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Builtin != b.Builtin {
			return a.Builtin
		}
		if a.Builtin {
			return order[a.Slug] < order[b.Slug]
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return out
}

// activeTheme is the theme the page uses: the saved one, or Default (with
// a warning, once per missing slug) if it isn't installed. ok is false
// when not even Default is, and the page then uses style.css alone.
func (s *Server) activeTheme(slug string) (themeInfo, bool) {
	slug = firstNonEmpty(slug, config.DefaultTheme)
	if info, ok := s.readTheme(slug); ok {
		return info, true
	}
	if _, warned := s.themeWarned.LoadOrStore(slug, true); !warned {
		s.log.Warn("theme not found; using the default theme", "theme", slug, "folder", filepath.Join(s.themesRoot(), slug))
	}
	if slug != config.DefaultTheme {
		return s.readTheme(config.DefaultTheme)
	}
	return themeInfo{}, false
}

// snowOn works out whether the page shows snow: the saved setting, or
// the theme's default when it's unset.
func snowOn(cfg config.Config, theme themeInfo) bool {
	if cfg.SnowEnabled != nil {
		return *cfg.SnowEnabled
	}
	return theme.Snow
}

// snowSetting describes the saved snow setting: "on", "off" or "theme".
func snowSetting(cfg config.Config) string {
	switch {
	case cfg.SnowEnabled == nil:
		return "theme"
	case *cfg.SnowEnabled:
		return "on"
	}
	return "off"
}

// handleThemeFile serves /themes/<slug>/<file>. A URL with the file's
// current ?v= is cached for good; anything else is revalidated.
func (s *Server) handleThemeFile(w http.ResponseWriter, r *http.Request) {
	slug, name := r.PathValue("slug"), r.PathValue("file")
	f, fi, err := s.themeFile(slug, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", themeFileTypes[strings.ToLower(path.Ext(name))])
	v := fileVersion(fi)
	h.Set("ETag", `"`+v+`"`)
	if r.URL.Query().Get("v") == v {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// handleListThemes lists the installed themes for the Admin panel.
func (s *Server) handleListThemes(w http.ResponseWriter, r *http.Request) {
	cfg := s.db.Get()
	active, _ := s.activeTheme(cfg.Theme)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"themes":              s.listThemes(),
		"active":              active.Slug,
		"saved":               firstNonEmpty(cfg.Theme, config.DefaultTheme),
		"snow_enabled":        cfg.SnowEnabled,
		"rive_loop":           cfg.RiveLoop, // "" = the theme's default
		"rive_loop_in_effect": riveLoopOf(cfg, active),
		"folder":              s.themesRoot(),
		"max_size":            MaxThemeUpload,
	})
}

// themeUploadError is a problem with an upload, shown to the admin.
type themeUploadError struct {
	status int
	msg    string
}

func (e *themeUploadError) Error() string { return e.msg }

func badTheme(format string, args ...any) error {
	return &themeUploadError{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

// handleUploadTheme installs a theme from a multipart upload: "file" (a
// .css file, or a .zip of a theme folder with theme.css), and optional
// "slug" and "name". The slug defaults to one made from the file name.
// Uploading to an existing custom theme's slug replaces it; built-in
// themes can't be replaced this way (edit their files instead).
func (s *Server) handleUploadTheme(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxThemeUpload+64<<10)
	if err := r.ParseMultipartForm(MaxThemeUpload + 64<<10); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("That file is too big (at most %d MB).", MaxThemeUpload>>20))
			return
		}
		writeError(w, http.StatusBadRequest, `Expected a multipart/form-data upload with a "file" field.`)
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "No theme file was uploaded.")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxThemeUpload+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "Couldn't read the upload: "+err.Error())
		return
	}
	if len(data) > MaxThemeUpload {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("That file is too big (at most %d MB).", MaxThemeUpload>>20))
		return
	}

	s.themeMu.Lock()
	info, replaced, err := s.installTheme(hdr.Filename, r.FormValue("slug"), r.FormValue("name"), data)
	s.themeMu.Unlock()
	if err != nil {
		var te *themeUploadError
		if errors.As(err, &te) {
			writeError(w, te.status, te.msg)
			return
		}
		s.log.Error("install theme", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the theme: "+err.Error())
		return
	}
	s.log.Info("theme uploaded", "theme", info.Slug, "bytes", len(data), "replaced", replaced)
	writeJSON(w, http.StatusOK, map[string]any{"theme": info, "replaced": replaced})
}

// installTheme checks an uploaded .css or .zip and installs it as a theme
// folder, atomically: the new folder is built next to the others and
// renamed into place.
func (s *Server) installTheme(filename, slug, name string, data []byte) (themeInfo, bool, error) {
	base := filepath.Base(strings.ReplaceAll(filename, `\`, "/"))
	ext := strings.ToLower(filepath.Ext(base))
	if ext != ".css" && ext != ".zip" {
		return themeInfo{}, false, badTheme("Choose a .css file, or a .zip of a theme folder with theme.css in it.")
	}
	if len(data) == 0 {
		return themeInfo{}, false, badTheme("That file is empty.")
	}
	slug = strings.TrimSpace(slug)
	if slug == "" {
		slug = themeSlug(strings.TrimSuffix(base, filepath.Ext(base)))
	}
	if !config.ValidThemeSlug(slug) {
		return themeInfo{}, false, badTheme("Theme names (slugs) use lower-case letters, digits, - and _, up to %d characters.", config.MaxThemeSlugLen)
	}
	if builtinThemes[slug] {
		return themeInfo{}, false, &themeUploadError{http.StatusConflict,
			fmt.Sprintf("%q is a built-in theme and can't be replaced by an upload. Choose another name, or edit its files in %s.", slug, filepath.Join(s.themesRoot(), slug))}
	}

	files := map[string][]byte{}
	if ext == ".css" {
		files["theme.css"] = data
	} else {
		var err error
		if files, err = unzipTheme(data); err != nil {
			return themeInfo{}, false, err
		}
	}
	if err := checkThemeCSS(files["theme.css"]); err != nil {
		return themeInfo{}, false, err
	}
	meta := themeMeta{}
	if j, ok := files["theme.json"]; ok {
		if err := json.Unmarshal(j, &meta); err != nil {
			return themeInfo{}, false, badTheme("theme.json isn't valid JSON: %v", err)
		}
	}
	if n := cleanText(name, maxThemeNameLen); n != "" {
		meta.Name = n
	}
	if meta.Name == "" {
		meta.Name = themeTitle(slug)
	}
	j, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return themeInfo{}, false, err
	}
	files["theme.json"] = append(j, '\n')

	root := s.themesRoot()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return themeInfo{}, false, err
	}
	tmp, err := os.MkdirTemp(root, ".upload-")
	if err != nil {
		return themeInfo{}, false, err
	}
	defer os.RemoveAll(tmp) // no-op once renamed
	for n, b := range files {
		// Names were checked; this is the Zip Slip guard all the same.
		dst := filepath.Join(tmp, n)
		if rel, err := filepath.Rel(tmp, dst); err != nil || rel != n {
			return themeInfo{}, false, badTheme("%q isn't a plain file name.", n)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return themeInfo{}, false, err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return themeInfo{}, false, err
	}
	target := filepath.Join(root, slug)
	replaced := false
	if fi, err := os.Lstat(target); err == nil {
		if !fi.IsDir() {
			return themeInfo{}, false, &themeUploadError{http.StatusConflict, fmt.Sprintf("%s exists and isn't a folder.", target)}
		}
		old := filepath.Join(root, ".old-"+slug+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
		if err := os.Rename(target, old); err != nil {
			return themeInfo{}, false, err
		}
		defer os.RemoveAll(old)
		if err := os.Rename(tmp, target); err != nil {
			os.Rename(old, target) // put the previous version back
			return themeInfo{}, false, err
		}
		replaced = true
	} else if err := os.Rename(tmp, target); err != nil {
		return themeInfo{}, false, err
	}
	info, ok := s.readTheme(slug)
	if !ok {
		return themeInfo{}, false, errors.New("the theme was saved but can't be read back")
	}
	return info, replaced, nil
}

// themeSlug makes a slug from a file name: "My Theme (v2)" → "my-theme-v2".
func themeSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-_")
	if len(slug) > config.MaxThemeSlugLen {
		slug = strings.TrimRight(slug[:config.MaxThemeSlugLen], "-_")
	}
	if slug == "" {
		slug = "custom"
	}
	return slug
}

// checkThemeCSS refuses CSS that's empty, binary or not UTF-8.
func checkThemeCSS(css []byte) error {
	switch {
	case css == nil:
		return badTheme("The .zip has no theme.css. Put theme.css at the top of the archive (or in a single folder).")
	case len(bytes.TrimSpace(css)) == 0:
		return badTheme("theme.css is empty.")
	case bytes.IndexByte(css, 0) >= 0 || !utf8.Valid(css):
		return badTheme("theme.css isn't a text file (it must be UTF-8 CSS).")
	}
	return nil
}

// unzipTheme reads a theme folder from a .zip. Entries must be plain
// files with allowed names, either at the top or all inside one folder
// (as when zipping the folder itself); anything that would land outside
// the theme folder ("..", absolute paths, backslashes, nested folders) is
// refused. macOS's __MACOSX folder and hidden files are skipped.
func unzipTheme(data []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, badTheme("That .zip can't be read: %v", err)
	}
	type entry struct {
		parts []string
		f     *zip.File
	}
	var entries []entry
	for _, f := range zr.File {
		n := f.Name
		if strings.Contains(n, `\`) || strings.HasPrefix(n, "/") || filepath.IsAbs(n) || strings.Contains(n, ":") {
			return nil, badTheme("The .zip has an unsafe path: %q.", n)
		}
		parts := strings.Split(strings.TrimSuffix(n, "/"), "/")
		for _, p := range parts {
			if p == ".." || p == "." || p == "" {
				return nil, badTheme("The .zip has an unsafe path: %q.", n)
			}
		}
		if parts[0] == "__MACOSX" || strings.HasPrefix(parts[len(parts)-1], ".") {
			continue
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() {
			return nil, badTheme("The .zip has %q, which isn't a plain file.", n)
		}
		entries = append(entries, entry{parts, f})
	}
	if len(entries) > maxThemeFiles {
		return nil, badTheme("The .zip has %d files; a theme can have at most %d.", len(entries), maxThemeFiles)
	}
	// One shared top folder is dropped.
	strip := 0
	if len(entries) > 0 && len(entries[0].parts) == 2 {
		strip = 1
		for _, e := range entries {
			if len(e.parts) != 2 || e.parts[0] != entries[0].parts[0] {
				strip = 0
				break
			}
		}
	}
	out := map[string][]byte{}
	total := 0
	for _, e := range entries {
		parts := e.parts[strip:]
		if len(parts) != 1 {
			return nil, badTheme("The .zip has %q in a subfolder; keep every file next to theme.css.", e.f.Name)
		}
		name := parts[0]
		if !validThemeFileName(name) {
			return nil, badTheme("The .zip has %q; themes can only hold .css, .json, images (PNG, JPEG, WebP, GIF) and fonts (WOFF, WOFF2) with plain names.", e.f.Name)
		}
		rc, err := e.f.Open()
		if err != nil {
			return nil, badTheme("Couldn't read %q from the .zip: %v", e.f.Name, err)
		}
		// Sizes in the archive can lie; count what's actually read.
		b, err := io.ReadAll(io.LimitReader(rc, int64(MaxThemeUpload-total+1)))
		rc.Close()
		if err != nil {
			return nil, badTheme("Couldn't read %q from the .zip: %v", e.f.Name, err)
		}
		total += len(b)
		if total > MaxThemeUpload {
			return nil, &themeUploadError{http.StatusRequestEntityTooLarge, fmt.Sprintf("The theme is too big once unpacked (at most %d MB).", MaxThemeUpload>>20)}
		}
		if _, dup := out[name]; dup {
			return nil, badTheme("The .zip has %q twice.", name)
		}
		out[name] = b
	}
	return out, nil
}
