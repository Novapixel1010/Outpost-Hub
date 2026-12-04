// Package config defines the config.toml schema and a thread-safe store
// that loads, reloads and atomically persists it.
package config

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
)

// Config is the root of config.toml.
type Config struct {
	// Title is shown in the page header and browser tab.
	Title string `toml:"title"`
	// CaddyAdminURL is the Caddy admin API: an http(s) URL or a
	// unix:///path socket. It seeds the setting kept in dashboard.db.
	CaddyAdminURL string `toml:"caddy_admin_url"`
	// Defaults holds global display behaviour.
	Defaults Defaults `toml:"defaults"`
	// Services holds per-host overrides keyed by hostname
	// (e.g. "plex.home.arpa").
	Services map[string]Service `toml:"services"`
	// Auth protects Edit mode and the Admin panel.
	Auth Auth `toml:"auth,omitempty"`
	// EnableRive turns on the animated header badge. It's kept in
	// dashboard.db and set in the Admin panel, not in config.toml.
	EnableRive bool `toml:"-"`
}

// Auth holds the admin password. The OUTPOST_ADMIN_PASSWORD_HASH and
// OUTPOST_ADMIN_PASSWORD environment variables take precedence.
type Auth struct {
	// PasswordHash is a bcrypt hash, e.g. from `outpost-hub hash-password`.
	PasswordHash string `toml:"password_hash,omitempty"`
}

// MaxTitleLen bounds the dashboard title and service names.
const MaxTitleLen = 100

// CleanTitle trims a dashboard title or service name and checks it.
func CleanTitle(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case utf8.RuneCountInString(s) > MaxTitleLen:
		return "", fmt.Errorf("%s is longer than %d characters", what, MaxTitleLen)
	case strings.ContainsFunc(s, unicode.IsControl):
		return "", fmt.Errorf("%s contains control characters", what)
	}
	return s, nil
}

// Defaults controls how discovered services are presented.
type Defaults struct {
	// DefaultGroup is the group for services without an explicit group.
	DefaultGroup string `toml:"default_group"`
	// ShowUnconfigured shows discovered hosts that have no [services] entry.
	ShowUnconfigured bool `toml:"show_unconfigured"`
	// GroupOrder lists group names in display order. Groups not listed
	// follow in alphabetical order.
	GroupOrder []string `toml:"group_order,omitempty"`
	// IconBaseURL resolves named icons (icon = "plex") to
	// <IconBaseURL>/<name>.svg when no embedded icon of that name exists.
	// Leave empty to only use embedded icons and letter badges.
	IconBaseURL string `toml:"icon_base_url"`
	// RefreshSeconds is how long discovered hosts are cached.
	RefreshSeconds int `toml:"refresh_seconds"`
}

// Service is a metadata override for a single host.
type Service struct {
	Name        string `toml:"name,omitempty"`
	Group       string `toml:"group,omitempty"`
	Icon        string `toml:"icon,omitempty"`
	Description string `toml:"description,omitempty"`
	// URL overrides the link target. Services with a URL are shown even
	// when Caddy does not report the host, which allows adding links to
	// things Caddy does not proxy.
	URL string `toml:"url,omitempty"`
	// Hidden excludes the host from the dashboard.
	Hidden bool `toml:"hidden,omitempty"`
	// Order sorts services within a group (lower first, then by name).
	Order int `toml:"order,omitempty"`
}

// Default returns the configuration used when no file exists and as the
// base onto which a file is decoded, so omitted keys keep sane values.
func Default() Config {
	return Config{
		Title:         "Home Portal",
		CaddyAdminURL: "http://localhost:2019",
		Defaults: Defaults{
			DefaultGroup:     "Services",
			ShowUnconfigured: true,
			IconBaseURL:      "https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons/svg",
			RefreshSeconds:   30,
		},
		Services: map[string]Service{},
	}
}

// Validate checks values that would otherwise fail confusingly at runtime.
func (c *Config) Validate() error {
	if c.CaddyAdminURL != "" {
		if _, err := caddy.ParseTarget(c.CaddyAdminURL); err != nil {
			return fmt.Errorf("caddy_admin_url: %w", err)
		}
	}
	if h := c.Auth.PasswordHash; h != "" && !strings.HasPrefix(h, "$2a$") && !strings.HasPrefix(h, "$2b$") && !strings.HasPrefix(h, "$2y$") {
		return fmt.Errorf("auth.password_hash must be a bcrypt hash (run `outpost-hub hash-password`)")
	}
	if c.Defaults.RefreshSeconds < 0 {
		return fmt.Errorf("defaults.refresh_seconds must not be negative")
	}
	for host, s := range c.Services {
		if strings.TrimSpace(host) == "" {
			return fmt.Errorf("services: empty host key")
		}
		if s.URL != "" {
			u, err := url.Parse(s.URL)
			if err != nil || u.Scheme == "" || u.Host == "" {
				return fmt.Errorf("services.%q.url %q must be an absolute URL", host, s.URL)
			}
		}
	}
	return nil
}

// MaxGroupNameLen bounds group names so a bad request can't bloat the file.
const MaxGroupNameLen = 64

// CleanGroupName trims a group name and checks it is usable.
func CleanGroupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", fmt.Errorf("group name must not be blank")
	case utf8.RuneCountInString(name) > MaxGroupNameLen:
		return "", fmt.Errorf("group name %q is longer than %d characters", name, MaxGroupNameLen)
	case strings.ContainsFunc(name, unicode.IsControl):
		return "", fmt.Errorf("group name %q contains control characters", name)
	}
	return name, nil
}

// RenameGroup renames one group. See RenameGroups.
func (c *Config) RenameGroup(oldName, newName string) error {
	return c.RenameGroups(map[string]string{oldName: newName})
}

// RenameGroups applies several renames at once, so swaps such as
// A->B plus B->A work instead of merging both groups. For each rename it:
//   - replaces the old name in group_order, keeping the first position
//     if the new name is already listed;
//   - moves every service whose group is the old name to the new name;
//   - updates default_group when the default group is renamed, so
//     services without an explicit group follow it.
func (c *Config) RenameGroups(renames map[string]string) error {
	clean := make(map[string]string, len(renames))
	for oldName, newName := range renames {
		o, err := CleanGroupName(oldName)
		if err != nil {
			return fmt.Errorf("rename: %w", err)
		}
		n, err := CleanGroupName(newName)
		if err != nil {
			return fmt.Errorf("rename %q: %w", o, err)
		}
		if o != n {
			clean[o] = n
		}
	}
	if len(clean) == 0 {
		return nil
	}
	mapName := func(g string) string {
		if n, ok := clean[strings.TrimSpace(g)]; ok {
			return n
		}
		return g
	}

	seen := map[string]bool{}
	order := make([]string, 0, len(c.Defaults.GroupOrder))
	for _, g := range c.Defaults.GroupOrder {
		g = mapName(g)
		if !seen[g] {
			seen[g] = true
			order = append(order, g)
		}
	}
	c.Defaults.GroupOrder = order

	for host, s := range c.Services {
		if s.Group != "" {
			s.Group = mapName(s.Group)
			c.Services[host] = s
		}
	}
	c.Defaults.DefaultGroup = mapName(c.Defaults.DefaultGroup)
	return nil
}

// Clone returns a deep copy so callers can't mutate shared state.
func (c Config) Clone() Config {
	out := c
	out.Defaults.GroupOrder = append([]string(nil), c.Defaults.GroupOrder...)
	out.Services = make(map[string]Service, len(c.Services))
	for k, v := range c.Services {
		out.Services[k] = v
	}
	return out
}

// Normalize lower-cases host keys so lookups match Caddy's host matchers.
func (c *Config) Normalize() { c.normalize() }

func (c *Config) normalize() {
	if c.Services == nil {
		c.Services = map[string]Service{}
		return
	}
	norm := make(map[string]Service, len(c.Services))
	for k, v := range c.Services {
		norm[strings.ToLower(strings.TrimSpace(k))] = v
	}
	c.Services = norm
}
