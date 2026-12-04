package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/icons"
	"github.com/novapixel1010/outpost-hub/internal/service"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

type fakeDisc []caddy.Host

func (f fakeDisc) Hosts(context.Context) ([]caddy.Host, error) { return f, nil }

func newTestServer(t *testing.T) *Server {
	t.Helper()
	s, _ := newTestServerStore(t)
	return s
}

// newTestServerStore returns a server whose dashboard database was
// created from a config.toml listing two services.
func newTestServerStore(t *testing.T) (*Server, *store.DB) {
	t.Helper()
	return newTestServerAuth(t, func(*store.DB) *auth.Authenticator { return testAuth(t) })
}

// newTestServerAuth is newTestServerStore with the authenticator made by mk.
func newTestServerAuth(t *testing.T, mk func(*store.DB) *auth.Authenticator) (*Server, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	cfgStore, err := config.Open(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgStore.Get()
	cfg.Services["plex.home.arpa"] = config.Service{Name: "Plex", Group: "Media", Icon: "plex", Description: "Movies & TV Shows"}
	cfg.Services["nas.lan"] = config.Service{Name: "NAS <script>", Icon: "server"}
	if err := cfgStore.Save(cfg); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(context.Background(), filepath.Join(dir, store.FileName), cfgStore)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	iconStore := icons.NewStore(filepath.Join(dir, "icons"))
	agg := &service.Aggregator{Store: db, Icons: iconStore, Discoverer: fakeDisc{
		{Name: "plex.home.arpa", URL: "https://plex.home.arpa"},
		{Name: "nas.lan", URL: "https://nas.lan"},
	}}
	s, err := New(agg, db, cfgStore, iconStore, mk(db), "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

// get makes a signed-in GET request; getAnon makes an anonymous one.
func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	signIn(req)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func getAnon(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestIndex(t *testing.T) {
	s := newTestServer(t)
	rec := get(t, s, "/")
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<title>Home Portal</title>",
		`href="https://plex.home.arpa"`,
		"Movies &amp; TV Shows",
		`src="https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons/svg/plex.svg"`,
		`src="/static/icons/server.svg"`,
		"NAS &lt;script&gt;",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("missing CSP")
	}
}

func TestHealthAndAPI(t *testing.T) {
	s := newTestServer(t)
	if rec := get(t, s, "/healthz"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("healthz: %d %s", rec.Code, rec.Body)
	}
	rec := get(t, s, "/api/services")
	var d service.Dashboard
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Total != 2 {
		t.Fatalf("api total %d", d.Total)
	}
}

func TestStaticAndNotFound(t *testing.T) {
	s := newTestServer(t)
	if rec := get(t, s, "/static/style.css"); rec.Code != 200 {
		t.Errorf("static css: %d", rec.Code)
	}
	if rec := get(t, s, "/nope"); rec.Code != 404 {
		t.Errorf("unknown path: %d", rec.Code)
	}
}

func TestIconURL(t *testing.T) {
	s := newTestServer(t)
	cases := map[string]string{
		"":                        "",
		"https://x.example/i.png": "https://x.example/i.png",
		"/static/icons/home.svg":  "/static/icons/home.svg",
		"//evil.example/x.svg":    "",
		"javascript:alert(1)":     "",
		"home":                    "/static/icons/home.svg",
		"Plex":                    "https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons/svg/plex.svg",
		"plex.png":                "https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons/png/plex.png",
		"../../etc/passwd":        "",
	}
	for in, want := range cases {
		if got := string(s.iconURL(in)); got != want {
			t.Errorf("iconURL(%q) = %q want %q", in, got, want)
		}
	}
}
