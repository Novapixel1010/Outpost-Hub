// Package caddy discovers the hosts a Caddy server proxies by reading its
// live configuration from the admin API.
package caddy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Host is a site Caddy serves.
type Host struct {
	// Name is the hostname from a route's host matcher, lower-cased.
	Name string `json:"name"`
	// URL is the best-guess address a browser should open.
	URL string `json:"url"`
}

// Client reads and caches hosts from the Caddy admin API. Its target can
// be changed while it runs (SetTarget); all methods are safe for
// concurrent use and only ever send GET requests.
type Client struct {
	fetchMu sync.Mutex // one fetch at a time; never held with mu during I/O

	mu        sync.RWMutex
	target    Target
	http      *http.Client
	gen       uint64 // bumped when the target changes
	ttl       time.Duration
	hosts     []Host
	fetchedAt time.Time
	lastErr   error
	status    Status
}

// NewClient returns a client for the admin API at addr (see ParseTarget)
// whose results are cached for ttl. An empty or invalid addr disables
// discovery until SetTarget is called; the reason shows in Status.
func NewClient(addr string, ttl time.Duration) *Client {
	c := &Client{ttl: ttl}
	if err := c.SetTarget(addr); err != nil {
		c.status = Status{Endpoint: strings.TrimSpace(addr), Error: err.Error(), CheckedAt: time.Now()}
	}
	return c
}

// SetTarget points the client at a new admin API address and drops the
// cache, so the next Hosts call fetches from it. An invalid address is
// refused and the current target kept.
func (c *Client) SetTarget(addr string) error {
	t, err := ParseTarget(addr)
	if err != nil && strings.TrimSpace(addr) != "" {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if t.Raw == c.target.Raw && c.http != nil {
		return nil
	}
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
	c.target, c.gen = t, c.gen+1
	c.http = nil
	if t.Raw != "" {
		c.http = t.client()
	}
	c.hosts, c.fetchedAt, c.lastErr = nil, time.Time{}, nil
	c.status = Status{Endpoint: t.Raw}
	return nil
}

// Target returns the current admin API address ("" when unset).
func (c *Client) Target() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.target.Raw
}

// SetTTL changes how long results are cached.
func (c *Client) SetTTL(ttl time.Duration) {
	c.mu.Lock()
	c.ttl = ttl
	c.mu.Unlock()
}

// Configure sets the target and TTL together. Invalid addresses are
// ignored (the current target is kept).
func (c *Client) Configure(addr string, ttl time.Duration) {
	_ = c.SetTarget(addr)
	c.SetTTL(ttl)
}

// Hosts returns the discovered hosts, fetching when the cache is stale.
// When a fetch fails, the last good list is returned with the error so
// the dashboard keeps working while Caddy restarts.
func (c *Client) Hosts(ctx context.Context) ([]Host, error) {
	return c.hosts0(ctx, false)
}

// Refresh fetches now, whatever the cache age, and returns the result.
func (c *Client) Refresh(ctx context.Context) Status {
	c.hosts0(ctx, true)
	return c.Status()
}

// Status describes the last fetch from the current target.
func (c *Client) Status() Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status
}

func (c *Client) cached() (hosts []Host, err error, fresh bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.http == nil {
		return nil, nil, true
	}
	fresh = !c.fetchedAt.IsZero() && time.Since(c.fetchedAt) < c.ttl
	return append([]Host(nil), c.hosts...), c.lastErr, fresh
}

func (c *Client) hosts0(ctx context.Context, force bool) ([]Host, error) {
	if hosts, err, fresh := c.cached(); fresh && !force {
		return hosts, err
	}
	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()
	for attempt := 0; ; attempt++ {
		c.mu.RLock()
		t, hc, gen := c.target, c.http, c.gen
		fresh := !c.fetchedAt.IsZero() && time.Since(c.fetchedAt) < c.ttl
		c.mu.RUnlock()
		if hc == nil {
			return nil, nil
		}
		if fresh && !force {
			// Another caller fetched while this one waited.
			hosts, err, _ := c.cached()
			return hosts, err
		}
		hosts, err := fetch(ctx, t, hc)
		c.mu.Lock()
		if gen != c.gen && attempt == 0 {
			// The target changed mid-fetch; this result is for the old one.
			c.mu.Unlock()
			continue
		}
		c.fetchedAt, c.lastErr = time.Now(), err
		if err == nil {
			c.hosts = hosts
		}
		c.status = newStatus(t, len(hosts), err, c.fetchedAt)
		out := append([]Host(nil), c.hosts...)
		c.mu.Unlock()
		return out, err
	}
}

// Probe checks addr without changing the client: it fetches the server
// config once and reports what it found.
func Probe(ctx context.Context, addr string) Status {
	now := time.Now()
	t, err := ParseTarget(addr)
	if err != nil {
		return Status{Endpoint: strings.TrimSpace(addr), Error: err.Error(), CheckedAt: now}
	}
	hc := t.client()
	defer hc.CloseIdleConnections()
	hosts, err := fetch(ctx, t, hc)
	return newStatus(t, len(hosts), err, time.Now())
}

// Status is the outcome of talking to the admin API.
type Status struct {
	Connected bool   `json:"connected"`
	Endpoint  string `json:"endpoint"`
	// DiscoveredCount is how many linkable hosts Caddy's config has.
	DiscoveredCount int       `json:"discovered_count"`
	Error           string    `json:"error"`
	CheckedAt       time.Time `json:"checked_at"`
}

func newStatus(t Target, n int, err error, at time.Time) Status {
	st := Status{Endpoint: t.Raw, CheckedAt: at}
	if err != nil {
		st.Error = Explain(t, err)
		return st
	}
	st.Connected, st.DiscoveredCount = true, n
	return st
}

func fetch(ctx context.Context, t Target, hc *http.Client) ([]Host, error) {
	req, err := t.newRequest(ctx, "/config/apps/http/servers")
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("caddy admin API: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("caddy admin API: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Code: resp.StatusCode, Message: caddyMessage(body)}
	}
	return ParseServers(body)
}

// Minimal views of Caddy's JSON config; unknown fields are ignored.
type server struct {
	Listen        []string `json:"listen"`
	Routes        []route  `json:"routes"`
	AutomaticHTTP *struct {
		Disable bool `json:"disable"`
	} `json:"automatic_https"`
}

type route struct {
	Match  []matcher         `json:"match"`
	Handle []json.RawMessage `json:"handle"`
}

type matcher struct {
	Host []string `json:"host"`
}

type handler struct {
	Handler string  `json:"handler"`
	Routes  []route `json:"routes"`
}

// ParseServers extracts hosts from the JSON at /config/apps/http/servers.
// A null body (no HTTP app configured) yields no hosts.
func ParseServers(data []byte) ([]Host, error) {
	var servers map[string]server
	if err := json.Unmarshal(data, &servers); err != nil {
		return nil, fmt.Errorf("decode caddy config: %w", err)
	}
	seen := map[string]Host{}
	for _, srv := range servers {
		scheme, port := endpoint(srv)
		names := map[string]struct{}{}
		collectHosts(srv.Routes, names)
		for name := range names {
			if _, ok := seen[name]; ok {
				// Prefer https if the host is served on both.
				if scheme != "https" {
					continue
				}
			}
			seen[name] = Host{Name: name, URL: buildURL(scheme, name, port)}
		}
	}
	out := make([]Host, 0, len(seen))
	for _, h := range seen {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func collectHosts(routes []route, into map[string]struct{}) {
	for _, r := range routes {
		for _, m := range r.Match {
			for _, h := range m.Host {
				h = strings.ToLower(strings.TrimSpace(h))
				// Wildcards and placeholders aren't linkable.
				if h == "" || strings.ContainsAny(h, "*{}") {
					continue
				}
				into[h] = struct{}{}
			}
		}
		for _, raw := range r.Handle {
			var h handler
			if json.Unmarshal(raw, &h) == nil && h.Handler == "subroute" {
				collectHosts(h.Routes, into)
			}
		}
	}
}

// endpoint guesses the scheme and non-default port a server is reached on.
func endpoint(srv server) (scheme, port string) {
	tlsOff := srv.AutomaticHTTP != nil && srv.AutomaticHTTP.Disable
	var ports []string
	for _, l := range srv.Listen {
		// Listen addresses look like ":443", "0.0.0.0:8443" or "tcp/:80".
		if i := strings.Index(l, "/"); i >= 0 {
			l = l[i+1:]
		}
		_, p, err := net.SplitHostPort(l)
		if err != nil {
			continue
		}
		ports = append(ports, p)
	}
	for _, p := range ports {
		if p == "443" {
			return "https", ""
		}
	}
	for _, p := range ports {
		if p == "80" {
			return "http", ""
		}
	}
	if len(ports) > 0 {
		if tlsOff {
			return "http", ports[0]
		}
		return "https", ports[0]
	}
	return "https", ""
}

func buildURL(scheme, host, port string) string {
	if port != "" {
		host = net.JoinHostPort(host, port)
	}
	return scheme + "://" + host
}
