// Package server serves the dashboard UI, a JSON API and a health check.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/addons"
	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/beaconcal"
	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/donetick"
	"github.com/novapixel1010/outpost-hub/internal/icons"
	"github.com/novapixel1010/outpost-hub/internal/linkding"
	"github.com/novapixel1010/outpost-hub/internal/service"
	"github.com/novapixel1010/outpost-hub/internal/store"
	"github.com/novapixel1010/outpost-hub/web"
)

// Dashboarder produces the data to render and saves layout edits.
type Dashboarder interface {
	Dashboard(ctx context.Context) service.Dashboard
	Editor(ctx context.Context) service.Editor
	SaveLayout(ctx context.Context, l service.Layout) error
	// Custom cards (see cards.go).
	Cards() []service.Item
	CardByID(id string) (service.Item, bool)
	CreateCard(ctx context.Context, in service.CardInput) (string, error)
	UpdateCard(ctx context.Context, id string, in service.CardInput) error
	DeleteCard(ctx context.Context, id, version string) error
	// The Tabs add-on (see tabs.go).
	Tabs(ctx context.Context) service.TabsView
	SaveTabs(ctx context.Context, in service.TabsInput) error
}

// Server is the HTTP front end.
type Server struct {
	dash    Dashboarder
	db      *store.DB
	cfg     *config.Store
	icons   *icons.Store
	auth    *auth.Authenticator
	version string
	log     *slog.Logger
	// pwSource names where the admin password is set outside the app, or
	// returns "" when it's kept in the database (set up and changed in
	// the browser). nil means outside the app.
	pwSource func() string
	caddy    CaddyClient // nil disables the Caddy connection endpoints
	tmpl     *template.Template
	mux      *http.ServeMux
	// themeWarned remembers missing themes already logged.
	themeWarned sync.Map
	themeMu     sync.Mutex // one theme upload at a time
	// weather feeds the header's weather slot; nil (the default) leaves
	// it out. See SetWeather and internal/addons.
	weather addons.WeatherProvider
	// donetick caches the Donetick add-on's top tasks.
	donetick *donetick.Cache
	// calendar caches the months the Time & Date calendar shows.
	calendar *beaconcal.Cache
	// linkding caches Linkding bookmark searches.
	linkding *linkding.Cache
	// big is the /big-screen wall display (see bigscreen.go).
	big *bigScreen
}

// New wires routes and parses the embedded templates. db holds the
// dashboard state and cfg is config.toml. iconStore may be nil, which
// disables icon uploads. Every route that changes anything, the editor's
// data and backups require signing in through authn.
func New(dash Dashboarder, db *store.DB, cfg *config.Store, iconStore *icons.Store, authn *auth.Authenticator, version string, log *slog.Logger) (*Server, error) {
	s := &Server{dash: dash, db: db, cfg: cfg, icons: iconStore, auth: authn, version: version, log: log, mux: http.NewServeMux()}
	s.donetick = donetick.NewCache(&http.Client{Timeout: donetick.Timeout})
	s.donetick.OnError = func(base string, err error) {
		s.log.Warn("donetick: couldn't load tasks", "url", base, "err", err)
	}
	s.big = newBigScreen(func(base string, err error) {
		s.log.Warn("big screen: couldn't load Donetick tasks", "url", base, "err", err)
	})
	s.linkding = linkding.NewCache(&http.Client{Timeout: linkding.Timeout})
	s.linkding.OnError = func(base string, err error) {
		s.log.Warn("linkding: search failed", "url", base, "err", err)
	}
	s.calendar = beaconcal.NewCache(&http.Client{Timeout: beaconcal.Timeout})
	s.calendar.OnError = func(base string, err error) {
		s.log.Warn("beaconcal: couldn't load events", append([]any{"url", base}, beaconcal.LogAttrs(err)...)...)
	}
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"iconURL":        s.iconURL,
		"initial":        initial,
		"slug":           slug,
		"title":          themeTitle,
		"riveThemeLabel": riveThemeLabel,
		"riveLoopLabel":  riveLoopLabel,
	}).ParseFS(web.Templates, "*.html")
	if err != nil {
		return nil, err
	}
	s.tmpl = tmpl
	// Built-in themes go to <data dir>/themes where missing; a failure
	// isn't fatal, style.css has the default palette.
	if err := s.seedThemes(); err != nil {
		log.Warn("couldn't install the built-in themes", "folder", s.themesRoot(), "err", err)
	}
	// Card animations saved in Edit mode must name an existing .riv file.
	if agg, ok := dash.(*service.Aggregator); ok && agg.RiveOK == nil {
		agg.RiveOK = s.riveAssetExists
	}

	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /api/services", s.handleAPI)
	s.mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("POST /api/auth/setup", s.handleSetup)

	protected := func(h http.HandlerFunc) http.Handler { return authn.Require(h) }
	s.mux.Handle("GET /api/layout", protected(s.handleGetLayout))
	s.mux.Handle("PUT /api/layout", protected(s.handlePutLayout))
	s.mux.Handle("GET /api/cards", protected(s.handleListCards))
	s.mux.Handle("POST /api/cards", protected(s.handleCreateCard))
	s.mux.Handle("PUT /api/cards/{id}", protected(s.handleUpdateCard))
	s.mux.Handle("DELETE /api/cards/{id}", protected(s.handleDeleteCard))
	s.mux.Handle("POST /api/icons", protected(s.handleUploadIcon))
	s.mux.Handle("PUT /api/settings", protected(s.handlePutSettings))
	s.mux.Handle("PUT /api/auth/password", protected(s.handleChangePassword))
	s.mux.Handle("GET /api/admin/caddy/status", protected(s.handleCaddyStatus))
	s.mux.Handle("POST /api/admin/caddy/test", protected(s.handleCaddyTest))
	s.mux.Handle("GET /api/backup", protected(s.handleBackup))
	s.mux.Handle("POST /api/restore", protected(s.handleRestore))
	s.mux.Handle("GET /api/rive", protected(s.handleListRive))
	s.mux.Handle("POST /api/rive", protected(s.handleUploadRive))
	s.mux.Handle("GET /api/themes", protected(s.handleListThemes))
	s.mux.Handle("POST /api/themes", protected(s.handleUploadTheme))
	s.mux.Handle("GET /api/addons", protected(s.handleGetAddons))
	s.mux.Handle("PUT /api/addons", protected(s.handleSaveAddons))
	s.mux.Handle("POST /api/addons", protected(s.handleSaveAddons))
	s.mux.Handle("GET /api/tabs", protected(s.handleGetTabs))
	s.mux.Handle("PUT /api/tabs", protected(s.handleSaveTabs))
	s.mux.Handle("GET /api/big-screen/settings", protected(s.handleGetBigScreen))
	s.mux.Handle("PUT /api/big-screen/settings", protected(s.handleSaveBigScreen))
	s.mux.HandleFunc("GET /big-screen", s.handleBigScreen)
	s.mux.HandleFunc("GET /api/big-screen/tasks", s.handleBigScreenTasks)
	s.mux.HandleFunc("POST /api/big-screen/tasks/complete", s.handleBigScreenComplete)
	s.mux.HandleFunc("POST /api/big-screen/pin", s.handleBigScreenPIN)
	s.mux.HandleFunc("GET /api/big-screen/calendar", s.handleBigScreenCalendar)
	s.mux.HandleFunc("POST /api/big-screen/calendar/events", s.handleBigScreenAddEvent)
	s.mux.HandleFunc("POST /api/big-screen/calendar/events/{id}/undo", s.handleBigScreenUndoEvent)
	s.mux.HandleFunc("GET /api/big-screen/events", s.handleBigScreenEvents)
	s.mux.HandleFunc("POST /api/big-screen/voice/webhook", s.handleVoiceWebhook)
	s.mux.HandleFunc("POST /api/big-screen/voice/talk", s.handleVoiceTalk)
	s.mux.HandleFunc("POST /api/big-screen/timers", s.handleBigScreenTimerStart)
	s.mux.HandleFunc("POST /api/big-screen/timers/{id}/cancel", s.handleBigScreenTimerCancel)
	s.mux.HandleFunc("GET /api/big-screen/note", s.handleBigScreenNote)
	s.mux.HandleFunc("POST /api/big-screen/note", s.handleBigScreenNoteEdit)
	s.mux.HandleFunc("GET /api/big-screen/photo", s.handleBigScreenPhoto)
	s.mux.HandleFunc("GET /api/big-screen/front", s.handleBigScreenFront)
	s.mux.Handle("GET /api/big-screen/weather/places", protected(s.handleWeatherPlaces))
	s.mux.Handle("POST /api/big-screen/tandoor/pull", protected(s.handleTandoorPull))
	s.mux.HandleFunc("GET /api/big-screen/photo/image", s.handleBigScreenPhotoImage)
	s.mux.Handle("POST /api/big-screen/immich/albums", protected(s.handleImmichAlbums))
	s.mux.Handle("POST /api/big-screen/beaconcal/calendars", protected(s.handleBeaconCalCalendars))
	s.mux.Handle("POST /api/big-screen/donetick/members", protected(s.handleDonetickMembers))
	s.mux.HandleFunc("GET /api/big-screen/map", s.handleBigScreenMap)
	s.mux.HandleFunc("GET /api/big-screen/map/floors/{id}/svg", s.handleBigScreenFloorSVG)
	s.mux.HandleFunc("POST /api/big-screen/map/pins/{id}/toggle", s.handleToggleCandle)
	s.mux.Handle("GET /api/big-screen/ha/lights", protected(s.handleHALights))
	s.mux.Handle("GET /api/big-screen/map/floors", protected(s.handleMapFloors))
	s.mux.Handle("POST /api/big-screen/map/floors", protected(s.handleAddMapFloor))
	s.mux.Handle("PUT /api/big-screen/map/floors/{id}", protected(s.handleUpdateMapFloor))
	s.mux.Handle("DELETE /api/big-screen/map/floors/{id}", protected(s.handleDeleteMapFloor))
	s.mux.Handle("POST /api/big-screen/map/pins", protected(s.handleAddMapPin))
	s.mux.Handle("PUT /api/big-screen/map/pins/{id}", protected(s.handleUpdateMapPin))
	s.mux.Handle("DELETE /api/big-screen/map/pins/{id}", protected(s.handleDeleteMapPin))
	s.mux.HandleFunc("GET /api/addons/calendar", s.handleCalendar)
	s.mux.HandleFunc("GET /api/search", s.handleSearch)
	s.mux.HandleFunc("GET "+themesPath+"{slug}/{file}", s.handleThemeFile)
	s.mux.HandleFunc("GET /icons/{name}", s.handleIcon)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET "+riveRuntimePath+"{file}", s.handleRiveRuntime)
	s.mux.HandleFunc("GET "+riveBadgePath, s.handleRiveBadge)
	s.mux.HandleFunc("GET "+riveCardsPath+"{name}", s.handleRiveCard)
	s.mux.HandleFunc("GET "+riveCustomPath+"{name}", s.handleRiveCustom)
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
	h.Set("Content-Security-Policy", csp(false))
	start := time.Now()
	rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	s.mux.ServeHTTP(rw, r)
	if r.URL.Path != "/healthz" {
		s.log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", rw.status, "dur", time.Since(start))
	}
}

// csp is the Content-Security-Policy. Compiling the Rive runtime's
// WebAssembly needs 'wasm-unsafe-eval', which the dashboard allows only
// while animations are enabled.
func csp(wasm bool) string {
	script := "script-src 'self'"
	if wasm {
		script += " 'wasm-unsafe-eval'"
	}
	return "default-src 'self'; img-src 'self' https: http: data:; style-src 'self'; " + script +
		"; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
}

type pageData struct {
	service.Dashboard
	Version        string
	ConfigPath     string
	SignedIn       bool
	AuthConfigured bool
	SetupRequired  bool
	// PasswordSource names where the password is set when it can't be
	// changed in the Admin panel; "" when it can.
	PasswordSource string
	// Theme is the active CSS theme (Theme.URL is "" when not even the
	// default one is installed). Snow shows the snow overlay.
	Theme themeInfo
	Snow  bool
	// Rive is set when Rive is enabled and something on the page is
	// animated; RiveCards holds the animated cards by host.
	Rive      *riveSettings
	RiveCards map[string]*cardRive
	// For the Admin panel's Theme tab.
	SnowSetting string // "on", "off" or "theme"
	// Addons is the header's add-on area (clock, future weather).
	Addons       headerAddons
	AddonCatalog []addons.Info
	// Tasks is the Donetick add-on's list above the first group; nil
	// leaves it out.
	Tasks *taskSection
	// Bookmarks is set while Linkding search is on.
	Bookmarks  *bookmarkSearch
	EnableRive bool
	RiveTheme  string
	RiveThemes []string
	// RiveLoop is the saved card animation playback ("" = the theme's),
	// ThemeRiveLoop what the active theme defaults to.
	RiveLoop      string
	ThemeRiveLoop string
	// RiveLoopInEffect is RiveLoop with "" resolved through the theme.
	RiveLoopInEffect string
	RiveLoops        []string
	// Panels are the tabs while the Tabs add-on is on (TabsOn), else a
	// single panel with every group.
	TabsOn bool
	Panels []tabPanel
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	d := s.dash.Dashboard(r.Context())
	cfg := s.db.Get()
	theme, _ := s.activeTheme(cfg.Theme)
	rive, riveCards := s.pageRive(cfg, theme, d)
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "index.html", pageData{
		Dashboard:        d,
		Version:          s.version,
		ConfigPath:       s.cfg.Path(),
		SignedIn:         s.auth.Authenticated(r),
		AuthConfigured:   s.auth.Configured(),
		SetupRequired:    s.setupRequired(),
		PasswordSource:   s.passwordSource(),
		Theme:            theme,
		Snow:             snowOn(cfg, theme),
		SnowSetting:      snowSetting(cfg),
		Addons:           s.headerAddons(r.Context(), cfg),
		AddonCatalog:     addons.Catalog,
		Tasks:            s.taskSection(r.Context(), cfg),
		Bookmarks:        bookmarkSearchOf(cfg.Addons),
		Rive:             rive,
		RiveCards:        riveCards,
		EnableRive:       cfg.EnableRive,
		RiveTheme:        firstNonEmpty(cfg.RiveTheme, config.DefaultRiveTheme),
		RiveThemes:       config.RiveThemes,
		RiveLoop:         cfg.RiveLoop,
		ThemeRiveLoop:    firstNonEmpty(theme.RiveLoop, config.DefaultRiveLoop),
		RiveLoopInEffect: riveLoopOf(cfg, theme),
		RiveLoops:        config.RiveLoops,
		TabsOn:           d.Tabs != nil,
		Panels:           tabPanels(d, r.URL.Query().Get("tab")),
	}); err != nil {
		s.log.Error("render index", "err", err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if rive != nil {
		w.Header().Set("Content-Security-Policy", csp(true))
	}
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	d := s.dash.Dashboard(r.Context())
	for gi := range d.Groups {
		s.resolveIcons(d.Groups[gi].Services)
	}
	for ti := range d.Tabs {
		for gi := range d.Tabs[ti].Groups {
			s.resolveIcons(d.Tabs[ti].Groups[gi].Services)
		}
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
		s.log.Info("layout saved", "groups", len(l.Groups), "hidden", len(l.Hidden), "renames", len(l.Renames), "icons", len(l.Icons))
		s.cleanupIcons()
		writeJSON(w, http.StatusOK, map[string]string{"status": "saved", "version": s.db.Version()})
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "The dashboard was changed somewhere else after you started editing (in another tab, or by a restore). Reload the page to get the latest version, then make your changes again.")
	case errors.Is(err, service.ErrInvalidLayout):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.log.Error("save layout", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the dashboard: "+err.Error())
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
	case icons.IsManaged(icon) && s.icons != nil && !s.icons.Exists(icon):
		// An uploaded icon that is gone, e.g. after restoring an old
		// backup (backups don't include icon files): show the letter.
		return ""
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
	base := strings.TrimRight(s.cfg.Get().Defaults.IconBaseURL, "/")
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

// Unwrap lets http.ResponseController reach the connection (to flush
// and lift the write deadline for the Big Screen's event stream).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// iconGrace keeps fresh uploads that an open edit session hasn't saved yet.
const iconGrace = time.Hour

// handleUploadIcon accepts a multipart upload (field "file", optional
// "name" used for the file name), shrinks it to an icon and stores it. The
// returned reference is saved later, with the layout.
func (s *Server) handleUploadIcon(w http.ResponseWriter, r *http.Request) {
	if s.icons == nil {
		writeError(w, http.StatusNotFound, "icon uploads are disabled")
		return
	}
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	// The cap covers the whole request, before anything is parsed.
	r.Body = http.MaxBytesReader(w, r.Body, icons.MaxUploadBytes+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "expected a multipart/form-data upload with a \"file\" field")
		return
	}
	var data []byte
	var name string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.uploadReadError(w, err)
			return
		}
		switch part.FormName() {
		case "file":
			data, err = io.ReadAll(io.LimitReader(part, icons.MaxUploadBytes+1))
			if err == nil && len(data) > icons.MaxUploadBytes {
				err = &http.MaxBytesError{Limit: icons.MaxUploadBytes}
			}
		case "name":
			var b []byte
			b, err = io.ReadAll(io.LimitReader(part, 256))
			name = string(b)
		}
		part.Close()
		if err != nil {
			s.uploadReadError(w, err)
			return
		}
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "no image was uploaded")
		return
	}

	res, err := icons.Process(data)
	switch {
	case errors.Is(err, icons.ErrUnsupported):
		writeError(w, http.StatusUnsupportedMediaType, "That file isn't a supported image. Use PNG, WebP, JPG or GIF.")
		return
	case errors.Is(err, icons.ErrInvalid):
		writeError(w, http.StatusBadRequest, "That image couldn't be used: "+strings.TrimPrefix(err.Error(), "invalid image: ")+".")
		return
	case err != nil:
		s.log.Error("process icon", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't process the image.")
		return
	}
	ref, err := s.icons.Save(name, res.PNG)
	if err != nil {
		s.log.Error("save icon", "dir", s.icons.Dir(), "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the icon: "+err.Error())
		return
	}
	s.log.Info("icon uploaded", "icon", ref, "from", fmt.Sprintf("%s %dx%d", res.Format, res.SrcW, res.SrcH),
		"to", fmt.Sprintf("%dx%d", res.Width, res.Height), "bytes", len(res.PNG))
	writeJSON(w, http.StatusCreated, map[string]any{
		"icon":          ref,
		"width":         res.Width,
		"height":        res.Height,
		"source_width":  res.SrcW,
		"source_height": res.SrcH,
		"bytes":         len(res.PNG),
		"resized":       res.Width != res.SrcW || res.Height != res.SrcH,
	})
}

func (s *Server) uploadReadError(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("That file is too big. Images can be at most %d MB.", icons.MaxUploadBytes>>20))
		return
	}
	writeError(w, http.StatusBadRequest, "Couldn't read the upload: "+err.Error())
}

// handleIcon serves a file from the icon directory.
func (s *Server) handleIcon(w http.ResponseWriter, r *http.Request) {
	if s.icons == nil {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	f, fi, err := s.icons.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	h := w.Header()
	if icons.IsManaged(icons.URLPrefix + name) {
		// The name contains a hash of the content, so it never changes.
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=86400")
	}
	// Opened directly, an icon (an SVG in particular) can't run scripts.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// cleanupIcons removes uploaded icons no service or custom card uses any
// more.
func (s *Server) cleanupIcons() {
	if s.icons == nil {
		return
	}
	keep := map[string]bool{}
	cfg := s.db.Get()
	for _, svc := range cfg.Services {
		keep[svc.Icon] = true
	}
	for _, c := range cfg.CustomCards {
		keep[c.Icon] = true
	}
	n, err := s.icons.Cleanup(keep, iconGrace)
	if err != nil {
		s.log.Warn("icon cleanup", "err", err)
	} else if n > 0 {
		s.log.Info("removed unused icons", "count", n)
	}
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{
		"configured":     s.auth.Configured(),
		"signed_in":      s.auth.Authenticated(r),
		"setup_required": s.setupRequired(),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	token, expires, err := s.auth.Login(body.Password, auth.ClientKey(r))
	var tooMany *auth.TooManyAttemptsError
	switch {
	case err == nil:
		auth.SetCookie(w, r, token, expires)
		s.log.Info("admin signed in", "client", auth.ClientKey(r))
		writeJSON(w, http.StatusOK, map[string]bool{"signed_in": true})
	case errors.Is(err, auth.ErrNotConfigured) && s.setupRequired():
		writeError(w, http.StatusConflict, "No admin password has been created yet. Reload the page to create one.")
	case errors.Is(err, auth.ErrNotConfigured):
		writeError(w, http.StatusServiceUnavailable, notConfiguredMsg)
	case errors.As(err, &tooMany):
		secs := int(tooMany.RetryAfter.Seconds() + 0.999)
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests,
			fmt.Sprintf("Too many wrong passwords. Try again in %d seconds.", secs))
	case errors.Is(err, auth.ErrInvalidPassword):
		s.log.Warn("failed sign-in", "client", auth.ClientKey(r))
		writeError(w, http.StatusUnauthorized, "That password isn't right.")
	default:
		s.log.Error("sign-in", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't sign in. Try again.")
	}
}

const notConfiguredMsg = "Editing is locked because no admin password is set. " +
	"Set OUTPOST_ADMIN_PASSWORD_HASH (make one with `outpost-hub hash-password`) and restart."

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.auth.Logout(c.Value)
	}
	auth.ClearCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// handlePutSettings changes dashboard-wide settings from the Admin
// panel's General tab: the title, the Caddy admin address and whether
// animations are enabled. Fields left out are unchanged. A new Caddy address takes effect at once: the
// discovery client switches to it and fetches, and the response carries
// the connection status.
func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var body struct {
		Title         *string `json:"title"`
		CaddyAdminURL *string `json:"caddy_admin_url"`
		EnableRive    *bool   `json:"enable_rive"`
		Theme         *string `json:"theme"`
		RiveTheme     *string `json:"rive_theme"`
		// SnowEnabled is true, false or null (follow the theme).
		SnowEnabled json.RawMessage `json:"snow_enabled"`
		// RiveLoop is the card animation playback mode (config.RiveLoops),
		// or "" to follow the theme.
		RiveLoop *string `json:"rive_loop"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if body.Title == nil && body.CaddyAdminURL == nil && body.EnableRive == nil && body.Theme == nil && body.RiveTheme == nil && body.SnowEnabled == nil && body.RiveLoop == nil {
		writeError(w, http.StatusBadRequest, "Nothing to save.")
		return
	}
	if body.Theme != nil {
		if _, ok := s.readTheme(*body.Theme); !config.ValidThemeSlug(*body.Theme) || !ok {
			var names []string
			for _, t := range s.listThemes() {
				names = append(names, t.Slug)
			}
			writeError(w, http.StatusBadRequest, fmt.Sprintf("There's no theme %q: choose one of %s.", *body.Theme, strings.Join(names, ", ")))
			return
		}
	}
	var snow *bool
	if body.SnowEnabled != nil && string(body.SnowEnabled) != "null" {
		var v bool
		if err := json.Unmarshal(body.SnowEnabled, &v); err != nil {
			writeError(w, http.StatusBadRequest, "snow_enabled must be true, false or null (follow the theme).")
			return
		}
		snow = &v
	}
	if body.RiveTheme != nil && !config.ValidRiveTheme(*body.RiveTheme) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Unknown Rive theme %q: choose one of %s.", *body.RiveTheme, strings.Join(config.RiveThemes, ", ")))
		return
	}
	if body.RiveLoop != nil && *body.RiveLoop != "" && !config.ValidRiveLoop(*body.RiveLoop) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Unknown animation playback %q: choose one of %s, or \"\" to follow the theme.", *body.RiveLoop, strings.Join(config.RiveLoops, ", ")))
		return
	}
	var title, caddyAddr string
	if body.Title != nil {
		t, err := config.CleanTitle("The title", *body.Title)
		if err == nil && t == "" {
			err = errors.New("The title can't be blank")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error()+".")
			return
		}
		title = t
	}
	if body.CaddyAdminURL != nil {
		t, err := caddy.ParseTarget(*body.CaddyAdminURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
			return
		}
		caddyAddr = t.Raw
	}

	// Change only these fields. Passing the version makes the write fail
	// rather than overwrite a save that lands in between; retry once.
	var prev string
	var err error
	for attempt := 0; ; attempt++ {
		prev = s.db.Version()
		err = s.db.Update(r.Context(), prev, func(c *config.Config) error {
			if body.Title != nil {
				c.Title = title
			}
			if body.CaddyAdminURL != nil {
				c.CaddyAdminURL = caddyAddr
			}
			if body.EnableRive != nil {
				c.EnableRive = *body.EnableRive
			}
			if body.Theme != nil {
				c.Theme = *body.Theme
			}
			if body.SnowEnabled != nil {
				c.SnowEnabled = snow
			}
			if body.RiveTheme != nil {
				c.RiveTheme = *body.RiveTheme
			}
			if body.RiveLoop != nil {
				c.RiveLoop = *body.RiveLoop
			}
			return nil
		})
		if !errors.Is(err, store.ErrConflict) || attempt == 1 {
			break
		}
	}
	if err != nil {
		s.log.Error("save settings", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the settings: "+err.Error())
		return
	}
	cfg := s.db.Get()
	active, _ := s.activeTheme(cfg.Theme)
	res := map[string]any{
		"title":           cfg.Title,
		"caddy_admin_url": cfg.CaddyAdminURL,
		"enable_rive":     cfg.EnableRive,
		"theme":           firstNonEmpty(cfg.Theme, config.DefaultTheme),
		"snow_enabled":    cfg.SnowEnabled,
		"snow":            snowOn(cfg, active), // whether snow shows now
		"rive_theme":      firstNonEmpty(cfg.RiveTheme, config.DefaultRiveTheme),
		"rive_loop":       cfg.RiveLoop,
		// The mode in effect, with "" resolved through the theme.
		"rive_loop_in_effect": riveLoopOf(cfg, active),
		// Lets an open Edit session keep saving: only these settings
		// changed between the two versions.
		"previous_version": prev,
		"version":          s.db.Version(),
	}
	if body.Title != nil {
		s.log.Info("title changed", "title", title)
	}
	if body.EnableRive != nil || body.Theme != nil || body.RiveTheme != nil || body.SnowEnabled != nil || body.RiveLoop != nil {
		s.log.Info("theme settings changed", "theme", cfg.Theme, "snow_setting", snowSetting(cfg), "snow", snowOn(cfg, active),
			"enable_rive", cfg.EnableRive, "rive_theme", cfg.RiveTheme, "rive_loop", riveLoopOf(cfg, active))
	}
	if body.CaddyAdminURL != nil {
		st := s.applyCaddyTarget(r.Context())
		s.log.Info("caddy admin address changed", "caddy", caddyAddr, "connected", st.Connected, "error", st.Error)
		res["caddy"] = st
	}
	writeJSON(w, http.StatusOK, res)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
