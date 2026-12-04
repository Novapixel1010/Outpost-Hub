// Package auth protects Edit mode and the Admin panel with a single admin
// password.
//
// The design follows the shape of usememos/memos' auth layer: one
// authenticator owns password checks and access tokens, the token travels
// in a cookie, and protected handlers are wrapped by middleware that
// rejects anonymous requests with 401. Outpost Hub has one admin and no
// accounts, so sessions are random tokens kept in memory (signing in again
// is needed after a restart) and the password is a bcrypt hash.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// CookieName is the session cookie.
const CookieName = "outpost_session"

const (
	// DefaultSessionTTL is how long a sign-in lasts.
	DefaultSessionTTL = 7 * 24 * time.Hour
	// MaxPasswordBytes bounds what is hashed; bcrypt itself uses at most 72.
	MaxPasswordBytes = 72
	maxSessions      = 1000
	freeFailures     = 5                // failed attempts before slowing down
	baseLockout      = 30 * time.Second // doubled per further failure
	maxLockout       = 15 * time.Minute
	forgetFailures   = time.Hour
)

var (
	// ErrNotConfigured means no admin password is set.
	ErrNotConfigured = errors.New("no admin password is configured")
	// ErrInvalidPassword is returned for any wrong password.
	ErrInvalidPassword = errors.New("wrong password")
)

// TooManyAttemptsError asks the client to wait before trying again.
type TooManyAttemptsError struct{ RetryAfter time.Duration }

func (e *TooManyAttemptsError) Error() string {
	return fmt.Sprintf("too many failed sign-in attempts; try again in %s", e.RetryAfter.Round(time.Second))
}

// Authenticator checks the admin password and tracks sessions.
type Authenticator struct {
	hash func() string // current bcrypt hash, "" when not configured
	ttl  time.Duration
	now  func() time.Time

	mu       sync.RWMutex
	sessions map[string]session // keyed by sha256 of the token
	failures map[string]*failure
}

type session struct {
	expires time.Time
	// passwordTag ties the session to the password it was created with,
	// so changing the password signs everyone out.
	passwordTag string
}

type failure struct {
	count int
	last  time.Time
}

// New returns an Authenticator. hash is called on every check, so a hash
// stored in a live-reloaded config takes effect without a restart.
func New(hash func() string, ttl time.Duration) *Authenticator {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	return &Authenticator{
		hash:     hash,
		ttl:      ttl,
		now:      time.Now,
		sessions: map[string]session{},
		failures: map[string]*failure{},
	}
}

// MinNewPasswordLen is the shortest password the setup screen and the
// password change accept.
const MinNewPasswordLen = 8

// HashPassword returns a bcrypt hash for storing in config or env.
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("password must not be empty")
	}
	if len(password) > MaxPasswordBytes {
		return "", fmt.Errorf("password is longer than %d bytes", MaxPasswordBytes)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(h), err
}

// Configured reports whether an admin password is set.
func (a *Authenticator) Configured() bool { return a.hash() != "" }

// Check verifies password for a client (identified by clientKey, e.g. its
// IP) with the same rate limiting as Login, without starting a session.
// Every wrong password gives the same ErrInvalidPassword.
func (a *Authenticator) Check(password, clientKey string) error {
	_, err := a.check(password, clientKey)
	return err
}

func (a *Authenticator) check(password, clientKey string) (hash string, err error) {
	hash = a.hash()
	if hash == "" {
		return "", ErrNotConfigured
	}
	if wait := a.lockedFor(clientKey); wait > 0 {
		return "", &TooManyAttemptsError{RetryAfter: wait}
	}
	ok := len(password) <= MaxPasswordBytes &&
		bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	if !ok {
		a.recordFailure(clientKey)
		return "", ErrInvalidPassword
	}
	a.mu.Lock()
	delete(a.failures, clientKey)
	a.mu.Unlock()
	return hash, nil
}

// Login checks password like Check and returns a new session token.
func (a *Authenticator) Login(password, clientKey string) (token string, expires time.Time, err error) {
	hash, err := a.check(password, clientKey)
	if err != nil {
		return "", time.Time{}, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	expires = a.now().Add(a.ttl)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneLocked()
	a.sessions[tokenKey(token)] = session{expires: expires, passwordTag: tag(hash)}
	return token, expires, nil
}

// Valid reports whether token is a live session for the current password.
func (a *Authenticator) Valid(token string) bool {
	if token == "" {
		return false
	}
	hash := a.hash()
	if hash == "" {
		return false
	}
	a.mu.RLock()
	s, ok := a.sessions[tokenKey(token)]
	a.mu.RUnlock()
	return ok && a.now().Before(s.expires) && s.passwordTag == tag(hash)
}

// Logout ends a session.
func (a *Authenticator) Logout(token string) {
	a.mu.Lock()
	delete(a.sessions, tokenKey(token))
	a.mu.Unlock()
}

// Authenticated reports whether r carries a valid session cookie.
func (a *Authenticator) Authenticated(r *http.Request) bool {
	c, err := r.Cookie(CookieName)
	return err == nil && a.Valid(c.Value)
}

// Require wraps a handler so anonymous requests get 401 with a JSON error.
func (a *Authenticator) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.Authenticated(r) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": "Please sign in again. Your session has ended.",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SetCookie stores token in an HttpOnly, SameSite=Lax cookie, marked
// Secure when the request arrived over HTTPS (directly or via a proxy).
func SetCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		Secure:   IsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearCookie removes the session cookie.
func ClearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   IsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// IsHTTPS reports whether the client connected over HTTPS.
func IsHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// ClientKey identifies a client for rate limiting: its IP address. Behind
// a reverse proxy every client shares the proxy's address, so the limit
// then applies to everyone together, which still slows down guessing.
func ClientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (a *Authenticator) lockedFor(key string) time.Duration {
	a.mu.RLock()
	defer a.mu.RUnlock()
	f, ok := a.failures[key]
	if !ok || f.count < freeFailures {
		return 0
	}
	lock := baseLockout << min(f.count-freeFailures, 10)
	if lock > maxLockout {
		lock = maxLockout
	}
	return f.last.Add(lock).Sub(a.now())
}

func (a *Authenticator) recordFailure(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	f, ok := a.failures[key]
	if !ok || now.Sub(f.last) > forgetFailures {
		f = &failure{}
		a.failures[key] = f
	}
	f.count++
	f.last = now
}

// pruneLocked drops expired sessions and stale failures, and the oldest
// sessions beyond maxSessions. a.mu must be held.
func (a *Authenticator) pruneLocked() {
	now := a.now()
	for k, s := range a.sessions {
		if !now.Before(s.expires) {
			delete(a.sessions, k)
		}
	}
	for k, f := range a.failures {
		if now.Sub(f.last) > forgetFailures {
			delete(a.failures, k)
		}
	}
	if len(a.sessions) >= maxSessions {
		keys := make([]string, 0, len(a.sessions))
		for k := range a.sessions {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return a.sessions[keys[i]].expires.Before(a.sessions[keys[j]].expires) })
		for _, k := range keys[:len(keys)-maxSessions+1] {
			delete(a.sessions, k)
		}
	}
}

func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func tag(hash string) string {
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:8])
}
