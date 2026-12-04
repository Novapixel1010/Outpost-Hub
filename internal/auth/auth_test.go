package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Low bcrypt cost keeps the tests fast.
func testHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(h)
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newAuth(t *testing.T, hash *string) (*Authenticator, *clock) {
	a := New(func() string { return *hash }, time.Hour)
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	a.now = c.now
	return a, c
}

func TestLoginAndSessions(t *testing.T) {
	hash := testHash(t, "correct horse")
	a, clk := newAuth(t, &hash)
	if !a.Configured() {
		t.Fatal("should be configured")
	}

	if _, _, err := a.Login("wrong", "ip1"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	// Too-long input gets the same answer, never a different error.
	if _, _, err := a.Login(strings.Repeat("x", 500), "ip1"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("long password: %v", err)
	}

	tok, exp, err := a.Login("correct horse", "ip1")
	if err != nil || tok == "" || !exp.Equal(clk.t.Add(time.Hour)) {
		t.Fatalf("login: %q %v %v", tok, exp, err)
	}
	if !a.Valid(tok) || a.Valid(tok+"x") || a.Valid("") {
		t.Fatal("token validity")
	}
	tok2, _, _ := a.Login("correct horse", "ip2")
	if tok2 == tok {
		t.Fatal("tokens must be unique")
	}

	a.Logout(tok)
	if a.Valid(tok) || !a.Valid(tok2) {
		t.Fatal("logout should end only that session")
	}

	clk.advance(time.Hour)
	if a.Valid(tok2) {
		t.Fatal("expired session still valid")
	}
}

func TestPasswordChangeEndsSessions(t *testing.T) {
	hash := testHash(t, "one")
	a, _ := newAuth(t, &hash)
	tok, _, err := a.Login("one", "ip")
	if err != nil {
		t.Fatal(err)
	}
	hash = testHash(t, "two")
	if a.Valid(tok) {
		t.Fatal("session survived a password change")
	}
	hash = ""
	if a.Configured() || a.Valid(tok) {
		t.Fatal("removing the password must lock editing")
	}
	if _, _, err := a.Login("one", "ip"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v", err)
	}
}

func TestRateLimit(t *testing.T) {
	hash := testHash(t, "pw")
	a, clk := newAuth(t, &hash)
	for i := 0; i < freeFailures; i++ {
		if _, _, err := a.Login("bad", "ip"); !errors.Is(err, ErrInvalidPassword) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Locked now, even for the right password, without running bcrypt.
	var tm *TooManyAttemptsError
	if _, _, err := a.Login("pw", "ip"); !errors.As(err, &tm) || tm.RetryAfter != baseLockout {
		t.Fatalf("expected lockout, got %v", err)
	}
	// Other clients are unaffected.
	if _, _, err := a.Login("pw", "other"); err != nil {
		t.Fatalf("other client: %v", err)
	}
	clk.advance(baseLockout)
	if _, _, err := a.Login("bad", "ip"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("after wait: %v", err)
	}
	// The next lockout is twice as long.
	if _, _, err := a.Login("pw", "ip"); !errors.As(err, &tm) || tm.RetryAfter != 2*baseLockout {
		t.Fatalf("expected longer lockout, got %v", err)
	}
	clk.advance(2 * baseLockout)
	if _, _, err := a.Login("pw", "ip"); err != nil {
		t.Fatalf("correct password after wait: %v", err)
	}
	// Success resets the count.
	if _, _, err := a.Login("bad", "ip"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("after reset: %v", err)
	}
}

func TestMiddlewareAndCookies(t *testing.T) {
	hash := testHash(t, "pw")
	a, _ := newAuth(t, &hash)
	a.now = time.Now // cookies use the real clock
	protected := a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/x", nil))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "sign in") {
		t.Fatalf("anonymous: %d %s", rec.Code, rec.Body)
	}

	tok, exp, _ := a.Login("pw", "ip")
	login := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	SetCookie(login, req, tok, exp)
	c := login.Result().Cookies()[0]
	if c.Name != CookieName || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("cookie flags: %+v", c)
	}
	plain := httptest.NewRecorder()
	SetCookie(plain, httptest.NewRequest(http.MethodPost, "/login", nil), tok, exp)
	if plain.Result().Cookies()[0].Secure {
		t.Error("plain HTTP must not set Secure, or the browser drops the cookie")
	}

	rec = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r.AddCookie(c)
	protected.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("signed in: %d", rec.Code)
	}

	out := httptest.NewRecorder()
	ClearCookie(out, req)
	if cc := out.Result().Cookies()[0]; cc.MaxAge >= 0 || cc.Value != "" {
		t.Fatalf("clear cookie: %+v", cc)
	}
}

func TestSessionCapAndConcurrency(t *testing.T) {
	hash := testHash(t, "pw")
	a, _ := newAuth(t, &hash)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, _, err := a.Login("pw", "ip")
			if err != nil || !a.Valid(tok) {
				t.Errorf("concurrent login: %v", err)
			}
			a.Logout(tok)
		}()
	}
	wg.Wait()

	for i := 0; i < maxSessions+10; i++ {
		a.mu.Lock()
		a.pruneLocked()
		a.sessions[tokenKey(string(rune(i))+"t")] = session{expires: a.now().Add(time.Duration(i+1) * time.Minute)}
		a.mu.Unlock()
	}
	if n := len(a.sessions); n > maxSessions {
		t.Fatalf("%d sessions kept, cap is %d", n, maxSessions)
	}
}

func TestHashPassword(t *testing.T) {
	h, err := HashPassword("secret")
	if err != nil || bcrypt.CompareHashAndPassword([]byte(h), []byte("secret")) != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := HashPassword(""); err == nil {
		t.Error("empty password accepted")
	}
	if _, err := HashPassword(strings.Repeat("x", 73)); err == nil {
		t.Error("over-long password accepted")
	}
}
