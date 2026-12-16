package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BigScreen is the /big-screen family wall display: its own settings,
// kept in dashboard.db's big_screen_settings table (not config.toml) and
// edited in the Admin panel's Big Screen context. The tokens are secrets:
// they're never sent to browsers, and String leaves them out.
type BigScreen struct {
	Enabled bool
	// Title is shown at the top of the wall display; "" means
	// DefaultBigScreenTitle.
	Title string

	// Donetick: the family's tasks. "" for both falls back to the main
	// dashboard's Donetick add-on settings. DonetickToken is the optional
	// household token: it only reads (Everyone's list and the people
	// board's points and history); each person's own list and every
	// completion use that person's token (Member.DonetickToken).
	DonetickURL   string
	DonetickToken string
	// ShowUnassigned lists the chores no one is assigned in Donetick (anyone
	// on the roster can tick those off). On by default.
	ShowUnassigned bool
	// Members is the family roster: each person's Donetick user id and
	// token, and the hash of their 4-digit PIN.
	Members []Member

	// Voice assistant (Linux Voice Assistant / Home Assistant):
	// VoiceWSURL is an optional ws:// or wss:// feed of the assistant's
	// state (idle, listening, thinking, speaking) the page connects to;
	// VoiceWebhookToken authenticates POST /api/big-screen/voice/webhook;
	// AIEndpointURL is asked (POST) when the Talk button is tapped and no
	// WebSocket is connected.
	VoiceWSURL        string
	VoiceWebhookToken string
	AIEndpointURL     string

	// BeaconCal: the Calendar card's events. BeaconCalCalendarID is "" for
	// every calendar the key can read, or ids like "3" or "3,7".
	// BeaconCalWriteCalendarID is the calendar events added on the wall go
	// to (the key needs write access); 0 keeps them in Outpost Hub.
	BeaconCalURL             string
	BeaconCalToken           string
	BeaconCalCalendarID      string
	BeaconCalWriteCalendarID int64
	// Immich (the picture of the day) and the house map (coming soon).
	ImmichURL   string
	ImmichToken string
	ImmichAlbum string
	// Home Assistant: the Home Map's candles can switch a light. HAToken
	// is a long-lived access token (a secret).
	HAURL   string
	HAToken string
	// MapMode is "floorplan" (a custom SVG) or "tiles" (a tile URL).
	MapMode       string
	MapConfigJSON string

	// Which widget cards are shown (they all are by default).
	ShowCalendar, ShowPhotos, ShowMap, ShowTimers bool
	// ShowNote shows The Note, the family's handwritten note board.
	ShowNote bool

	// WallNets lists the networks the wall display answers (see
	// ParseWallNets): "private" (the default), "any", or addresses and
	// CIDR ranges separated by commas.
	WallNets string
	// NewspaperMinutes is how long the display sits untouched before it
	// shows the newspaper; 0 never does.
	NewspaperMinutes int

	// The front page (see frontpage.go): the masthead title, the voice
	// button's label, tonight's supper (a weekly plan and a one-night
	// override), the countdown and the weather spot.
	MastheadTitle      string
	VoiceButtonLabel   string
	SupperWeek         [7]string // Sunday first
	SupperOverrideDate string    // YYYY-MM-DD
	SupperOverrideText string
	CountdownMode      string // "auto" or "pinned"
	CountdownTitle     string
	CountdownDate      string // YYYY-MM-DD
	WeatherLocation    string
	WeatherLat         float64
	WeatherLon         float64
	WeatherUnit        string // "fahrenheit" or "celsius"

	// Tandoor Recipes: tonight's supper from its meal plan, pulled once a
	// day (see tandoorpull.go in internal/server). TandoorToken is a
	// secret. The cache holds the day it was pulled for, the supper's
	// title ("" when nothing was planned) and the planned recipes as JSON
	// (tandoor.Recipe).
	TandoorURL           string
	TandoorToken         string
	TandoorMealType      string // "Dinner" by default; "" takes the day's meals
	TandoorCachedDate    string // YYYY-MM-DD
	TandoorCachedSupper  string
	TandoorCachedRecipes string // JSON array
}

// Member is one person on the Big Screen's family roster.
type Member struct {
	// ID is a slug made from the name, used in ?member= requests.
	ID   string `json:"id"`
	Name string `json:"name"`
	// DonetickUserID is the Donetick user whose tasks are this person's
	// (a chore's assignedTo); 0 shows nothing but unassigned tasks.
	DonetickUserID int64 `json:"donetick_user_id"`
	// Color is a #rrggbb accent for the person's chip; "" for the default.
	Color string `json:"color,omitempty"`
	// DonetickToken is this person's own Donetick API token: their list,
	// and the chores they tick off, use it. Never serialized.
	DonetickToken string `json:"-"`
	// PinHash is the bcrypt hash of their 4-digit PIN, asked before they
	// tick off a chore or add an event. Never serialized.
	PinHash string `json:"-"`
}

// HasPIN reports whether the person has a PIN set.
func (m Member) HasPIN() bool { return m.PinHash != "" }

// Big Screen defaults and limits.
const (
	DefaultBigScreenTitle = "Family Hub"
	MapModeFloorplan      = "floorplan"
	MapModeTiles          = "tiles"
	MaxMembers            = 12
	MaxMemberNameLen      = 40
	MaxBigScreenSecretLen = 512
	MaxMapConfigLen       = 16 << 10
	// MinWebhookTokenLen keeps the voice webhook's token hard to guess.
	MinWebhookTokenLen = 16
	// DefaultWallNets answers home networks only.
	DefaultWallNets         = "private"
	DefaultNewspaperMinutes = 10
	MaxNewspaperMinutes     = 240
	MaxWallNetsLen          = 1024
)

// DefaultBigScreen is a new dashboard's Big Screen: off, every widget card
// shown.
func DefaultBigScreen() BigScreen {
	return BigScreen{ShowCalendar: true, ShowPhotos: true, ShowMap: true, ShowTimers: true, ShowNote: true, ShowUnassigned: true,
		WallNets: DefaultWallNets, NewspaperMinutes: DefaultNewspaperMinutes,
		MastheadTitle: DefaultMastheadTitle, VoiceButtonLabel: DefaultVoiceButtonLabel,
		CountdownMode: CountdownAuto, WeatherUnit: WeatherFahrenheit, TandoorMealType: DefaultTandoorMealType}
}

// Clone returns a copy that shares nothing with b.
func (b BigScreen) Clone() BigScreen {
	b.Members = append([]Member(nil), b.Members...)
	return b
}

// Equal reports whether b and o hold the same settings.
func (b BigScreen) Equal(o BigScreen) bool {
	if len(b.Members) == 0 && len(o.Members) == 0 {
		b.Members, o.Members = nil, nil
	}
	return reflect.DeepEqual(b, o)
}

// String describes the settings without any token.
func (b BigScreen) String() string {
	set := func(s string) string {
		if s == "" {
			return "unset"
		}
		return "set"
	}
	tokens, pins := 0, 0
	for _, m := range b.Members {
		if m.DonetickToken != "" {
			tokens++
		}
		if m.PinHash != "" {
			pins++
		}
	}
	return fmt.Sprintf("{enabled:%v title:%q donetick:%q token:%s members:%d member_tokens:%d member_pins:%d voice_ws:%q webhook_token:%s ai:%q beaconcal:%q beaconcal_token:%s beaconcal_calendar:%q beaconcal_write:%d immich:%q immich_token:%s album:%q ha:%q ha_token:%s tandoor:%q tandoor_token:%s map:%q nets:%q newspaper:%d unassigned:%v}",
		b.Enabled, b.Title, b.DonetickURL, set(b.DonetickToken), len(b.Members), tokens, pins, b.VoiceWSURL, set(b.VoiceWebhookToken),
		b.AIEndpointURL, b.BeaconCalURL, set(b.BeaconCalToken), b.BeaconCalCalendarID, b.BeaconCalWriteCalendarID, b.ImmichURL, set(b.ImmichToken), b.ImmichAlbum, b.HAURL, set(b.HAToken), b.TandoorURL, set(b.TandoorToken), b.MapMode,
		b.WallNets, b.NewspaperMinutes, b.ShowUnassigned)
}

// GoString is String, so %#v doesn't print the secrets either.
func (b BigScreen) GoString() string { return b.String() }

// CleanServiceURL checks the address of a service the server talks to:
// http or https, a host, no user name, query or fragment. It returns it
// without a trailing slash; "" stays "".
func CleanServiceURL(what, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	return cleanURL(what, raw, "http", "https")
}

// CleanVoiceWSURL checks the voice assistant's state feed: ws:// or
// wss://. Browsers connect to it, so it may well be a LAN address.
func CleanVoiceWSURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	return cleanURL("the voice WebSocket URL", raw, "ws", "wss")
}

func cleanURL(what, raw string, schemes ...string) (string, error) {
	if len(raw) > MaxCardURLLen {
		return "", fmt.Errorf("%s is too long", what)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%s %q isn't a valid URL", what, raw)
	}
	if !oneOf(u.Scheme, schemes) {
		return "", fmt.Errorf("%s must start with %s://", what, strings.Join(schemes, ":// or "))
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("%s needs a host name", what)
	}
	if u.User != nil {
		return "", fmt.Errorf("leave the user name and password out of %s; use the token field", what)
	}
	if u.Fragment != "" {
		return "", fmt.Errorf("%s can't have a # fragment", what)
	}
	if u.RawQuery != "" && u.Scheme != "ws" && u.Scheme != "wss" {
		return "", fmt.Errorf("%s can't have a ? query", what)
	}
	if u.RawQuery == "" {
		u.Path = strings.TrimRight(u.Path, "/")
		u.RawPath = ""
	}
	return u.String(), nil
}

// CleanBigScreenSecret trims a token and checks it.
func CleanBigScreenSecret(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case len(s) > MaxBigScreenSecretLen:
		return "", fmt.Errorf("%s is longer than %d characters", what, MaxBigScreenSecretLen)
	case strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }):
		return "", fmt.Errorf("%s can't contain spaces or control characters", what)
	}
	return s, nil
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// CleanMembers checks a roster and gives each person an id (a slug of
// their name, kept when it's still theirs).
func CleanMembers(in []Member) ([]Member, error) {
	if len(in) > MaxMembers {
		return nil, fmt.Errorf("the roster can have at most %d people", MaxMembers)
	}
	out := make([]Member, 0, len(in))
	names := map[string]bool{}
	ids := map[string]bool{"all": true} // "all" means everyone
	for _, m := range in {
		name := strings.Join(strings.Fields(m.Name), " ")
		switch {
		case name == "":
			return nil, errors.New("every person on the roster needs a name")
		case utf8.RuneCountInString(name) > MaxMemberNameLen:
			return nil, fmt.Errorf("the name %q is longer than %d characters", name, MaxMemberNameLen)
		case strings.ContainsFunc(name, unicode.IsControl):
			return nil, fmt.Errorf("the name %q contains control characters", name)
		case names[strings.ToLower(name)]:
			return nil, fmt.Errorf("%q is on the roster twice", name)
		case m.DonetickUserID < 0:
			return nil, fmt.Errorf("%q: the Donetick user id can't be negative", name)
		case m.Color != "" && !hexColor.MatchString(m.Color):
			return nil, fmt.Errorf("%q: the colour must look like #3b82f6", name)
		case m.PinHash != "" && !strings.HasPrefix(m.PinHash, "$2"):
			return nil, fmt.Errorf("%q: the PIN isn't stored as a bcrypt hash", name)
		}
		token, err := CleanBigScreenSecret(name+"'s Donetick token", m.DonetickToken)
		if err != nil {
			return nil, err
		}
		names[strings.ToLower(name)] = true
		id := m.ID
		if !ValidCardID(id) || ids[id] {
			base := CardSlug(name)
			if base == "card" && !strings.Contains(strings.ToLower(name), "card") {
				base = "person"
			}
			id = base
			for n := 2; ids[id]; n++ {
				id = fmt.Sprintf("%s-%d", base, n)
			}
		}
		ids[id] = true
		out = append(out, Member{ID: id, Name: name, DonetickUserID: m.DonetickUserID, Color: strings.ToLower(m.Color),
			DonetickToken: token, PinHash: m.PinHash})
	}
	return out, nil
}

// validate checks stored Big Screen settings (see Config.Validate).
func (b BigScreen) validate() error {
	if t, err := CleanTitle("the Big Screen title", b.Title); err != nil || t != b.Title {
		if err == nil {
			err = errors.New("the Big Screen title has spaces around it")
		}
		return err
	}
	for _, u := range []struct{ what, v string }{
		{"the Big Screen Donetick address", b.DonetickURL},
		{"the AI endpoint", b.AIEndpointURL},
		{"the BeaconCal address", b.BeaconCalURL},
		{"the Immich address", b.ImmichURL},
		{"the Home Assistant address", b.HAURL},
		{"the Tandoor address", b.TandoorURL},
	} {
		if _, err := CleanServiceURL(u.what, u.v); err != nil {
			return err
		}
	}
	if _, err := CleanVoiceWSURL(b.VoiceWSURL); err != nil {
		return err
	}
	for _, s := range []struct{ what, v string }{
		{"the Big Screen Donetick token", b.DonetickToken},
		{"the voice webhook token", b.VoiceWebhookToken},
		{"the BeaconCal token", b.BeaconCalToken},
		{"the Immich token", b.ImmichToken},
		{"the Home Assistant token", b.HAToken},
		{"the Tandoor token", b.TandoorToken},
	} {
		if c, err := CleanBigScreenSecret(s.what, s.v); err != nil {
			return err
		} else if c != s.v {
			return fmt.Errorf("%s has spaces around it", s.what)
		}
	}
	if b.VoiceWebhookToken != "" && len(b.VoiceWebhookToken) < MinWebhookTokenLen {
		return fmt.Errorf("the voice webhook token must be at least %d characters", MinWebhookTokenLen)
	}
	if c, err := CleanCalendarIDs(b.BeaconCalCalendarID); err != nil {
		return err
	} else if c != b.BeaconCalCalendarID {
		return fmt.Errorf("the BeaconCal calendar %q isn't in its clean form", b.BeaconCalCalendarID)
	}
	if b.BeaconCalWriteCalendarID < 0 {
		return errors.New("the BeaconCal calendar for new events must be a positive id, or 0 for none")
	}
	if b.MapMode != "" && b.MapMode != MapModeFloorplan && b.MapMode != MapModeTiles {
		return fmt.Errorf("the map mode must be %q or %q", MapModeFloorplan, MapModeTiles)
	}
	if err := ValidMapConfig(b.MapConfigJSON); err != nil {
		return err
	}
	if clean, err := CleanWallNets(b.WallNets); err != nil {
		return err
	} else if clean != b.WallNets {
		return fmt.Errorf("the trusted networks %q aren't in their clean form", b.WallNets)
	}
	if b.NewspaperMinutes < 0 || b.NewspaperMinutes > MaxNewspaperMinutes {
		return fmt.Errorf("the newspaper starts after 0 to %d minutes", MaxNewspaperMinutes)
	}
	if utf8.RuneCountInString(b.ImmichAlbum) > MaxTitleLen {
		return fmt.Errorf("the Immich album is longer than %d characters", MaxTitleLen)
	}
	if err := b.validateFront(); err != nil {
		return err
	}
	if clean, err := CleanMembers(b.Members); err != nil {
		return err
	} else {
		for i := range clean {
			if clean[i] != b.Members[i] {
				return fmt.Errorf("the roster entry %q isn't in its clean form", b.Members[i].Name)
			}
		}
	}
	return nil
}

// ValidMapConfig checks the house map's settings: "" or a JSON object.
func ValidMapConfig(s string) error {
	if s == "" {
		return nil
	}
	if len(s) > MaxMapConfigLen {
		return fmt.Errorf("the map settings are longer than %d bytes", MaxMapConfigLen)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(s), &obj); err != nil {
		return errors.New("the map settings must be a JSON object, like {\"svg\": \"/icons/floor.svg\"}")
	}
	return nil
}

// WallNets is a parsed trusted-network list (see ParseWallNets).
type WallNets struct {
	Any      bool
	Prefixes []netip.Prefix
}

// privateNets is what "private" means: this computer, home networks
// (RFC 1918 and IPv6 unique-local), link-local addresses, and the
// 100.64.0.0/10 range Tailscale and other VPNs hand out.
var privateNets = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// ParseWallNets reads a trusted-network list: "any" (every address),
// "private" (see privateNets), or comma-separated addresses and CIDR
// ranges, which may include "private". "" means "private".
func ParseWallNets(s string) (WallNets, error) {
	var n WallNets
	s = strings.TrimSpace(s)
	if s == "" {
		s = DefaultWallNets
	}
	if len(s) > MaxWallNetsLen {
		return n, fmt.Errorf("the trusted networks are longer than %d characters", MaxWallNetsLen)
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		switch strings.ToLower(part) {
		case "":
			continue
		case "any", "*", "anywhere":
			n.Any = true
			continue
		case "private", "lan", "home":
			n.Prefixes = append(n.Prefixes, privateNets...)
			continue
		}
		if p, err := netip.ParsePrefix(part); err == nil {
			n.Prefixes = append(n.Prefixes, p.Masked())
			continue
		}
		if a, err := netip.ParseAddr(part); err == nil {
			a = a.Unmap()
			n.Prefixes = append(n.Prefixes, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		return n, fmt.Errorf("%q in the trusted networks isn't an address, a range like 192.168.1.0/24, \"private\" or \"any\"", part)
	}
	if !n.Any && len(n.Prefixes) == 0 {
		return n, errors.New("list at least one trusted network, or \"private\"")
	}
	return n, nil
}

// CleanWallNets returns s in the form it's saved in: trimmed, lower-case
// keywords, ", " between entries.
func CleanWallNets(s string) (string, error) {
	if _, err := ParseWallNets(s); err != nil {
		return "", err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultWallNets, nil
	}
	var parts []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		switch l := strings.ToLower(part); l {
		case "any", "*", "anywhere":
			part = "any"
		case "private", "lan", "home":
			part = "private"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", "), nil
}

// Contains reports whether a is on a trusted network.
func (n WallNets) Contains(a netip.Addr) bool {
	if n.Any {
		return true
	}
	a = a.Unmap()
	for _, p := range n.Prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// CleanCalendarIDs checks BeaconCal calendar ids: "" for every calendar,
// or positive whole numbers separated by commas ("3", "3, 7" → "3,7").
func CleanCalendarIDs(raw string) (string, error) {
	var ids []string
	seen := map[string]bool{}
	for _, f := range strings.Split(raw, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil || n <= 0 {
			return "", fmt.Errorf("the BeaconCal calendar must be a number like 3, or numbers separated by commas (%q isn't)", f)
		}
		f = strconv.FormatInt(n, 10)
		if !seen[f] {
			seen[f] = true
			ids = append(ids, f)
		}
	}
	if len(ids) > 20 {
		return "", errors.New("pick at most 20 BeaconCal calendars")
	}
	return strings.Join(ids, ","), nil
}
