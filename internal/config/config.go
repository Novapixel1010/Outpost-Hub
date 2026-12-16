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
	// EnableRive is the global switch for Rive animations (the header
	// badge and per-card animations). It, Theme, SnowEnabled and RiveTheme
	// are kept in dashboard.db and set in the Admin panel's Theme tab, not
	// in config.toml.
	EnableRive bool `toml:"-"`
	// Theme is the slug of the CSS theme in <data dir>/themes/<slug>/
	// (built in: "default", "christmas", "halloween"). It never depends on
	// Rive.
	Theme string `toml:"-"`
	// SnowEnabled turns the snow overlay on or off; nil follows the
	// theme's own default (theme.json "snow", on for Christmas).
	SnowEnabled *bool `toml:"-"`
	// RiveTheme picks the Rive pack for the header badge (see RiveThemes).
	// It only matters while EnableRive is on.
	RiveTheme string `toml:"-"`
	// RiveLoop is the theme-level playback mode for card animations (see
	// RiveLoops); "" follows the theme's theme.json, else DefaultRiveLoop.
	// Kept in dashboard.db.
	RiveLoop string `toml:"-"`
	// Addons are the optional header widgets set in the Admin panel's
	// Add-ons tab; kept in dashboard.db, not config.toml.
	Addons Addons `toml:"-"`
	// CustomCards are the link cards added in Edit mode, keyed by id
	// (see CustomCard); kept in dashboard.db, not config.toml.
	CustomCards map[string]CustomCard `toml:"-"`
	// Tabs is the Tabs add-on (see Tabs); kept in dashboard.db.
	Tabs Tabs `toml:"-"`
	// BigScreen is the /big-screen wall display's settings (see
	// BigScreen); kept in dashboard.db.
	BigScreen BigScreen `toml:"-"`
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
	// RiveAsset is the card's Rive animation (see CleanRiveAsset): a
	// built-in file like "movie-watcher.riv", an uploaded one like
	// "custom:my-character.riv", or "" for none. It's shown only while
	// Rive animations are enabled.
	RiveAsset string `toml:"rive_asset,omitempty"`
	// RiveTrigger is when the card animation plays (see RiveTriggers);
	// "" means "hover".
	RiveTrigger string `toml:"rive_trigger,omitempty"`
	// RiveLoop is the card's playback mode (see CardRiveLoops); ""
	// follows the theme-level setting. It replaces RiveTrigger.
	RiveLoop string `toml:"rive_loop,omitempty"`
	// RiveDisabled turns the card's animation off (rive_enabled = 0).
	RiveDisabled bool `toml:"rive_disabled,omitempty"`
	// RiveState names the state machine to play; "" = "card".
	RiveState string `toml:"rive_state,omitempty"`
	// Tab is the id of the tab the card is on (see Tabs); "" puts it on
	// the default tab for discovered cards.
	Tab string `toml:"tab,omitempty"`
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
		Services:  map[string]Service{},
		Theme:     DefaultTheme,
		Addons:    Addons{ClockFormat: ClockAuto, LinkdingName: DefaultLinkdingName},
		RiveTheme: DefaultRiveTheme,
		Tabs:      DefaultTabs(),
		BigScreen: DefaultBigScreen(),
	}
}

// DefaultTheme is the theme used when none is set, or when the set one
// is missing from disk.
const DefaultTheme = "default"

// MaxThemeSlugLen bounds a theme's folder name.
const MaxThemeSlugLen = 40

// ValidThemeSlug reports whether slug is a safe theme folder name:
// lower-case letters, digits, "-" and "_" (^[a-z0-9_-]+$), at most
// MaxThemeSlugLen long. It can't contain a path.
func ValidThemeSlug(slug string) bool {
	if slug == "" || len(slug) > MaxThemeSlugLen {
		return false
	}
	for _, r := range slug {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// Rive packs for the header badge. "none" keeps the static logo while
// card animations still play.
const DefaultRiveTheme = "default"

// RiveThemes lists the Rive packs.
var RiveThemes = []string{"none", "default", "halloween"}

// RiveTriggers lists when a card animation plays: while the card is
// pointed at or focused ("hover"), only while it has keyboard focus
// ("focus"), or all the time ("always").
var RiveTriggers = []string{"hover", "focus", "always"}

// DefaultRiveTrigger is used when a card has none.
const DefaultRiveTrigger = "hover"

// RiveCustomPrefix marks an uploaded card animation, kept in the data
// folder's rive/ directory, as opposed to a built-in one.
const RiveCustomPrefix = "custom:"

// MaxRiveNameLen bounds a .riv file name (without ".riv").
const MaxRiveNameLen = 60

func oneOf(v string, list []string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

// ValidRiveTheme and ValidRiveTrigger check names.
func ValidRiveTheme(v string) bool   { return oneOf(v, RiveThemes) }
func ValidRiveTrigger(v string) bool { return oneOf(v, RiveTriggers) }

// ValidRiveFileName reports whether name is a safe .riv file name:
// lower-case letters, digits, "-" and "_", then ".riv". It can't contain
// a path.
func ValidRiveFileName(name string) bool {
	base, ok := strings.CutSuffix(name, ".riv")
	if !ok || base == "" || len(base) > MaxRiveNameLen {
		return false
	}
	for i, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case (r == '-' || r == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}

// CleanRiveAsset trims a card animation reference and checks its form:
// "" (none), "<name>.riv" (built in) or "custom:<name>.riv" (uploaded).
// Whether the file exists is checked where files are known.
func CleanRiveAsset(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if !ValidRiveFileName(strings.TrimPrefix(ref, RiveCustomPrefix)) {
		return "", fmt.Errorf("%q isn't a Rive animation name like movie-watcher.riv or custom:my-file.riv", ref)
	}
	return ref, nil
}

// Validate checks values that would otherwise fail confusingly at runtime.
// Addons holds the Admin panel's Add-ons settings. New add-ons get their
// own fields here (and columns in dashboard.db's settings table).
type Addons struct {
	// ClockEnabled shows the live time and date next to the title.
	ClockEnabled bool
	// ClockFormat is "auto" (the viewer's locale), "12h" or "24h".
	ClockFormat string
	// DonetickEnabled shows the top tasks from Donetick above the first
	// group. DonetickURL is its base address (as donetick.NormalizeURL
	// leaves it) and DonetickToken the API token sent in the secretkey
	// header. The token is a secret: it's never sent to browsers.
	DonetickEnabled bool
	DonetickURL     string
	DonetickToken   string
	// CalendarSyncEnabled makes the Time & Date pill open a month calendar
	// with the events from a BeaconCal server. CalendarURL is its base
	// address (as beaconcal.NormalizeURL leaves it) and CalendarAPIKey a
	// read-only BeaconCal API key, sent as a Bearer token. The key is a
	// secret: it's never sent to browsers.
	CalendarSyncEnabled bool
	CalendarURL         string
	CalendarAPIKey      string
	// LinkdingEnabled adds bookmarks from a Linkding server to the search
	// bar's results. LinkdingURL is its base address (as
	// linkding.NormalizeURL leaves it), LinkdingToken the REST API token
	// (sent as "Authorization: Token …"; a secret, never sent to
	// browsers) and LinkdingName the label shown on its results.
	LinkdingEnabled bool
	LinkdingURL     string
	LinkdingToken   string
	LinkdingName    string
}

// DefaultLinkdingName labels Linkding results when no name is set.
const DefaultLinkdingName = "Linkding"

// String describes the add-ons without the Donetick token, the BeaconCal
// API key or the Linkding token.
func (a Addons) String() string {
	tok := "unset"
	if a.DonetickToken != "" {
		tok = "set"
	}
	key := "unset"
	if a.CalendarAPIKey != "" {
		key = "set"
	}
	ld := "unset"
	if a.LinkdingToken != "" {
		ld = "set"
	}
	return fmt.Sprintf("{clock:%v format:%s donetick:%v url:%q token:%s calendar:%v calendar_url:%q calendar_key:%s linkding:%v linkding_url:%q linkding_token:%s linkding_name:%q}",
		a.ClockEnabled, a.ClockFormat, a.DonetickEnabled, a.DonetickURL, tok, a.CalendarSyncEnabled, a.CalendarURL, key,
		a.LinkdingEnabled, a.LinkdingURL, ld, a.LinkdingName)
}

// GoString is String, so %#v doesn't print the secrets either.
func (a Addons) GoString() string { return a.String() }

// Clock formats.
const (
	ClockAuto = "auto"
	Clock12h  = "12h"
	Clock24h  = "24h"
)

// ClockFormats lists the valid clock formats, the default first.
var ClockFormats = []string{ClockAuto, Clock12h, Clock24h}

// ValidClockFormat reports whether f is one of ClockFormats.
func ValidClockFormat(f string) bool {
	for _, v := range ClockFormats {
		if f == v {
			return true
		}
	}
	return false
}

func (c *Config) Validate() error {
	if c.CaddyAdminURL != "" {
		if _, err := caddy.ParseTarget(c.CaddyAdminURL); err != nil {
			return fmt.Errorf("caddy_admin_url: %w", err)
		}
	}
	if h := c.Auth.PasswordHash; h != "" && !strings.HasPrefix(h, "$2a$") && !strings.HasPrefix(h, "$2b$") && !strings.HasPrefix(h, "$2y$") {
		return fmt.Errorf("auth.password_hash must be a bcrypt hash (run `outpost-hub hash-password`)")
	}
	if c.Addons.ClockFormat != "" && !ValidClockFormat(c.Addons.ClockFormat) {
		return fmt.Errorf("unknown clock format %q", c.Addons.ClockFormat)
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
		if err := s.Rive().validate(fmt.Sprintf("services.%q.", host)); err != nil {
			return err
		}
		if err := validCardTab(fmt.Sprintf("services.%q", host), s.Tab); err != nil {
			return err
		}
		if s.RiveTrigger != "" && !ValidRiveTrigger(s.RiveTrigger) {
			return fmt.Errorf("services.%q.rive_trigger %q must be one of %s", host, s.RiveTrigger, strings.Join(RiveTriggers, ", "))
		}
	}
	for id, card := range c.CustomCards {
		if err := card.validate(id); err != nil {
			return err
		}
	}
	if len(c.Tabs.List) > 0 {
		if err := c.Tabs.validate(); err != nil {
			return fmt.Errorf("tabs: %w", err)
		}
	}
	if err := c.BigScreen.validate(); err != nil {
		return fmt.Errorf("big screen: %w", err)
	}
	if c.Theme != "" && !ValidThemeSlug(c.Theme) {
		return fmt.Errorf("theme %q must be lower-case letters, digits, - and _", c.Theme)
	}
	if c.RiveLoop != "" && !ValidRiveLoop(c.RiveLoop) {
		return fmt.Errorf("rive_loop %q must be one of %s", c.RiveLoop, strings.Join(RiveLoops, ", "))
	}
	if c.RiveTheme != "" && !ValidRiveTheme(c.RiveTheme) {
		return fmt.Errorf("unknown Rive theme %q", c.RiveTheme)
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
//   - moves every service and custom card whose group is the old name
//     to the new name;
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
	for id, card := range c.CustomCards {
		if card.Group != "" {
			card.Group = mapName(card.Group)
			c.CustomCards[id] = card
		}
	}
	c.Defaults.DefaultGroup = mapName(c.Defaults.DefaultGroup)
	return nil
}

// Clone returns a deep copy so callers can't mutate shared state.
func (c Config) Clone() Config {
	out := c
	if c.SnowEnabled != nil {
		v := *c.SnowEnabled
		out.SnowEnabled = &v
	}
	out.Defaults.GroupOrder = append([]string(nil), c.Defaults.GroupOrder...)
	out.Tabs = c.Tabs.Clone()
	out.BigScreen = c.BigScreen.Clone()
	out.Services = make(map[string]Service, len(c.Services))
	for k, v := range c.Services {
		out.Services[k] = v
	}
	if c.CustomCards != nil {
		out.CustomCards = make(map[string]CustomCard, len(c.CustomCards))
		for k, v := range c.CustomCards {
			out.CustomCards[k] = v
		}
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
