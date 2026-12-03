// Package server serves the dashboard UI, a JSON API and a health check.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/service"
	"github.com/novapixel1010/outpost-hub/web"
)

// Dashboarder produces the data to render and saves layout edits.
type Dashboarder interface {
	Dashboard(ctx context.Context) service.Dashboard
	Editor(ctx context.Context) service.Editor
	SaveLayout(ctx context.Context, l service.Layout) error
}

// Server is the HTTP front end.
type Server struct {
	dash    Dashboarder
	store   *config.Store
	version string
	log     *slog.Logger
	tmpl    *template.Template
	mux     *http.ServeMux
}

// New wires routes and parses the embedded templates.
func New(dash Dashboarder, store *config.Store, version string, log *slog.Logger) (*Server, error) {
	s := &Server{dash: dash, store: store, version: version, log: log, mux: http.NewServeMux()}
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"iconURL": s.iconURL,
		"initial": initial,
		"slug":    slug,
	}).ParseFS(web.Templates, "*.html")
	if err != nil {
		return nil, err
	}
	s.tmpl = tmpl

	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /api/services", s.handleAPI)
	s.mux.HandleFunc("GET /api/layout", s.handleGetLayout)
	s.mux.HandleFunc("PUT /api/layout", s.handlePutLayout)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	static := http.StripPrefix("/static/", http.FileServerFS(web.Static))
	s.mux.Handle("GET /static/", cacheFor(time.Hour, static))
	return s, nil
}

// ServeHTTP applies common headers and logs requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy",
		"default-src 'self'; img-src 'self' https: http: data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	start := time.Now()
	rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	s.mux.ServeHTTP(rw, r)
	if r.URL.Path != "/healthz" {
		s.log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", rw.status, "dur", time.Since(start))
	}
}

type pageData struct {
	service.Dashboard
	Version    string
	ConfigPath string
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	d := s.dash.Dashboard(r.Context())
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "index.html", pageData{d, s.version, s.store.Path()}); err != nil {
		s.log.Error("render index", "err", err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	d := s.dash.Dashboard(r.Context())
	for gi := range d.Groups {
		s.resolveIcons(d.Groups[gi].Services)
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) resolveIcons(items []service.Item) {
	for i := range items {
		items[i].Icon = string(s.iconURL(items[i].Icon))
	}
}

func (s *Server) handleGetLayout(w http.ResponseWriter, r *http.Request) {
	ed := s.dash.Editor(r.Context())
	for gi := range ed.Groups {
		s.resolveIcons(ed.Groups[gi].Services)
	}
	s.resolveIcons(ed.Hidden)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ed)
}

const maxLayoutBody = 1 << 20

func (s *Server) handlePutLayout(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var l service.Layout
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLayoutBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	err := s.dash.SaveLayout(r.Context(), l)
	switch {
	case err == nil:
		s.log.Info("layout saved", "path", s.store.Path(), "groups", len(l.Groups), "hidden", len(l.Hidden), "renames", len(l.Renames))
		writeJSON(w, http.StatusOK, map[string]string{"status": "saved", "version": s.store.Version()})
	case errors.Is(err, config.ErrConflict):
		writeError(w, http.StatusConflict, "config.toml was changed somewhere else after you started editing. Reload the page to get the latest version, then make your changes again.")
	case errors.Is(err, service.ErrInvalidLayout):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.log.Error("save layout", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save config.toml: "+err.Error())
	}
}

// checkSameOrigin rejects writes started by other websites. There is no
// login, so this is what stops a page elsewhere from posting to the
// dashboard through a family member's browser.
func checkSameOrigin(r *http.Request) error {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return errors.New("cross-site request refused")
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return errors.New("cross-origin request refused")
		}
	}
	return nil
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": s.version})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

var iconName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// iconURL resolves a configured icon value:
//   - absolute http(s) URLs and site-relative paths are used as-is;
//   - a name matching a bundled icon (web/static/icons/<name>.svg) uses it;
//   - other names load <icon_base_url>/<name>.svg (or the given extension);
//   - anything else yields "" and the card shows a letter badge.
func (s *Server) iconURL(icon string) template.URL {
	icon = strings.TrimSpace(icon)
	switch {
	case icon == "":
		return ""
	case strings.HasPrefix(icon, "https://"), strings.HasPrefix(icon, "http://"):
		return template.URL(icon)
	case strings.HasPrefix(icon, "/") && !strings.HasPrefix(icon, "//"):
		return template.URL(icon)
	}
	name := strings.ToLower(icon)
	if !iconName.MatchString(name) {
		return ""
	}
	file := name
	if path.Ext(file) == "" {
		file += ".svg"
	}
	if _, err := fs.Stat(web.Static, "icons/"+file); err == nil {
		return template.URL("/static/icons/" + file)
	}
	base := strings.TrimRight(s.store.Get().Defaults.IconBaseURL, "/")
	if base == "" {
		return ""
	}
	if ext := path.Ext(file); ext != ".svg" {
		// Dashboard-icons keeps rasters in per-format folders, e.g. png/plex.png.
		base = strings.TrimSuffix(base, "/svg") + "/" + strings.TrimPrefix(ext, ".")
	}
	return template.URL(base + "/" + file)
}

func initial(name string) string {
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r))
		}
	}
	if r, _ := utf8.DecodeRuneInString(name); r != utf8.RuneError {
		return string(r)
	}
	return "?"
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

func cacheFor(d time.Duration, h http.Handler) http.Handler {
	v := "public, max-age=" + itoa(int(d.Seconds()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", v)
		h.ServeHTTP(w, r)
	})
}

func itoa(n int) string { return strconv.Itoa(n) }

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}
