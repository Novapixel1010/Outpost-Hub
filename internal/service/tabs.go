package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/novapixel1010/outpost-hub/internal/config"
)

// TabsView is the Tabs add-on as the Admin panel and Edit mode see it.
type TabsView struct {
	Version string `json:"version,omitempty"`
	Enabled bool   `json:"enabled"`
	// DefaultTab is where cards without a tab of their own go, new hosts
	// from Caddy among them.
	DefaultTab string    `json:"default_tab"`
	Tabs       []TabInfo `json:"tabs"`
}

// TabInfo is one tab and how many cards are on it (hidden ones not
// counted).
type TabInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	System bool   `json:"system"`
	Cards  int    `json:"cards"`
}

// TabsInput is a change to the Tabs add-on. Fields left out stay as they
// are.
type TabsInput struct {
	// Version works as in CardInput.
	Version string `json:"version,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
	// DefaultTab is the id of the tab for cards without one of their own.
	// Changing it only affects cards that appear from now on: cards
	// already on the old default tab are kept there.
	DefaultTab string `json:"default_tab,omitempty"`
	// Tabs is the complete new list, in order: existing tabs by id (with
	// their new name), new ones with no id. A custom tab left out is
	// removed and its cards go to the default tab; the built-in Services
	// and Bookmarks tabs can't be left out.
	Tabs []TabInput `json:"tabs,omitempty"`
}

// TabInput is a tab in TabsInput.Tabs.
type TabInput struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// ErrInvalidTabs wraps problems with a tabs request.
var ErrInvalidTabs = errors.New("invalid tabs")

func invalidTabs(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidTabs, fmt.Sprintf(format, args...))
}

// ApplyTabs writes in into cfg. discovered lists the hosts Caddy reports,
// so cards made from them that have no tab yet can be kept where they are
// when the default tab changes.
func ApplyTabs(cfg *config.Config, in TabsInput, discovered []string) error {
	cur := cfg.Tabs
	if len(cur.List) == 0 {
		cur = config.DefaultTabs()
	}
	next := cur.Clone()
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}

	if in.Tabs != nil {
		if len(in.Tabs) > config.MaxTabs {
			return invalidTabs("there can be at most %d tabs", config.MaxTabs)
		}
		taken := map[string]bool{}
		for _, t := range cur.List {
			taken[t.ID] = true
		}
		listed := map[string]bool{}
		names := map[string]string{}
		next.List = make([]config.Tab, 0, len(in.Tabs))
		for _, t := range in.Tabs {
			name, err := config.CleanTabName(t.Name)
			if err != nil {
				return invalidTabs("%v", err)
			}
			if prev, dup := names[strings.ToLower(name)]; dup {
				return invalidTabs("there are two tabs called %q; rename one of them", prev)
			}
			names[strings.ToLower(name)] = name
			var tab config.Tab
			if t.ID == "" {
				tab = config.Tab{ID: config.TabSlug(name, func(id string) bool { return taken[id] }), Name: name}
				taken[tab.ID] = true
			} else {
				old, ok := cur.Find(t.ID)
				if !ok {
					return invalidTabs("there's no tab %q (it may have been removed; reload the page)", t.ID)
				}
				if listed[t.ID] {
					return invalidTabs("the tab %q is listed twice", t.ID)
				}
				tab = config.Tab{ID: old.ID, Name: name, System: old.System}
			}
			listed[tab.ID] = true
			next.List = append(next.List, tab)
		}
		for _, sys := range cur.List {
			if sys.System && !listed[sys.ID] {
				return invalidTabs("the %s tab is built in and can't be removed", sys.Name)
			}
		}
	}

	switch {
	case in.DefaultTab != "":
		if !next.Has(in.DefaultTab) {
			return invalidTabs("there's no tab %q for new cards", in.DefaultTab)
		}
		next.DefaultCaddy = in.DefaultTab
	case !next.Has(next.DefaultCaddy):
		// The default tab was removed: back to Services.
		next.DefaultCaddy = config.TabServices
	}

	oldDefault, newDefault := cur.DefaultTab(), next.DefaultTab()
	// A card's tab after the change: removed tabs send their cards to the
	// default tab; cards that followed the old default stay on it.
	retab := func(tab string) string {
		switch {
		case tab != "" && cur.Has(tab) && !next.Has(tab):
			return newDefault
		case (tab == "" || !cur.Has(tab)) && oldDefault != newDefault && next.Has(oldDefault):
			return oldDefault
		}
		return tab
	}
	for h, s := range cfg.Services {
		if t := retab(s.Tab); t != s.Tab {
			s.Tab = t
			cfg.Services[h] = s
		}
	}
	for id, c := range cfg.CustomCards {
		if t := retab(c.Tab); t != c.Tab {
			c.Tab = t
			cfg.CustomCards[id] = c
		}
	}
	if cfg.Defaults.ShowUnconfigured {
		// Hosts on the dashboard without a config entry follow the
		// default too; give them one only if they'd move otherwise.
		for _, h := range discovered {
			if _, ok := cfg.Services[h]; ok {
				continue
			}
			if t := retab(""); t != "" {
				if cfg.Services == nil {
					cfg.Services = map[string]config.Service{}
				}
				cfg.Services[h] = config.Service{Tab: t}
			}
		}
	}
	cfg.Tabs = next
	return nil
}

// tabsView describes cfg's tabs; tabs is Dashboard.Tabs for the counts
// (nil while the add-on is off, which leaves them at 0).
func tabsView(cfg config.Config, version string, tabs []TabView) TabsView {
	count := map[string]int{}
	for _, t := range tabs {
		count[t.ID] = t.Count
	}
	v := TabsView{Version: version, Enabled: cfg.Tabs.Enabled, DefaultTab: cfg.Tabs.DefaultTab(), Tabs: []TabInfo{}}
	list := cfg.Tabs.List
	if len(list) == 0 {
		list = config.SystemTabs()
	}
	for _, t := range list {
		v.Tabs = append(v.Tabs, TabInfo{ID: t.ID, Name: t.Name, System: t.System, Cards: count[t.ID]})
	}
	return v
}

// Tabs returns the Tabs add-on's settings and how many cards each tab
// has (counted as if the add-on were on).
func (a *Aggregator) Tabs(ctx context.Context) TabsView {
	cfg, version := a.Store.Snapshot()
	hosts, err := a.hosts(ctx)
	on := cfg.Clone()
	on.Tabs.Enabled = true
	return tabsView(cfg, version, Build(on, hosts, err).Tabs)
}

// SaveTabs validates in and saves it. It returns the store's conflict
// error if in.Version is set and the dashboard changed since, and wraps
// ErrInvalidTabs for bad requests.
func (a *Aggregator) SaveTabs(ctx context.Context, in TabsInput) error {
	hosts, _ := a.hosts(ctx) // on error, the last known hosts are still returned
	discovered := make([]string, 0, len(hosts))
	for _, h := range hosts {
		discovered = append(discovered, h.Name)
	}
	return a.Store.Update(ctx, in.Version, func(cfg *config.Config) error {
		return ApplyTabs(cfg, in, discovered)
	})
}
