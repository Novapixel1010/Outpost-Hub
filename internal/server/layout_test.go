package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/service"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

func putLayout(h http.Handler, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/api/layout", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	signIn(req)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func editorOf(t *testing.T, h http.Handler) service.Editor {
	t.Helper()
	rec := get(t, h, "/api/layout")
	if rec.Code != 200 {
		t.Fatalf("GET /api/layout: %d", rec.Code)
	}
	var ed service.Editor
	if err := json.Unmarshal(rec.Body.Bytes(), &ed); err != nil {
		t.Fatal(err)
	}
	return ed
}

func TestLayoutSaveFlow(t *testing.T) {
	s, store := newTestServerStore(t)
	ed := editorOf(t, s)
	if ed.Version == "" || len(ed.Groups) != 2 {
		t.Fatalf("editor %+v", ed)
	}
	if ed.Groups[0].Services[0].Icon == "plex" {
		t.Error("icons should be resolved to URLs")
	}

	body := `{"version":"` + ed.Version + `",
	  "renames":[{"from":"Media","to":"Movies"}],
	  "groups":[{"name":"Movies","services":["plex.home.arpa"]}],
	  "hidden":["nas.lan"]}`
	rec := putLayout(s, body, map[string]string{"Origin": "http://example.com", "Sec-Fetch-Site": "same-origin"})
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	cfg := store.Get()
	if cfg.Services["plex.home.arpa"].Group != "Movies" || !cfg.Services["nas.lan"].Hidden {
		t.Fatalf("not saved: %+v", cfg.Services)
	}
	if data, _ := os.ReadFile(s.cfg.Path()); strings.Contains(string(data), "'Movies'") || !strings.Contains(string(data), "'Media'") {
		t.Fatal("layout written to config.toml instead of the database")
	}

	// The hidden card is offered for restoring.
	ed2 := editorOf(t, s)
	if len(ed2.Hidden) != 1 || ed2.Hidden[0].Host != "nas.lan" {
		t.Fatalf("hidden %+v", ed2.Hidden)
	}

	// Saving again with the old version is a conflict.
	if rec := putLayout(s, body, nil); rec.Code != http.StatusConflict {
		t.Fatalf("stale save: %d %s", rec.Code, rec.Body)
	}
}

func TestLayoutRejects(t *testing.T) {
	s, store := newTestServerStore(t)
	v := editorOf(t, s).Version
	before := store.Version()

	cases := []struct {
		name   string
		body   string
		hdr    map[string]string
		status int
	}{
		{"blank group", `{"version":"` + v + `","groups":[{"name":"  ","services":["nas.lan"]}]}`, nil, 400},
		{"unknown host", `{"version":"` + v + `","groups":[{"name":"A","services":["evil.example"]}]}`, nil, 400},
		{"unknown field", `{"version":"` + v + `","extra":1}`, nil, 400},
		{"bad json", `{`, nil, 400},
		{"cross site", `{"version":"` + v + `"}`, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"other origin", `{"version":"` + v + `"}`, map[string]string{"Origin": "https://evil.example"}, 403},
		{"form post", `{"version":"` + v + `"}`, map[string]string{"Content-Type": "text/plain"}, 415},
	}
	for _, c := range cases {
		rec := putLayout(s, c.body, c.hdr)
		if rec.Code != c.status {
			t.Errorf("%s: got %d want %d (%s)", c.name, rec.Code, c.status, rec.Body)
		}
		var e map[string]string
		if json.Unmarshal(rec.Body.Bytes(), &e) != nil || e["error"] == "" {
			t.Errorf("%s: no error message in %s", c.name, rec.Body)
		}
	}
	if store.Version() != before {
		t.Fatal("rejected requests changed the dashboard")
	}
}

func TestLayoutDiskError(t *testing.T) {
	s, store := newTestServerStore(t)
	v := editorOf(t, s).Version
	// Make the database refuse writes, even when run as root.
	breakWrites(t, store)
	rec := putLayout(s, `{"version":"`+v+`","groups":[{"name":"X","services":["nas.lan"]}]}`, nil)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "Couldn't save the dashboard") {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if store.Get().Services["nas.lan"].Group == "X" {
		t.Fatal("memory updated although the write failed")
	}
}

// breakWrites makes every save fail inside the database transaction.
func breakWrites(t *testing.T, db *store.DB) {
	t.Helper()
	raw, err := sql.Open("sqlite", db.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER fail BEFORE UPDATE ON settings BEGIN SELECT RAISE(ABORT, 'disk says no'); END`); err != nil {
		t.Fatal(err)
	}
}
