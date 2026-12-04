package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// newSetupServer returns a server whose password lives in the database,
// with none set yet, as on a fresh install.
func newSetupServer(t *testing.T) (*Server, *store.DB) {
	t.Helper()
	s, db := newTestServerAuth(t, func(db *store.DB) *auth.Authenticator { return auth.New(db.AdminHash, 0) })
	s.SetPasswordSource(func() string { return "" })
	return s, db
}

func cookieFrom(t *testing.T, rec interface{ Result() *http.Response }) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName && c.Value != "" {
			return c
		}
	}
	t.Fatal("no session cookie set")
	return nil
}

func TestFirstRunSetup(t *testing.T) {
	s, db := newSetupServer(t)
	var st map[string]bool
	json.Unmarshal(getAnon(s, "/api/auth/status").Body.Bytes(), &st)
	if !st["setup_required"] || st["configured"] {
		t.Fatalf("status %v", st)
	}
	if !strings.Contains(getAnon(s, "/").Body.String(), `data-setup-required="true"`) {
		t.Fatal("page doesn't ask for setup")
	}
	if rec := send(s, "POST", "/api/auth/login", "application/json", `{"password":"anything"}`); rec.Code != http.StatusConflict {
		t.Fatalf("login before setup: %d %s", rec.Code, rec.Body)
	}

	for _, c := range []struct {
		body, site string
		status     int
	}{
		{`{"password":"short"}`, "", 400},
		{`{"password":"` + strings.Repeat("x", 73) + `"}`, "", 400},
		{`{"password":"long enough","extra":1}`, "", 400},
		{`{"password":"long enough"}`, "cross-site", 403},
	} {
		r := httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(c.body))
		r.Header.Set("Content-Type", "application/json")
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		req := httptest.NewRecorder()
		s.ServeHTTP(req, r)
		if req.Code != c.status {
			t.Errorf("%s: %d %s", c.body, req.Code, req.Body)
		}
	}
	if db.AdminHash() != "" {
		t.Fatal("rejected setup stored a password")
	}

	rec := send(s, "POST", "/api/auth/setup", "application/json", `{"password":"correct horse"}`)
	if rec.Code != 200 {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	c := cookieFrom(t, rec)
	if send(s, "GET", "/api/layout", "", "", c).Code != 200 {
		t.Fatal("setup didn't sign in")
	}
	// Setup is over: nobody can take over by running it again.
	if rec := send(s, "POST", "/api/auth/setup", "application/json", `{"password":"attacker pw"}`); rec.Code != http.StatusConflict {
		t.Fatalf("second setup: %d", rec.Code)
	}
	if strings.Contains(getAnon(s, "/").Body.String(), `data-setup-required="true"`) {
		t.Fatal("page still asks for setup")
	}
	if send(s, "POST", "/api/auth/login", "application/json", `{"password":"correct horse"}`).Code != 200 {
		t.Fatal("can't sign in with the new password")
	}
}

func TestChangePassword(t *testing.T) {
	s, _ := newSetupServer(t)
	old := cookieFrom(t, send(s, "POST", "/api/auth/setup", "application/json", `{"password":"first password"}`))
	other := cookieFrom(t, send(s, "POST", "/api/auth/login", "application/json", `{"password":"first password"}`))

	if rec := send(s, "PUT", "/api/auth/password", "application/json", `{"current":"first password","new":"next password"}`); rec.Code != 401 {
		t.Fatalf("anonymous change: %d", rec.Code)
	}
	if rec := send(s, "PUT", "/api/auth/password", "application/json", `{"current":"wrong","new":"next password"}`, old); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "current password") {
		t.Fatalf("wrong current: %d %s", rec.Code, rec.Body)
	}
	if rec := send(s, "PUT", "/api/auth/password", "application/json", `{"current":"first password","new":"short"}`, old); rec.Code != 400 {
		t.Fatalf("short new: %d", rec.Code)
	}

	rec := send(s, "PUT", "/api/auth/password", "application/json", `{"current":"first password","new":"next password"}`, old)
	if rec.Code != 200 {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	fresh := cookieFrom(t, rec)
	if send(s, "GET", "/api/layout", "", "", fresh).Code != 200 {
		t.Fatal("the session that changed the password should stay signed in")
	}
	for name, c := range map[string]*http.Cookie{"old": old, "other": other} {
		if send(s, "GET", "/api/layout", "", "", c).Code != 401 {
			t.Errorf("%s session survived the change", name)
		}
	}
	if send(s, "POST", "/api/auth/login", "application/json", `{"password":"first password"}`).Code != 401 {
		t.Fatal("old password still works")
	}
}

func TestPasswordSetOutsideTheApp(t *testing.T) {
	s, db := newTestServerStore(t) // password from the "environment"
	s.SetPasswordSource(func() string { return "the OUTPOST_ADMIN_PASSWORD_HASH environment variable" })
	if rec := send(s, "POST", "/api/auth/setup", "application/json", `{"password":"long enough"}`); rec.Code != http.StatusConflict {
		t.Fatalf("setup: %d", rec.Code)
	}
	rec := send(s, "PUT", "/api/auth/password", "application/json", `{"current":"`+testPassword+`","new":"next password"}`,
		&http.Cookie{Name: auth.CookieName, Value: sessionToken})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "OUTPOST_ADMIN_PASSWORD_HASH") {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if db.AdminHash() != "" {
		t.Fatal("password stored in the database")
	}
	page := get(t, s, "/").Body.String()
	if strings.Contains(page, `data-setup-required="true"`) || !strings.Contains(page, "OUTPOST_ADMIN_PASSWORD_HASH environment variable") {
		t.Fatal("page should explain where the password is set")
	}
}
