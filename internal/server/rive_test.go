package server

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
var riveTraces = []string{"motion.js", "/rive/", "brand-mark", "<canvas", "motion-toggle"}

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
	if !strings.Contains(page.Body.String(), `<img src="/static/icons/outpost.svg" alt="" width="32" height="32">`) {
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
		`data-runtime="/rive/canvas-lite-` + web.RiveRuntimeVersion + `/rive.js"`,
		`data-wasm="/rive/canvas-lite-` + web.RiveRuntimeVersion + `/rive.wasm"`,
		`data-badge="/rive/badge.riv"`,
		`data-warning="false"`,
		`id="motion-toggle"`,
		// The static logo stays, the same size, as the fallback.
		`<img src="/static/icons/outpost.svg" alt="" width="32" height="32">`,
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
