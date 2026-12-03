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

// Client reads and caches hosts from the Caddy admin API.
type Client struct {
	http *http.Client

	mu        sync.Mutex
	baseURL   string
	ttl       time.Duration
	hosts     []Host
	fetchedAt time.Time
	lastErr   error
}

// NewClient returns a client for the admin API at baseURL whose results
// are cached for ttl.
func NewClient(baseURL string, ttl time.Duration) *Client {
	return &Client{
		http:    &http.Client{Timeout: 5 * time.Second},
		baseURL: strings.TrimRight(baseURL, "/"),
		ttl:     ttl,
	}
}

// Configure updates the admin URL and cache TTL; a URL change drops the cache.
func (c *Client) Configure(baseURL string, ttl time.Duration) {
	baseURL = strings.TrimRight(baseURL, "/")
	c.mu.Lock()
	defer c.mu.Unlock()
	if baseURL != c.baseURL {
		c.baseURL, c.hosts, c.fetchedAt, c.lastErr = baseURL, nil, time.Time{}, nil
	}
	c.ttl = ttl
}

// Hosts returns the discovered hosts, fetching when the cache is stale.
// When a fetch fails, the last good list is returned with the error so
// the dashboard keeps working while Caddy restarts.
func (c *Client) Hosts(ctx context.Context) ([]Host, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.baseURL == "" {
		return nil, nil
	}
	if !c.fetchedAt.IsZero() && time.Since(c.fetchedAt) < c.ttl {
		return append([]Host(nil), c.hosts...), c.lastErr
	}
	hosts, err := c.fetch(ctx)
	c.fetchedAt = time.Now()
	c.lastErr = err
	if err == nil {
		c.hosts = hosts
	}
	return append([]Host(nil), c.hosts...), err
}

func (c *Client) fetch(ctx context.Context) ([]Host, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/config/apps/http/servers", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("caddy admin API: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("caddy admin API: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("caddy admin API: %s", resp.Status)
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
