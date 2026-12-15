package config

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tabs is the Tabs add-on: top-level tabs above the groups, each with its
// own cards. Kept in dashboard.db (settings.tabs_enabled,
// settings.default_caddy_tab and the tabs table), not config.toml.
//
// Every service and custom card belongs to one tab through its Tab field;
// "" means "the default tab for discovered cards" (see DefaultTab), so a
// host Caddy reports for the first time lands there. While the add-on is
// off the tabs are kept but not shown, and every card is on the dashboard
// as before.
type Tabs struct {
	Enabled bool
	// DefaultCaddy is the id of the tab cards without a tab of their own
	// go to (new hosts from Caddy among them); see DefaultTab.
	DefaultCaddy string
	// List is every tab in display order. The built-in Services and
	// Bookmarks tabs (System) can be renamed and moved, never removed.
	List []Tab
}

// Tab is one dashboard tab.
type Tab struct {
	// ID is the tab's slug, e.g. "services" or "media-2"; see ValidTabID.
	ID     string `json:"id"`
	Name   string `json:"name"`
	System bool   `json:"system"`
}

// The built-in tabs.
const (
	TabServices  = "services"
	TabBookmarks = "bookmarks"
)

// Limits for tabs.
const (
	MaxTabNameLen = 40
	MaxTabs       = 24
)

// SystemTabs returns the built-in tabs, in their default order.
func SystemTabs() []Tab {
	return []Tab{
		{ID: TabServices, Name: "Services", System: true},
		{ID: TabBookmarks, Name: "Bookmarks", System: true},
	}
}

// DefaultTabs is the Tabs add-on as a new dashboard has it: off, with the
// built-in tabs and new cards going to Services.
func DefaultTabs() Tabs {
	return Tabs{DefaultCaddy: TabServices, List: SystemTabs()}
}

// ValidTabID reports whether id may name a tab: the same rules as a
// custom card id (lower-case letters, digits and inner hyphens).
func ValidTabID(id string) bool { return cardID.MatchString(id) }

// CleanTabName trims a tab name and checks it.
func CleanTabName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", fmt.Errorf("tab names must not be blank")
	case utf8.RuneCountInString(name) > MaxTabNameLen:
		return "", fmt.Errorf("tab name %q is longer than %d characters", name, MaxTabNameLen)
	case strings.ContainsFunc(name, unicode.IsControl):
		return "", fmt.Errorf("tab name %q contains control characters", name)
	}
	return name, nil
}

// TabSlug returns an id for a new tab called name that isn't in taken:
// its slug ("Media & TV" -> "media-tv"), then "-2", "-3"…
func TabSlug(name string, taken func(id string) bool) string {
	base := CardSlug(name)
	if base == "card" && !strings.Contains(strings.ToLower(name), "card") {
		base = "tab" // nothing usable in the name
	}
	id := base
	for n := 2; taken(id); n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

// Has reports whether there is a tab id.
func (t Tabs) Has(id string) bool {
	for _, tab := range t.List {
		if tab.ID == id {
			return true
		}
	}
	return false
}

// Find returns the tab id.
func (t Tabs) Find(id string) (Tab, bool) {
	for _, tab := range t.List {
		if tab.ID == id {
			return tab, true
		}
	}
	return Tab{}, false
}

// DefaultTab is the tab cards without one of their own are on:
// DefaultCaddy, else Services if it was somehow lost, else the first tab.
func (t Tabs) DefaultTab() string {
	switch {
	case t.Has(t.DefaultCaddy):
		return t.DefaultCaddy
	case t.Has(TabServices):
		return TabServices
	case len(t.List) > 0:
		return t.List[0].ID
	}
	return TabServices
}

// Resolve returns the tab a card whose saved tab is id is shown on: id
// when that tab exists, else the default tab. A card is never left
// without a tab, even if its tab was removed.
func (t Tabs) Resolve(id string) string {
	if id != "" && t.Has(id) {
		return id
	}
	return t.DefaultTab()
}

// Clone returns a copy that shares nothing with t.
func (t Tabs) Clone() Tabs {
	t.List = append([]Tab(nil), t.List...)
	return t
}

// validate checks the tabs (see Config.Validate). Cards may still name a
// tab that's gone; Resolve puts them on the default tab.
func (t Tabs) validate() error {
	if len(t.List) > MaxTabs {
		return fmt.Errorf("there are more than %d tabs", MaxTabs)
	}
	seen := map[string]bool{}
	names := map[string]bool{}
	for _, tab := range t.List {
		if !ValidTabID(tab.ID) {
			return fmt.Errorf("tab id %q must be lower-case letters, digits and hyphens", tab.ID)
		}
		if seen[tab.ID] {
			return fmt.Errorf("there are two tabs with the id %q", tab.ID)
		}
		seen[tab.ID] = true
		if n, err := CleanTabName(tab.Name); err != nil {
			return err
		} else if n != tab.Name {
			return fmt.Errorf("tab name %q has spaces around it", tab.Name)
		}
		key := strings.ToLower(tab.Name)
		if names[key] {
			return fmt.Errorf("there are two tabs called %q", tab.Name)
		}
		names[key] = true
	}
	for _, sys := range SystemTabs() {
		if tab, ok := t.Find(sys.ID); !ok || !tab.System {
			return fmt.Errorf("the built-in %s tab is missing", sys.Name)
		}
	}
	if t.DefaultCaddy != "" && !t.Has(t.DefaultCaddy) {
		return fmt.Errorf("the default tab %q doesn't exist", t.DefaultCaddy)
	}
	return nil
}

// validCardTab checks a card's saved tab: "" or a well-formed id.
func validCardTab(what, id string) error {
	if id != "" && !ValidTabID(id) {
		return fmt.Errorf("%s: tab %q must be lower-case letters, digits and hyphens", what, id)
	}
	return nil
}
