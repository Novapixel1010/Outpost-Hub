package server

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/web"
)

func setRive(t *testing.T, s *Server, on bool) {
	t.Helper()
	body := `{"enable_rive":false}`
	if on {
		body = `{"enable_rive":true}`
	}
	rec := send(s, "PUT", "/api/settings", "application/json", body, &http.Cookie{Name: auth.CookieName, Value: sessionToken})
	if rec.Code != 200 {
		t.Fatalf("save enable_rive: %d %s", rec.Code, rec.Body)
	}
	var res map[string]any
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res["enable_rive"] != on {
		t.Fatalf("response %v", res)
	}
}

// riveTraces are what the page must not contain while animations are off.
var riveTraces = []string{"motion.js", "/rive/", "brand-mark", "<canvas", "motion-toggle", "data-rive", "wasm"}

// logoSVG is the start of the inline logo, coloured by the main theme.
const logoSVG = `<svg class="logo" viewBox="0 0 32 32" width="32" height="32" aria-hidden="true">`

func TestRiveSettingControlsThePage(t *testing.T) {
	s, db := newTestServerStore(t)

	// Off by default: nothing of the animation is on the page, and the CSP
	// doesn't allow WebAssembly.
	page := getAnon(s, "/")
	for _, trace := range riveTraces {
		if strings.Contains(page.Body.String(), trace) {
			t.Errorf("animations off, but the page has %q", trace)
		}
	}
	if csp := page.Header().Get("Content-Security-Policy"); strings.Contains(csp, "wasm") {
		t.Errorf("CSP allows wasm while off: %s", csp)
	}
	if !strings.Contains(page.Body.String(), logoSVG) {
		t.Error("logo missing")
	}

	// Turning it on needs a session.
	if rec := send(s, "PUT", "/api/settings", "application/json", `{"enable_rive":true}`); rec.Code != 401 {
		t.Fatalf("anonymous save: %d", rec.Code)
	}
	if db.Get().EnableRive {
		t.Fatal("anonymous save changed the setting")
	}
	c := &http.Cookie{Name: auth.CookieName, Value: sessionToken}
	for _, body := range []string{`{"enable_rive":"yes"}`, `{"enable_rive":1}`, `{"enable_rive":null,"x":1}`} {
		if rec := send(s, "PUT", "/api/settings", "application/json", body, c); rec.Code != 400 {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}

	setRive(t, s, true)
	if !db.Get().EnableRive {
		t.Fatal("not saved")
	}
	page = getAnon(s, "/")
	body := page.Body.String()
	for _, want := range []string{
		`<script src="/static/motion.js?v=test" defer></script>`,
		`id="brand-mark"`,
		`data-rive-runtime="/rive/canvas-lite-` + web.RiveRuntimeVersion + `/rive.js"`,
		`data-rive-wasm="/rive/canvas-lite-` + web.RiveRuntimeVersion + `/rive.wasm"`,
		`data-badge="/rive/badge.riv"`,
		`data-warning="false"`,
		`id="motion-toggle"`,
		// The static logo stays, the same size, as the fallback.
		logoSVG,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("animations on, page lacks %s", want)
		}
	}
	// The canvas is made by motion.js, and only if motion is allowed.
	if strings.Contains(body, "<canvas") {
		t.Error("canvas in the HTML")
	}
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self' 'wasm-unsafe-eval'") {
		t.Errorf("CSP: %s", csp)
	}
	// Other responses keep the strict policy.
	if csp := getAnon(s, "/api/services").Header().Get("Content-Security-Policy"); strings.Contains(csp, "wasm") {
		t.Errorf("API CSP: %s", csp)
	}

	// A title-only save leaves it alone; turning it off removes it again.
	if rec := send(s, "PUT", "/api/settings", "application/json", `{"title":"Home"}`, c); rec.Code != 200 || !db.Get().EnableRive {
		t.Fatalf("title save: %d, enable_rive %v", rec.Code, db.Get().EnableRive)
	}
	setRive(t, s, false)
	for _, trace := range riveTraces {
		if strings.Contains(getAnon(s, "/").Body.String(), trace) {
			t.Errorf("turned off, but the page has %q", trace)
		}
	}
}

func TestRiveRuntimeFiles(t *testing.T) {
	s := newTestServer(t)
	base := "/rive/canvas-lite-" + web.RiveRuntimeVersion + "/"
	for file, ctype := range map[string]string{
		"rive.js":            "text/javascript; charset=utf-8",
		"rive.wasm":          "application/wasm",
		"rive_fallback.wasm": "application/wasm",
		"LICENSE":            "text/plain; charset=utf-8",
	} {
		rec := getAnon(s, base+file)
		if rec.Code != 200 || rec.Header().Get("Content-Type") != ctype {
			t.Errorf("%s: %d %q", file, rec.Code, rec.Header().Get("Content-Type"))
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
			t.Errorf("%s: Cache-Control %q", file, cc)
		}
		want, _ := fs.ReadFile(web.Rive, "runtime/"+file)
		if !bytes.Equal(rec.Body.Bytes(), want) {
			t.Errorf("%s: wrong body", file)
		}
	}
	for _, p := range []string{base + "rive.js.map", base + "..%2Foutpost.riv", "/rive/canvas-lite-0.0.1/rive.js", "/rive/"} {
		if rec := getAnon(s, p); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	// The served runtime is the version the URL names.
	js, _ := fs.ReadFile(web.Rive, "runtime/rive.js")
	if !bytes.Contains(js, []byte(`"name":"@rive-app/canvas-lite","version":"`+web.RiveRuntimeVersion+`"`)) {
		t.Error("runtime/rive.js isn't @rive-app/canvas-lite " + web.RiveRuntimeVersion)
	}
	if wasm, _ := fs.ReadFile(web.Rive, "runtime/rive.wasm"); !bytes.HasPrefix(wasm, []byte("\x00asm")) {
		t.Error("runtime/rive.wasm isn't WebAssembly")
	}
}

func TestRiveBadge(t *testing.T) {
	s, db := newTestServerStore(t)
	builtin, _ := fs.ReadFile(web.Rive, "outpost.riv")

	rec := getAnon(s, "/rive/badge.riv")
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), builtin) || !bytes.HasPrefix(builtin, []byte("RIVE")) {
		t.Fatalf("built-in badge: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	h := rec.Header()
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("Cache-Control") != "no-cache" || h.Get("ETag") == "" {
		t.Fatalf("headers %v", h)
	}
	req := httptest.NewRequest("GET", "/rive/badge.riv", nil)
	req.Header.Set("If-None-Match", h.Get("ETag"))
	rr := httptest.NewRecorder()
	s.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotModified {
		t.Fatalf("revalidation: %d", rr.Code)
	}

	// An admin's own file in <data dir>/assets wins, and replacing it shows
	// up (new ETag).
	dir := filepath.Join(db.Dir(), "assets")
	os.MkdirAll(dir, 0o755)
	custom := []byte("RIVE custom badge")
	os.WriteFile(filepath.Join(dir, "badge.riv"), custom, 0o644)
	rec = getAnon(s, "/rive/badge.riv")
	if !bytes.Equal(rec.Body.Bytes(), custom) || rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("custom badge: %q", rec.Body.Bytes())
	}
	if rec.Header().Get("ETag") == h.Get("ETag") || rec.Header().Get("Last-Modified") == "" {
		t.Errorf("custom badge validators: %v", rec.Header())
	}

	// An empty file, or a folder by that name, falls back to the built-in.
	os.WriteFile(filepath.Join(dir, "badge.riv"), nil, 0o644)
	if rec := getAnon(s, "/rive/badge.riv"); !bytes.Equal(rec.Body.Bytes(), builtin) {
		t.Error("empty custom file served")
	}
	os.Remove(filepath.Join(dir, "badge.riv"))
	os.Mkdir(filepath.Join(dir, "badge.riv"), 0o755)
	if rec := getAnon(s, "/rive/badge.riv"); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), builtin) {
		t.Error("folder served as the badge")
	}
}

func TestRiveSettingSurvivesBackupRestore(t *testing.T) {
	s, db := newTestServerStore(t)
	setRive(t, s, true)
	c := &http.Cookie{Name: auth.CookieName, Value: sessionToken}
	backup := send(s, "GET", "/api/backup", "", "", c)
	if backup.Code != 200 {
		t.Fatalf("backup: %d", backup.Code)
	}
	setRive(t, s, false)
	if rec := restoreReq(s, "file", bytes.NewReader(backup.Body.Bytes()), nil); rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if !db.Get().EnableRive || !strings.Contains(getAnon(s, "/").Body.String(), "motion.js") {
		t.Fatal("restore didn't bring the animation setting back")
	}
}

func signedIn() *http.Cookie { return &http.Cookie{Name: auth.CookieName, Value: sessionToken} }

func putSettings(s http.Handler, body string) *httptest.ResponseRecorder {
	return send(s, "PUT", "/api/settings", "application/json", body, signedIn())
}

func TestThemeSettings(t *testing.T) {
	s, db := newTestServerStore(t)
	cfg := db.Get()
	if cfg.Theme != "default" || cfg.RiveTheme != "default" || cfg.EnableRive || cfg.SnowEnabled != nil {
		t.Fatalf("defaults: %q %q %v %v", cfg.Theme, cfg.RiveTheme, cfg.EnableRive, cfg.SnowEnabled)
	}
	page := getAnon(s, "/").Body.String()
	if !strings.Contains(page, `<html lang="en" data-theme-slug="default">`) || !strings.Contains(page, `id="theme-css" href="/themes/default/theme.css?v=`) {
		t.Fatal("default theme missing from the page")
	}

	// Anonymous saves are refused; unknown names are explained.
	if rec := send(s, "PUT", "/api/settings", "application/json", `{"theme":"halloween"}`); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	for body, want := range map[string]string{
		`{"theme":"neon"}`:         "default, christmas, halloween",
		`{"rive_theme":"x"}`:       "none, default, halloween",
		`{"theme":""}`:             "default, christmas, halloween",
		`{"theme":"Halloween "}`:   "default, christmas, halloween",
		`{"theme":"../default"}`:   "default, christmas, halloween",
		`{"rive_theme":"../evil"}`: "none, default, halloween",
		`{"theme":1}`:              "",
		`{"base_theme":"classic"}`: "unknown field",
	} {
		rec := putSettings(s, body)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if db.Get().Theme != "default" {
		t.Fatal("bad save changed the theme")
	}

	// The main theme works with Rive off and adds nothing of Rive.
	rec := putSettings(s, `{"theme":"halloween"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"theme": "halloween"`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	page = getAnon(s, "/").Body.String()
	if !strings.Contains(page, `data-theme-slug="halloween">`) || !strings.Contains(page, `href="/themes/halloween/theme.css?v=`) {
		t.Fatal("halloween not applied")
	}
	for _, trace := range append(riveTraces, "snow.js", "fx-layer") {
		if strings.Contains(page, trace) {
			t.Errorf("halloween with Rive off has %q", trace)
		}
	}

	// Rive on with the Halloween pack; "none" drops the header badge and,
	// with no animated card, every trace of Rive.
	if rec := putSettings(s, `{"enable_rive":true,"rive_theme":"halloween"}`); rec.Code != 200 {
		t.Fatalf("rive: %d %s", rec.Code, rec.Body)
	}
	halloween, _ := fs.ReadFile(web.Rive, "outpost-halloween.riv")
	if got := getAnon(s, "/rive/badge.riv").Body.Bytes(); !bytes.Equal(got, halloween) {
		t.Fatal("halloween badge not served")
	}
	if !strings.Contains(getAnon(s, "/").Body.String(), `data-badge="/rive/badge.riv"`) {
		t.Fatal("badge missing")
	}
	putSettings(s, `{"rive_theme":"none"}`)
	page = getAnon(s, "/").Body.String()
	for _, trace := range riveTraces {
		if strings.Contains(page, trace) {
			t.Errorf("Rive theme none, no cards, but the page has %q", trace)
		}
	}
	cfg = db.Get()
	if cfg.Theme != "halloween" || cfg.RiveTheme != "none" || !cfg.EnableRive {
		t.Fatalf("saved %q %q %v", cfg.Theme, cfg.RiveTheme, cfg.EnableRive)
	}
}

// uploadRive posts data as a .riv upload named name.
func uploadRive(h http.Handler, name string, data []byte, signed bool) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/rive", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if signed {
		signIn(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func riveBytes(extra string) []byte { return append([]byte("RIVE\x07\x00\x01"), extra...) }

func TestRiveUploadAndList(t *testing.T) {
	s, db := newTestServerStore(t)
	if rec := uploadRive(s, "a.riv", riveBytes(""), false); rec.Code != 401 {
		t.Fatalf("anonymous upload: %d", rec.Code)
	}
	if rec := getAnon(s, "/api/rive"); rec.Code != 401 {
		t.Fatalf("anonymous list: %d", rec.Code)
	}

	for _, c := range []struct {
		name string
		data []byte
		code int
		want string
	}{
		{"movie.png", riveBytes(""), 400, ".riv"},
		{"movie.riv", nil, 400, "empty"},
		{"movie.riv", []byte("PNG not rive"), 400, "isn't a Rive file"},
		{"movie.riv", []byte("RIVE\x06\x00"), 400, "version 6"},
		{"movie.riv", append(riveBytes(""), make([]byte, MaxRiveUpload)...), 413, "too big"},
	} {
		rec := uploadRive(s, c.name, c.data, true)
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("%s (%d bytes): %d %s", c.name, len(c.data), rec.Code, rec.Body)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(db.Dir(), "rive")); len(entries) != 0 {
		t.Fatalf("rejected uploads left files: %v", entries)
	}

	// A path in the name is dropped and the name made safe.
	rec := uploadRive(s, `..\..\My Movie Watcher (v2).RIV`, riveBytes("one"), true)
	if rec.Code != 200 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	var res struct {
		Asset    riveAssetJSON
		Replaced bool
	}
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Asset.Asset != "custom:my-movie-watcher-v2.riv" || res.Replaced || !strings.HasPrefix(res.Asset.URL, "/rive/custom/my-movie-watcher-v2.riv?v=") {
		t.Fatalf("result %+v", res)
	}
	saved, err := os.ReadFile(filepath.Join(db.Dir(), "rive", "my-movie-watcher-v2.riv"))
	if err != nil || !bytes.Equal(saved, riveBytes("one")) {
		t.Fatalf("saved %q %v", saved, err)
	}

	// The list has the built-in characters and the upload.
	list := send(s, "GET", "/api/rive", "", "", signedIn())
	var l struct {
		Assets   []riveAssetJSON
		Folder   string
		MaxSize  int `json:"max_size"`
		Triggers []string
	}
	json.Unmarshal(list.Body.Bytes(), &l)
	got := []string{}
	for _, a := range l.Assets {
		got = append(got, a.Asset)
	}
	if strings.Join(got, ",") != "ghost.riv,movie-watcher.riv,robot2.riv,custom:my-movie-watcher-v2.riv" ||
		l.Folder != filepath.Join(db.Dir(), "rive") || l.MaxSize != MaxRiveUpload || len(l.Triggers) != 3 {
		t.Fatalf("list %s", list.Body)
	}

	// Uploading the same name again replaces it, with a new URL.
	time.Sleep(10 * time.Millisecond)
	rec = uploadRive(s, "my movie watcher v2.riv", riveBytes("two, longer"), true)
	var res2 struct {
		Asset    riveAssetJSON
		Replaced bool
	}
	json.Unmarshal(rec.Body.Bytes(), &res2)
	if rec.Code != 200 || !res2.Replaced || res2.Asset.URL == res.Asset.URL {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	if got := getAnon(s, res2.Asset.URL).Body.Bytes(); !bytes.Equal(got, riveBytes("two, longer")) {
		t.Fatalf("served %q", got)
	}
}

func TestRiveCardFiles(t *testing.T) {
	s, db := newTestServerStore(t)
	movie, _ := fs.ReadFile(web.Rive, "cards/movie-watcher.riv")
	url, ok := s.riveAssetURL("movie-watcher.riv")
	if !ok || !strings.HasPrefix(url, "/rive/cards/movie-watcher.riv?v=") {
		t.Fatalf("url %q", url)
	}
	rec := getAnon(s, url)
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), movie) ||
		rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" ||
		rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("versioned: %d %v", rec.Code, rec.Header())
	}
	// Without the current version it's revalidated instead.
	for _, u := range []string{"/rive/cards/movie-watcher.riv", "/rive/cards/movie-watcher.riv?v=old"} {
		if cc := getAnon(s, u).Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: %q", u, cc)
		}
	}

	// Only plain .riv names inside the folders are served.
	os.WriteFile(filepath.Join(db.Dir(), "secret.riv"), riveBytes(""), 0o644)
	os.MkdirAll(filepath.Join(db.Dir(), "rive"), 0o755)
	os.WriteFile(filepath.Join(db.Dir(), "rive", "notes.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(db.Dir(), "rive", "empty.riv"), nil, 0o644)
	for _, p := range []string{
		"/rive/cards/nope.riv", "/rive/cards/..%2Foutpost.riv", "/rive/cards/runtime%2Frive.js",
		"/rive/custom/..%2Fsecret.riv", "/rive/custom/..%2F..%2Fsecret.riv", "/rive/custom/notes.txt",
		"/rive/custom/empty.riv", "/rive/custom/Upper.riv", "/rive/custom/.riv", "/rive/custom/missing.riv",
	} {
		if rec := getAnon(s, p); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}

func TestCardAnimationOnThePage(t *testing.T) {
	s, db := newTestServerStore(t)
	ed := editorOf(t, s)
	save := func(rive string) *httptest.ResponseRecorder {
		ed = editorOf(t, s)
		groups, _ := json.Marshal(ed.Groups)
		var gs []map[string]any
		json.Unmarshal(groups, &gs)
		var lg []map[string]any
		for _, g := range gs {
			hosts := []string{}
			for _, sv := range g["services"].([]any) {
				hosts = append(hosts, sv.(map[string]any)["host"].(string))
			}
			lg = append(lg, map[string]any{"name": g["name"], "services": hosts})
		}
		body, _ := json.Marshal(map[string]any{"version": ed.Version, "groups": lg, "hidden": []string{}})
		b := strings.TrimSuffix(string(body), "}") + `,"rive":` + rive + "}"
		return putLayout(s, b, nil)
	}

	// Unknown files and triggers are refused.
	for _, bad := range []string{
		`{"plex.home.arpa":{"asset":"nope.riv","trigger":"hover"}}`,
		`{"plex.home.arpa":{"asset":"custom:nope.riv","trigger":"hover"}}`,
		`{"plex.home.arpa":{"asset":"../../secret.riv","trigger":"hover"}}`,
		`{"plex.home.arpa":{"asset":"movie-watcher.riv","trigger":"click"}}`,
		`{"unknown.host":{"asset":"movie-watcher.riv","trigger":"hover"}}`,
	} {
		if rec := save(bad); rec.Code != 400 {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}

	if rec := save(`{"plex.home.arpa":{"asset":"movie-watcher.riv","trigger":""}}`); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if sv := db.Get().Services["plex.home.arpa"]; sv.RiveAsset != "movie-watcher.riv" || sv.RiveTrigger != "hover" {
		t.Fatalf("stored %+v", sv)
	}
	// Saved, but Rive is off: nothing on the page.
	page := getAnon(s, "/").Body.String()
	for _, trace := range riveTraces {
		if strings.Contains(page, trace) {
			t.Errorf("Rive off, page has %q", trace)
		}
	}

	// On, with no header badge: just the card and the runtime.
	putSettings(s, `{"enable_rive":true,"rive_theme":"none"}`)
	url, _ := s.riveAssetURL("movie-watcher.riv")
	page = getAnon(s, "/").Body.String()
	for _, want := range []string{`data-rive="` + url + `" data-rive-trigger="hover"`, "motion.js", "data-rive-runtime=", "motion-toggle"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	if strings.Count(page, "data-rive=") != 1 || strings.Contains(page, "brand-mark") {
		t.Error("only the Plex card should be animated, and no badge")
	}

	// Swap to an upload, playing always.
	uploadRive(s, "popcorn.riv", riveBytes("custom"), true)
	if rec := save(`{"plex.home.arpa":{"asset":"custom:popcorn.riv","trigger":"always"}}`); rec.Code != 200 {
		t.Fatalf("swap: %d %s", rec.Code, rec.Body)
	}
	page = getAnon(s, "/").Body.String()
	if !strings.Contains(page, `data-rive="/rive/custom/popcorn.riv?v=`) || !strings.Contains(page, `data-rive-trigger="always"`) {
		t.Fatal("swap not on the page")
	}
	// A deleted upload just drops the animation.
	os.Remove(filepath.Join(db.Dir(), "rive", "popcorn.riv"))
	if strings.Contains(getAnon(s, "/").Body.String(), "data-rive=") {
		t.Fatal("missing file still animated")
	}

	// Removing it clears both fields.
	if rec := save(`{"plex.home.arpa":{"asset":"","trigger":"always"}}`); rec.Code != 200 {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	if sv := db.Get().Services["plex.home.arpa"]; sv.RiveAsset != "" {
		t.Fatalf("not cleared %+v", sv)
	}
}

func TestThemesAndCardAnimationsSurviveBackupRestore(t *testing.T) {
	s, db := newTestServerStore(t)
	putSettings(s, `{"theme":"halloween","enable_rive":true,"rive_theme":"halloween"}`)
	ed := editorOf(t, s)
	body := `{"version":"` + ed.Version + `","groups":[{"name":"Media","services":["plex.home.arpa"]}],"hidden":[],
	  "rive":{"plex.home.arpa":{"asset":"ghost.riv","trigger":"focus"}}}`
	if rec := putLayout(s, body, nil); rec.Code != 200 {
		t.Fatalf("layout: %d %s", rec.Code, rec.Body)
	}
	backup := send(s, "GET", "/api/backup", "", "", signedIn())
	if backup.Code != 200 {
		t.Fatalf("backup: %d", backup.Code)
	}
	putSettings(s, `{"theme":"default","enable_rive":false,"rive_theme":"default"}`)
	ed = editorOf(t, s)
	putLayout(s, `{"version":"`+ed.Version+`","groups":[{"name":"Media","services":["plex.home.arpa"]}],"hidden":[],
	  "rive":{"plex.home.arpa":{"asset":"","trigger":""}}}`, nil)

	if rec := restoreReq(s, "file", bytes.NewReader(backup.Body.Bytes()), nil); rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	cfg := db.Get()
	sv := cfg.Services["plex.home.arpa"]
	if cfg.Theme != "halloween" || cfg.RiveTheme != "halloween" || !cfg.EnableRive || sv.RiveAsset != "ghost.riv" || sv.RiveTrigger != "focus" {
		t.Fatalf("restored %q %q %v %+v", cfg.Theme, cfg.RiveTheme, cfg.EnableRive, sv)
	}
	if page := getAnon(s, "/").Body.String(); !strings.Contains(page, `data-rive-trigger="focus"`) || !strings.Contains(page, `data-theme-slug="halloween">`) {
		t.Fatal("restored settings not on the page")
	}
}
