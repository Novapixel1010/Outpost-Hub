package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CustomCard is a link card added in Edit mode ("Add card"), such as a
// favourite blog. Custom cards live in dashboard.db's custom_cards table,
// never in config.toml, and are shown next to the services Caddy
// reports. Saving one never touches those services.
type CustomCard struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Group       string `json:"group"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
	Order       int    `json:"order"`
	Hidden      bool   `json:"hidden"`
	// The card's animation, as for services (see CardRive).
	RiveAsset    string `json:"rive_asset,omitempty"`
	RiveLoop     string `json:"rive_loop,omitempty"`
	RiveDisabled bool   `json:"rive_disabled,omitempty"`
	RiveState    string `json:"rive_state,omitempty"`
	// Tab is the id of the card's tab, as for services; "" is the
	// default tab.
	Tab string `json:"tab,omitempty"`
}

// CustomCardPrefix starts the key a custom card has in the dashboard and
// the layout editor ("custom/<id>"). Host names never contain "/", so
// the keys can't clash with Caddy's.
const CustomCardPrefix = "custom/"

// Limits for custom card fields.
const (
	MaxCardURLLen         = 2048
	MaxCardDescriptionLen = 300
	MaxCardIconLen        = 200
	MaxCardIDLen          = 64
)

var cardID = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

// ValidCardID reports whether id may name a custom card: lower-case
// letters, digits and inner hyphens, at most 64 characters.
func ValidCardID(id string) bool { return cardID.MatchString(id) }

// CustomCardKey returns the dashboard key of the custom card id.
func CustomCardKey(id string) string { return CustomCardPrefix + id }

// CustomCardID returns the id in a "custom/<id>" key.
func CustomCardID(key string) (string, bool) {
	id, ok := strings.CutPrefix(key, CustomCardPrefix)
	return id, ok && ValidCardID(id)
}

// CardSlug makes the start of a custom card id from its title
// ("My Favourite Blog!" → "my-favourite-blog"); "card" when nothing usable
// is left.
func CardSlug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "card"
	}
	return s
}

// CleanCardTitle trims a custom card title and checks it: required, at
// most MaxTitleLen characters, no control characters.
func CleanCardTitle(s string) (string, error) {
	s, err := CleanTitle("the title", s)
	if err != nil {
		return "", err
	}
	if s == "" {
		return "", errors.New("the title is required")
	}
	return s, nil
}

// CleanCardURL trims a custom card link and checks it is an absolute
// http or https URL with a host. Anything else, javascript: and data:
// links in particular, is refused.
func CleanCardURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	switch {
	case s == "":
		return "", errors.New("the URL is required")
	case len(s) > MaxCardURLLen:
		return "", fmt.Errorf("the URL is longer than %d characters", MaxCardURLLen)
	case strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }):
		return "", errors.New("the URL contains spaces or control characters")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", errors.New("the URL isn't valid")
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return "", errors.New("the URL must start with http:// or https://")
	}
	if u.Host == "" || u.Hostname() == "" || u.Opaque != "" {
		return "", errors.New("the URL has no host name")
	}
	if u.User != nil {
		return "", errors.New("the URL must not contain a user name or password")
	}
	return s, nil
}

// CleanCardDescription trims a custom card description and checks it.
func CleanCardDescription(s string) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case utf8.RuneCountInString(s) > MaxCardDescriptionLen:
		return "", fmt.Errorf("the description is longer than %d characters", MaxCardDescriptionLen)
	case strings.ContainsFunc(s, unicode.IsControl):
		return "", errors.New("the description contains control characters")
	}
	return s, nil
}

var iconSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// CleanCardIcon trims a custom card icon and checks its form: "" (the
// letter badge), an icon name such as "plex" (bundled, or from
// icon_base_url), or an uploaded icon "/icons/<file>". Whether an uploaded
// icon exists is checked by the caller.
func CleanCardIcon(s string) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return "", nil
	case len(s) > MaxCardIconLen:
		return "", fmt.Errorf("the icon is longer than %d characters", MaxCardIconLen)
	case strings.HasPrefix(s, "/icons/"):
		return s, nil
	}
	s = strings.ToLower(s)
	if !iconSlug.MatchString(s) || strings.Contains(s, "..") {
		return "", fmt.Errorf("icon %q must be an icon name like \"plex\" or an uploaded icon", s)
	}
	return s, nil
}

// validate checks a stored card (see Config.Validate).
func (c CustomCard) validate(id string) error {
	if !ValidCardID(id) {
		return fmt.Errorf("custom card id %q must be lower-case letters, digits and hyphens", id)
	}
	if t, err := CleanCardTitle(c.Title); err != nil || t != c.Title {
		if err == nil {
			err = errors.New("the title has spaces around it")
		}
		return fmt.Errorf("custom card %q: %w", id, err)
	}
	if u, err := CleanCardURL(c.URL); err != nil || u != c.URL {
		if err == nil {
			err = errors.New("the URL has spaces around it")
		}
		return fmt.Errorf("custom card %q: %w", id, err)
	}
	if c.Group != "" {
		if _, err := CleanGroupName(c.Group); err != nil {
			return fmt.Errorf("custom card %q: %w", id, err)
		}
	}
	if _, err := CleanCardDescription(c.Description); err != nil {
		return fmt.Errorf("custom card %q: %w", id, err)
	}
	if err := validCardTab(fmt.Sprintf("custom card %q", id), c.Tab); err != nil {
		return err
	}
	if err := c.Rive().validate(fmt.Sprintf("custom card %q", id)); err != nil {
		return err
	}
	if ic, err := CleanCardIcon(c.Icon); err != nil || ic != c.Icon {
		if err == nil {
			err = fmt.Errorf("icon %q isn't in its clean form", c.Icon)
		}
		return fmt.Errorf("custom card %q: %w", id, err)
	}
	return nil
}
