package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/web"
)

// uploadTheme posts a theme upload; fields holds optional slug and name.
func uploadTheme(h http.Handler, filename string, data []byte, fields map[string]string, signed bool) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", filename)
	fw.Write(data)
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/themes", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if signed {
		signIn(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type zipEntry struct{ name, body string }

func zipOf(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type themeList struct {
	Themes      []themeInfo `json:"themes"`
	Active      string      `json:"active"`
	Saved       string      `json:"saved"`
	SnowEnabled *bool       `json:"snow_enabled"`
	Folder      string      `json:"folder"`
}

func listThemesReq(t *testing.T, s http.Handler) themeList {
	t.Helper()
	rec := get(t, s, "/api/themes")
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var l themeList
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestThemesSeededWithoutOverwriting(t *testing.T) {
	s, _ := newTestServerStore(t)
	root := s.themesRoot()
	for _, slug := range []string{"default", "christmas", "halloween"} {
		if _, err := os.Stat(filepath.Join(root, slug, "theme.css")); err != nil {
			t.Fatalf("%s not seeded: %v", slug, err)
		}
	}
	// An admin's edit survives the next start; a deleted file comes back.
	edited := filepath.Join(root, "christmas", "theme.css")
	os.WriteFile(edited, []byte(":root { --accent: #123456; }"), 0o644)
	os.Remove(filepath.Join(root, "halloween", "theme.json"))
	if err := s.seedThemes(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(edited); string(b) != ":root { --accent: #123456; }" {
		t.Fatalf("seeding overwrote an edit: %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, "halloween", "theme.json")); err != nil {
		t.Fatal("deleted built-in file not restored")
	}
}

func TestThemeFileServing(t *testing.T) {
	s, _ := newTestServerStore(t)
	l := listThemesReq(t, s)
	var xmas themeInfo
	for _, th := range l.Themes {
		if th.Slug == "christmas" {
			xmas = th
		}
	}
	if xmas.Name != "Christmas" || !xmas.Snow || !xmas.Builtin || len(xmas.Swatch) == 0 {
		t.Fatalf("christmas: %+v", xmas)
	}

	// Anonymous visitors can load theme files: the page needs them.
	rec := getAnon(s, xmas.URL)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/css; charset=utf-8" ||
		!strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || !strings.Contains(rec.Body.String(), "--accent") {
		t.Fatalf("theme.css: %d %v", rec.Code, rec.Header())
	}
	if rec := getAnon(s, "/themes/christmas/theme.css"); rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("unversioned: %d %v", rec.Code, rec.Header())
	}
	if rec := getAnon(s, "/themes/christmas/theme.json"); rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("theme.json: %d %v", rec.Code, rec.Header())
	}

	// Nothing outside a theme folder, no symlinks, only allowed types.
	root := s.themesRoot()
	os.WriteFile(filepath.Join(root, "christmas", "notes.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(root, "christmas", "evil.svg"), []byte("<svg/>"), 0o644)
	os.WriteFile(filepath.Join(filepath.Dir(root), "secret.css"), []byte("x"), 0o644)
	os.Symlink(filepath.Join(filepath.Dir(root), "secret.css"), filepath.Join(root, "christmas", "link.css"))
	for _, p := range []string{
		"/themes/christmas/notes.txt",
		"/themes/christmas/evil.svg",
		"/themes/christmas/link.css",
		"/themes/christmas/.hidden.css",
		"/themes/../secret.css",
		"/themes/christmas/..%2f..%2fsecret.css",
		"/themes/%2e%2e/secret.css",
		"/themes/Christmas/theme.css",
		"/themes/nope/theme.css",
		"/themes/christmas/" + strings.Repeat("a", 120) + ".css",
	} {
		if rec := getAnon(s, p); rec.Code == 200 {
			t.Errorf("%s served", p)
		}
	}
}

func TestThemeListAndUploadNeedSignIn(t *testing.T) {
	s := newTestServer(t)
	if rec := getAnon(s, "/api/themes"); rec.Code != 401 {
		t.Fatalf("anonymous list: %d", rec.Code)
	}
	if rec := uploadTheme(s, "x.css", []byte(":root{}"), nil, false); rec.Code != 401 {
		t.Fatalf("anonymous upload: %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(s.themesRoot(), "x")); err == nil {
		t.Fatal("anonymous upload installed a theme")
	}
	// A cross-site form post is refused even with a session.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "x.css")
	fw.Write([]byte(":root{}"))
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/themes", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "https://evil.example")
	signIn(req)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code == 200 {
		t.Fatal("cross-origin upload accepted")
	}
}

func TestThemeUploadCSSAndZip(t *testing.T) {
	s, db := newTestServerStore(t)

	rec := uploadTheme(s, "My Neon Theme.css", []byte(":root { --accent: #ff00aa; }"), nil, true)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"slug": "my-neon-theme"`) || !strings.Contains(rec.Body.String(), `"replaced": false`) {
		t.Fatalf("css upload: %d %s", rec.Code, rec.Body)
	}
	// A zip of a folder, with theme.json and an image; the name field wins.
	z := zipOf(t,
		zipEntry{"aurora/", ""},
		zipEntry{"aurora/theme.css", ":root { --bg: #001; background-image: url(bg.png); }"},
		zipEntry{"aurora/theme.json", `{"name":"Ignored","description":"Northern lights","snow":true,"swatch":["#001122","red","#abc"]}`},
		zipEntry{"aurora/bg.png", "\x89PNG"},
		zipEntry{"__MACOSX/aurora/._theme.css", "junk"},
		zipEntry{"aurora/.DS_Store", "junk"},
	)
	rec = uploadTheme(s, "aurora.zip", z, map[string]string{"name": "Aurora"}, true)
	if rec.Code != 200 {
		t.Fatalf("zip upload: %d %s", rec.Code, rec.Body)
	}
	l := listThemesReq(t, s)
	var slugs []string
	var aurora themeInfo
	for _, th := range l.Themes {
		slugs = append(slugs, th.Slug)
		if th.Slug == "aurora" {
			aurora = th
		}
	}
	if strings.Join(slugs, ",") != "default,christmas,halloween,aurora,my-neon-theme" {
		t.Fatalf("order: %v", slugs)
	}
	if aurora.Name != "Aurora" || aurora.Description != "Northern lights" || !aurora.Snow || aurora.Builtin ||
		strings.Join(aurora.Swatch, ",") != "#001122,#abc" {
		t.Fatalf("aurora: %+v", aurora)
	}
	if rec := getAnon(s, "/themes/aurora/bg.png"); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("image: %d %v", rec.Code, rec.Header())
	}
	if _, err := os.Stat(filepath.Join(s.themesRoot(), "aurora", ".DS_Store")); err == nil {
		t.Fatal("hidden file installed")
	}

	// Select it: the page links it, and its snow default applies.
	if rec := putSettings(s, `{"theme":"aurora"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"snow": true`) {
		t.Fatalf("select: %d %s", rec.Code, rec.Body)
	}
	page := getAnon(s, "/").Body.String()
	if !strings.Contains(page, `href="`+aurora.URL+`"`) || !strings.Contains(page, `snow.js`) {
		t.Fatal("uploaded theme not on the page")
	}

	// Replacing it changes the URL, so browsers fetch the new file.
	rec = uploadTheme(s, "whatever.css", []byte(":root { --bg: #002; }"), map[string]string{"slug": "aurora"}, true)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"replaced": true`) {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	if b, _ := os.ReadFile(filepath.Join(s.themesRoot(), "aurora", "theme.css")); string(b) != ":root { --bg: #002; }" {
		t.Fatalf("not replaced: %q", b)
	}
	if _, err := os.Stat(filepath.Join(s.themesRoot(), "aurora", "bg.png")); err == nil {
		t.Fatal("old files left behind")
	}
	if page := getAnon(s, "/").Body.String(); strings.Contains(page, aurora.URL) {
		t.Fatal("same URL after replacing")
	}
	entries, _ := os.ReadDir(s.themesRoot())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("leftover %s", e.Name())
		}
	}
	if db.Get().Theme != "aurora" {
		t.Fatal("theme setting lost")
	}
}

func TestThemeUploadRejects(t *testing.T) {
	s := newTestServer(t)
	big := bytes.Repeat([]byte("a"), MaxThemeUpload+1)
	bomb := zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{"big.png", strings.Repeat("\x00", MaxThemeUpload+10)})
	cases := []struct {
		name   string
		file   string
		data   []byte
		fields map[string]string
		code   int
		want   string
	}{
		{"wrong type", "theme.txt", []byte(":root{}"), nil, 400, ".css"},
		{"empty", "x.css", nil, nil, 400, "empty"},
		{"blank css", "x.css", []byte("  \n"), nil, 400, "empty"},
		{"binary", "x.css", []byte("\x00\x01"), nil, 400, "UTF-8"},
		{"not utf-8", "x.css", []byte(":root{} \xff\xfe"), nil, 400, "UTF-8"},
		{"bad slug", "x.css", []byte(":root{}"), map[string]string{"slug": "Bad Slug"}, 400, "lower-case"},
		{"slug traversal", "x.css", []byte(":root{}"), map[string]string{"slug": "../x"}, 400, "lower-case"},
		{"slug backslash", "x.css", []byte(":root{}"), map[string]string{"slug": `a\b`}, 400, "lower-case"},
		{"built-in", "christmas.css", []byte(":root{}"), nil, 409, "built-in"},
		{"built-in slug", "x.css", []byte(":root{}"), map[string]string{"slug": "default"}, 409, "built-in"},
		{"too big", "x.css", big, nil, 413, "too big"},
		{"zip bomb", "x.zip", bomb, nil, 413, "too big"},
		{"not a zip", "x.zip", []byte("PK nope"), nil, 400, "can't be read"},
		{"zip no css", "x.zip", zipOf(t, zipEntry{"theme.json", "{}"}), nil, 400, "no theme.css"},
		{"zip slip", "x.zip", zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{"../evil.css", "x"}), nil, 400, ""},
		{"zip slip deep", "x.zip", zipOf(t, zipEntry{"a/theme.css", ":root{}"}, zipEntry{"a/../../evil.css", "x"}), nil, 400, ""},
		{"zip absolute", "x.zip", zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{"/etc/evil.css", "x"}), nil, 400, ""},
		{"zip backslash", "x.zip", zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{`..\evil.css`, "x"}), nil, 400, ""},
		{"zip drive", "x.zip", zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{"C:evil.css", "x"}), nil, 400, ""},
		{"zip nested", "x.zip", zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{"img/a.png", "x"}), nil, 400, ""},
		{"zip svg", "x.zip", zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{"a.svg", "<svg/>"}), nil, 400, ""},
		{"zip bad json", "x.zip", zipOf(t, zipEntry{"theme.css", ":root{}"}, zipEntry{"theme.json", "{"}), nil, 400, "JSON"},
	}
	for _, c := range cases {
		rec := uploadTheme(s, c.file, c.data, c.fields, true)
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	// Nothing was installed or written outside the themes folder.
	if l := listThemesReq(t, s); len(l.Themes) != 3 {
		t.Fatalf("themes after rejects: %+v", l.Themes)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.themesRoot()), "evil.css")); err == nil {
		t.Fatal("zip slip wrote a file")
	}
	entries, _ := os.ReadDir(s.themesRoot())
	if len(entries) != 3 {
		t.Fatalf("leftovers in themes folder: %d", len(entries))
	}
}

func TestSnowSetting(t *testing.T) {
	s, db := newTestServerStore(t)
	hasSnow := func() bool {
		page := getAnon(s, "/").Body.String()
		on := strings.Contains(page, "/static/snow.js")
		if on != strings.Contains(page, `id="fx-layer"`) || on != strings.Contains(page, `data-snow="on"`) {
			t.Fatal("snow script, layer and flag disagree")
		}
		return on
	}
	if hasSnow() {
		t.Fatal("snow on the default theme")
	}
	// Christmas snows by default; the footer switch appears with it.
	putSettings(s, `{"theme":"christmas"}`)
	if !hasSnow() || !strings.Contains(getAnon(s, "/").Body.String(), `id="motion-toggle"`) {
		t.Fatal("no snow on christmas")
	}
	for _, c := range []struct {
		body string
		want bool
		set  string
	}{
		{`{"snow_enabled":false}`, false, "off"},
		{`{"theme":"default"}`, false, "off"},
		{`{"snow_enabled":true}`, true, "on"},
		{`{"snow_enabled":null}`, false, "theme"},
		{`{"theme":"christmas","snow_enabled":null}`, true, "theme"},
	} {
		rec := putSettings(s, c.body)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", c.body, rec.Code, rec.Body)
		}
		if hasSnow() != c.want || snowSetting(db.Get()) != c.set {
			t.Errorf("%s: snow %v, setting %s", c.body, !c.want, snowSetting(db.Get()))
		}
	}
	for _, body := range []string{`{"snow_enabled":"yes"}`, `{"snow_enabled":1}`} {
		if rec := putSettings(s, body); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	// The Admin panel shows the saved choice.
	putSettings(s, `{"snow_enabled":false}`)
	if page := get(t, s, "/").Body.String(); !strings.Contains(page, `<option value="off" selected>`) {
		t.Fatal("snow select not showing off")
	}
}

func TestMissingThemeFallsBackToDefault(t *testing.T) {
	s, db := newTestServerStore(t)
	if rec := uploadTheme(s, "gone.css", []byte(":root{}"), nil, true); rec.Code != 200 {
		t.Fatalf("upload: %d", rec.Code)
	}
	putSettings(s, `{"theme":"gone"}`)
	os.RemoveAll(filepath.Join(s.themesRoot(), "gone"))
	page := getAnon(s, "/").Body.String()
	if !strings.Contains(page, `data-theme-slug="default"`) || !strings.Contains(page, `/themes/default/theme.css?v=`) {
		t.Fatal("no fallback to default")
	}
	if db.Get().Theme != "gone" {
		t.Fatal("fallback changed the saved setting")
	}
	if l := listThemesReq(t, s); l.Active != "default" || l.Saved != "gone" {
		t.Fatalf("list: %+v", l)
	}
	// With no theme files at all the page still renders, on style.css alone.
	os.RemoveAll(s.themesRoot())
	rec := getAnon(s, "/")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `id="theme-css"`) {
		t.Fatalf("no themes: %d", rec.Code)
	}
}

func TestThemeAndSnowSurviveBackupRestore(t *testing.T) {
	s, db := newTestServerStore(t)
	putSettings(s, `{"theme":"christmas","snow_enabled":false}`)
	backup := send(s, "GET", "/api/backup", "", "", signedIn())
	if backup.Code != 200 {
		t.Fatalf("backup: %d", backup.Code)
	}
	putSettings(s, `{"theme":"halloween","snow_enabled":true}`)
	if rec := restoreReq(s, "file", bytes.NewReader(backup.Body.Bytes()), nil); rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	cfg := db.Get()
	if cfg.Theme != "christmas" || cfg.SnowEnabled == nil || *cfg.SnowEnabled {
		t.Fatalf("restored %q %v", cfg.Theme, cfg.SnowEnabled)
	}
	if page := getAnon(s, "/").Body.String(); !strings.Contains(page, `data-theme-slug="christmas"`) || strings.Contains(page, "snow.js") {
		t.Fatal("restored theme not on the page")
	}
}

func TestThemeSlugFromFileName(t *testing.T) {
	for in, want := range map[string]string{
		"My Theme (v2)": "my-theme-v2",
		"__x__":         "x",
		"...":           "custom",
		"ÜBER":          "ber",
		"a--b":          "a-b",
	} {
		if got := themeSlug(in); got != want {
			t.Errorf("themeSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUnchangedBuiltinThemeFilesAreUpgraded(t *testing.T) {
	s, _ := newTestServerStore(t)
	dst := filepath.Join(s.themesRoot(), "christmas", "theme.css")
	current, _ := os.ReadFile(dst)

	// Pretend an earlier release shipped this exact file.
	old := []byte(":root { --bg: #000; } /* an earlier release */\n")
	sum := sha256.Sum256(old)
	saved := shippedThemeFiles
	shippedThemeFiles = map[string][]string{"christmas/theme.css": {hex.EncodeToString(sum[:])}}
	t.Cleanup(func() { shippedThemeFiles = saved })

	os.WriteFile(dst, old, 0o644)
	if err := s.seedThemes(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); !bytes.Equal(b, current) {
		t.Fatal("an unedited earlier version wasn't upgraded")
	}

	// An edited file is the admin's: left alone.
	edited := append(old, []byte(".card { color: red; }\n")...)
	os.WriteFile(dst, edited, 0o644)
	if err := s.seedThemes(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); !bytes.Equal(b, edited) {
		t.Fatal("an edited file was overwritten")
	}
	entries, _ := os.ReadDir(filepath.Dir(dst))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("leftover %s", e.Name())
		}
	}
}

// The current built-in files must never be listed as old versions, or
// they'd be rewritten on every start.
func TestShippedThemeHashesAreOld(t *testing.T) {
	for p, sums := range shippedThemeFiles {
		data, err := fs.ReadFile(web.Themes, p)
		if err != nil {
			t.Fatalf("%s isn't a built-in file: %v", p, err)
		}
		sum := sha256.Sum256(data)
		for _, h := range sums {
			if h == hex.EncodeToString(sum[:]) {
				t.Errorf("%s: the current version is listed as an old one", p)
			}
			if len(h) != 64 {
				t.Errorf("%s: bad hash %q", p, h)
			}
		}
	}
}
