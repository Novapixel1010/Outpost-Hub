package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w; i++ {
		m.SetNRGBA(i, h/2, color.NRGBA{B: 255, A: 255})
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}

func upload(h http.Handler, file []byte, name string, hdr map[string]string) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if name != "" {
		mw.WriteField("name", name)
	}
	fw, _ := mw.CreateFormFile("file", "logo.png")
	fw.Write(file)
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/icons", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	signIn(req)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIconUploadServeAndSave(t *testing.T) {
	s, store := newTestServerStore(t)
	rec := upload(s, pngBytes(t, 512, 256), "plex.home.arpa", map[string]string{"Sec-Fetch-Site": "same-origin"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	var res struct {
		Icon          string
		Width, Height int
		Resized       bool
	}
	json.Unmarshal(rec.Body.Bytes(), &res)
	if !strings.HasPrefix(res.Icon, "/icons/plex-home-arpa-") || res.Width != 96 || res.Height != 48 || !res.Resized {
		t.Fatalf("result %+v", res)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(store.Path()), "icons", strings.TrimPrefix(res.Icon, "/icons/"))); err != nil {
		t.Fatal("icon not stored next to config.toml")
	}

	// Served with a long cache and a sandbox CSP.
	got := get(t, s, res.Icon)
	if got.Code != 200 || got.Header().Get("Content-Type") != "image/png" ||
		!strings.Contains(got.Header().Get("Cache-Control"), "immutable") ||
		!strings.Contains(got.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("serve: %d %v", got.Code, got.Header())
	}

	// Nothing has changed in config.toml until the layout is saved.
	if store.Get().Services["plex.home.arpa"].Icon != "plex" {
		t.Fatal("upload alone must not change the config")
	}
	v := editorOf(t, s).Version
	if r := putLayout(s, `{"version":"`+v+`","icons":{"plex.home.arpa":"`+res.Icon+`"}}`, nil); r.Code != 200 {
		t.Fatalf("save: %d %s", r.Code, r.Body)
	}
	if store.Get().Services["plex.home.arpa"].Icon != res.Icon {
		t.Fatal("icon not saved")
	}
	if !strings.Contains(get(t, s, "/").Body.String(), `src="`+res.Icon+`"`) {
		t.Error("dashboard doesn't use the uploaded icon")
	}
	ed := editorOf(t, s)
	for _, g := range ed.Groups {
		for _, it := range g.Services {
			if it.Host == "plex.home.arpa" && it.IconRef != res.Icon {
				t.Errorf("editor icon_ref %q", it.IconRef)
			}
		}
	}

	// Only uploaded icons can be stored through the layout.
	v = editorOf(t, s).Version
	for _, ref := range []string{"/icons/plex-000000000000.png", "https://evil.example/x.png", "/icons/../config.toml"} {
		if r := putLayout(s, `{"version":"`+v+`","icons":{"plex.home.arpa":"`+ref+`"}}`, nil); r.Code != 400 {
			t.Errorf("%s: got %d", ref, r.Code)
		}
	}
}

func TestIconUploadRejects(t *testing.T) {
	s, _ := newTestServerStore(t)
	big := make([]byte, 6<<20)
	copy(big, pngBytes(t, 10, 10))
	cases := []struct {
		name   string
		file   []byte
		hdr    map[string]string
		status int
	}{
		{"text file", []byte("just some text"), nil, http.StatusUnsupportedMediaType},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), nil, http.StatusUnsupportedMediaType},
		{"corrupt png", pngBytes(t, 50, 50)[:40], nil, http.StatusBadRequest},
		{"too big", big, nil, http.StatusRequestEntityTooLarge},
		{"empty", nil, nil, http.StatusBadRequest},
		{"cross site", pngBytes(t, 10, 10), map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
	}
	for _, c := range cases {
		rec := upload(s, c.file, "x", c.hdr)
		var e map[string]string
		json.Unmarshal(rec.Body.Bytes(), &e)
		if rec.Code != c.status || e["error"] == "" {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/icons", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	signIn(req)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("non-multipart: %d", rec.Code)
	}
}

func TestIconServeRefusesEscapes(t *testing.T) {
	s, store := newTestServerStore(t)
	dir := filepath.Join(filepath.Dir(store.Path()), "icons")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, ".hidden.png"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "hand.png"), pngBytes(t, 4, 4), 0o644)
	for _, p := range []string{
		"/icons/..%2fconfig.toml", "/icons/%2e%2e%2fconfig.toml", "/icons/.hidden.png",
		"/icons/config.toml", "/icons/missing.png", "/icons/", "/icons/a/b.png",
	} {
		if rec := get(t, s, p); rec.Code == 200 {
			t.Errorf("%s served: %s", p, rec.Body)
		}
	}
	rec := get(t, s, "/icons/hand.png")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "public, max-age=86400" {
		t.Errorf("hand-placed icon: %d %v", rec.Code, rec.Header())
	}
}
