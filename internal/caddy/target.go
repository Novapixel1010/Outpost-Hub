package caddy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// DialTimeout bounds connecting to the admin API, over TCP or a socket.
const DialTimeout = 3 * time.Second

// requestTimeout bounds a whole request, reading the config included.
const requestTimeout = 5 * time.Second

// Target is a parsed admin API address: an http(s) URL or a Unix socket.
type Target struct {
	// Raw is the normalized form, e.g. "http://caddy:2019" or
	// "unix:///run/caddy/admin.sock".
	Raw string
	// Socket is the socket path for unix targets, "" otherwise.
	Socket string
	// base is what request paths are appended to.
	base string
}

// ParseTarget checks and normalizes an admin API address. It accepts
// http://host[:port][/prefix], https://… and unix:///abs/path.sock (also
// written unix:/abs/path.sock).
func ParseTarget(raw string) (Target, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Target{}, errors.New("enter the Caddy admin API address, e.g. http://caddy:2019 or unix:///run/caddy/admin.sock")
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return Target{}, errors.New("the Caddy admin address contains control characters")
	}
	scheme, rest, ok := strings.Cut(raw, ":")
	if !ok {
		return Target{}, fmt.Errorf("%q has no scheme: start it with http://, https:// or unix://", raw)
	}
	switch strings.ToLower(scheme) {
	case "unix":
		return parseUnix(rest)
	case "http", "https":
		return parseHTTP(strings.ToLower(scheme) + ":" + rest)
	default:
		return Target{}, fmt.Errorf("%q isn't supported: use http://, https:// or unix://", scheme+":")
	}
}

func parseUnix(rest string) (Target, error) {
	// "unix:///run/x.sock" and "unix:/run/x.sock" name the same path.
	p := rest
	if strings.HasPrefix(p, "//") {
		p = p[2:]
		if !strings.HasPrefix(p, "/") {
			return Target{}, fmt.Errorf("unix://%s isn't an absolute path: write three slashes, as in unix:///run/caddy/admin.sock", p)
		}
	}
	if !strings.HasPrefix(p, "/") {
		return Target{}, errors.New("a unix socket needs an absolute path, as in unix:///run/caddy/admin.sock")
	}
	if strings.ContainsAny(p, "?#") {
		return Target{}, errors.New("a unix socket path can't contain ? or #")
	}
	p = path.Clean(p)
	if p == "/" {
		return Target{}, errors.New("a unix socket needs a file path, as in unix:///run/caddy/admin.sock")
	}
	// Requests go to a placeholder host; the transport dials the socket.
	return Target{Raw: "unix://" + p, Socket: p, base: "http://caddy-admin.sock"}, nil
}

func parseHTTP(raw string) (Target, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Target{}, fmt.Errorf("%q isn't a valid URL", raw)
	}
	switch {
	case u.Host == "" || u.Hostname() == "":
		return Target{}, fmt.Errorf("%q has no host, e.g. http://caddy:2019", raw)
	case u.User != nil:
		return Target{}, errors.New("the Caddy admin URL can't contain a user name or password")
	case u.RawQuery != "" || u.Fragment != "":
		return Target{}, errors.New("the Caddy admin URL can't have a query or #fragment")
	}
	if p := u.Port(); p != "" {
		if n, err := net.LookupPort("tcp", p); err != nil || n == 0 {
			return Target{}, fmt.Errorf("%q has an invalid port", raw)
		}
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	s := u.String()
	return Target{Raw: s, base: s}, nil
}

// String returns the normalized address.
func (t Target) String() string { return t.Raw }

// Display is the address for messages: the socket path or the URL.
func (t Target) Display() string {
	if t.Socket != "" {
		return t.Socket
	}
	return t.Raw
}

// client builds an HTTP client that reaches this target.
func (t Target) client() *http.Client {
	dialer := &net.Dialer{Timeout: DialTimeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 nil, // the admin API is local; never go through a proxy
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   DialTimeout,
		ResponseHeaderTimeout: requestTimeout,
		MaxIdleConns:          2,
		IdleConnTimeout:       90 * time.Second,
	}
	if t.Socket != "" {
		sock := t.Socket
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", sock)
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   requestTimeout,
		// The admin API doesn't redirect; following one could leave it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// newRequest builds a GET for path on this target.
func (t Target) newRequest(ctx context.Context, p string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.base+p, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if t.Socket != "" {
		// Caddy only accepts an empty Host header on a unix socket admin
		// endpoint, and Go's client can't send an empty one. A single
		// space is what Caddy's own CLI sends: header values are trimmed
		// when read, so the server sees an empty Host.
		req.Host = " "
	}
	return req, nil
}
