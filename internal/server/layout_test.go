package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/service"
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
	data, _ := os.ReadFile(store.Path())
	if !strings.Contains(string(data), "Movies") {
		t.Fatal("config.toml not written")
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
	before, _ := os.ReadFile(store.Path())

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
	if after, _ := os.ReadFile(store.Path()); string(after) != string(before) {
		t.Fatal("rejected requests changed config.toml")
	}
}

func TestLayoutDiskError(t *testing.T) {
	s, store := newTestServerStore(t)
	v := editorOf(t, s).Version
	// Block the backup path so the write fails, even when run as root.
	os.Remove(store.Path() + ".bak")
	if err := os.Mkdir(store.Path()+".bak", 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(store.Path()+".bak/x", nil, 0o644)
	rec := putLayout(s, `{"version":"`+v+`","groups":[{"name":"X","services":["nas.lan"]}]}`, nil)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "Couldn't save config.toml") {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if store.Get().Services["nas.lan"].Group == "X" {
		t.Fatal("memory updated although the write failed")
	}
}
