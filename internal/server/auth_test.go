package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"golang.org/x/crypto/bcrypt"
)

const testPassword = "family-admin"

var testHash = func() string {
	h, _ := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	return string(h)
}()

// currentAuth and sessionToken let the shared helpers sign requests in.
var sessionToken string

func testAuth(t *testing.T) *auth.Authenticator {
	t.Helper()
	a := auth.New(func() string { return testHash }, 0)
	tok, _, err := a.Login(testPassword, "test")
	if err != nil {
		t.Fatal(err)
	}
	sessionToken = tok
	return a
}

func signIn(r *http.Request) {
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: sessionToken})
}

func send(h http.Handler, method, path, contentType, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWritesRequireSignIn(t *testing.T) {
	s, store := newTestServerStore(t)
	before, _ := os.ReadFile(store.Path())
	for _, c := range []struct{ method, path, ctype, body string }{
		{"GET", "/api/layout", "", ""},
		{"PUT", "/api/layout", "application/json", `{"groups":[{"name":"X","services":["nas.lan"]}]}`},
		{"POST", "/api/icons", "multipart/form-data; boundary=x", "--x--"},
		{"PUT", "/api/settings", "application/json", `{"title":"Hacked"}`},
	} {
		for _, cookie := range []*http.Cookie{nil, {Name: auth.CookieName, Value: "forged"}} {
			var rec *httptest.ResponseRecorder
			if cookie == nil {
				rec = send(s, c.method, c.path, c.ctype, c.body)
			} else {
				rec = send(s, c.method, c.path, c.ctype, c.body, cookie)
			}
			var e map[string]string
			if rec.Code != http.StatusUnauthorized || json.Unmarshal(rec.Body.Bytes(), &e) != nil || e["error"] == "" {
				t.Errorf("%s %s (cookie %v): %d %s", c.method, c.path, cookie != nil, rec.Code, rec.Body)
			}
		}
	}
	if after, _ := os.ReadFile(store.Path()); string(after) != string(before) {
		t.Fatal("anonymous requests changed config.toml")
	}
	// The dashboard itself and its JSON stay public.
	for _, p := range []string{"/", "/api/services", "/healthz", "/api/auth/status"} {
		if rec := getAnon(s, p); rec.Code != 200 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}

func TestLoginLogoutFlow(t *testing.T) {
	s, _ := newTestServerStore(t)
	page := getAnon(s, "/").Body.String()
	if !strings.Contains(page, `data-signed-in="false"`) || !strings.Contains(page, `data-auth-configured="true"`) {
		t.Fatal("page should say signed out and configured")
	}

	if rec := send(s, "POST", "/api/auth/login", "application/json", `{"password":"nope"}`); rec.Code != http.StatusUnauthorized ||
		!strings.Contains(rec.Body.String(), "isn't right") || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("wrong password: %d %s", rec.Code, rec.Body)
	}
	rec := send(s, "POST", "/api/auth/login", "application/json", `{"password":"`+testPassword+`"}`)
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	cookie := rec.Result().Cookies()[0]
	if cookie.Name != auth.CookieName || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie %+v", cookie)
	}

	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `data-signed-in="true"`) {
		t.Fatal("page should say signed in")
	}
	if rec := send(s, "GET", "/api/layout", "", "", cookie); rec.Code != 200 {
		t.Fatalf("layout with cookie: %d", rec.Code)
	}

	out := send(s, "POST", "/api/auth/logout", "", "", cookie)
	if out.Code != http.StatusNoContent || out.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("logout: %d %v", out.Code, out.Result().Cookies())
	}
	if rec := send(s, "GET", "/api/layout", "", "", cookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie still works after logout: %d", rec.Code)
	}

	// Sign-in from another site is refused.
	req = httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"password":"`+testPassword+`"}`))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("cross-site login: %d", w.Code)
	}
}

func TestLoginRateLimitAndUnconfigured(t *testing.T) {
	s, _ := newTestServerStore(t)
	var last *httptest.ResponseRecorder
	for i := 0; i < 6; i++ {
		last = send(s, "POST", "/api/auth/login", "application/json", `{"password":"guess"}`)
	}
	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limit: %d %v", last.Code, last.Header())
	}

	s2, _ := newTestServerStore(t)
	s2.auth = auth.New(func() string { return "" }, 0)
	rec := send(s2, "POST", "/api/auth/login", "application/json", `{"password":"x"}`)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "OUTPOST_ADMIN_PASSWORD_HASH") {
		t.Fatalf("unconfigured: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(getAnon(s2, "/").Body.String(), `data-auth-configured="false"`) {
		t.Error("page should say not configured")
	}
}

func TestSettingsTitle(t *testing.T) {
	s, store := newTestServerStore(t)
	c := &http.Cookie{Name: auth.CookieName, Value: sessionToken}
	editorVersion := editorOf(t, s).Version

	rec := send(s, "PUT", "/api/settings", "application/json", `{"title":"  The Smiths  "}`, c)
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var res map[string]string
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res["title"] != "The Smiths" || res["previous_version"] != editorVersion || res["version"] == editorVersion {
		t.Fatalf("response %v (editor version %s)", res, editorVersion)
	}
	if store.Get().Title != "The Smiths" {
		t.Fatal("title not in memory")
	}
	data, _ := os.ReadFile(store.Path())
	if !strings.Contains(string(data), "title = 'The Smiths'") {
		t.Fatalf("title not written:\n%s", data)
	}
	if !strings.Contains(getAnon(s, "/").Body.String(), "<title>The Smiths</title>") {
		t.Error("page title not updated")
	}

	// A hand edit made just before is kept, not overwritten.
	os.WriteFile(store.Path(), []byte(strings.Replace(string(data), "show_unconfigured = true", "show_unconfigured = false", 1)), 0o644)
	if rec := send(s, "PUT", "/api/settings", "application/json", `{"title":"Again"}`, c); rec.Code != 200 {
		t.Fatalf("second save: %d %s", rec.Code, rec.Body)
	}
	if cfg := store.Get(); cfg.Title != "Again" || cfg.Defaults.ShowUnconfigured {
		t.Fatalf("hand edit lost: %+v", cfg.Defaults)
	}

	for _, body := range []string{`{"title":"   "}`, `{"title":"` + strings.Repeat("x", 101) + `"}`, `{"title":"a\u0000b"}`, `{"title":"x","extra":1}`} {
		if rec := send(s, "PUT", "/api/settings", "application/json", body, c); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if store.Get().Title != "Again" {
		t.Fatal("rejected title changed state")
	}
}
