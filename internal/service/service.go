// Package service merges hosts discovered from Caddy with the saved
// per-service settings into the grouped list the dashboard displays.
package service

import (
	"context"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

// Discoverer lists hosts from a reverse proxy.
type Discoverer interface {
	Hosts(ctx context.Context) ([]caddy.Host, error)
}

// Item is one dashboard card.
type Item struct {
	Host  string `json:"host"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Group string `json:"group"`
	Icon  string `json:"icon,omitempty"`
	// IconRef is the saved icon value; Icon may be resolved to a URL.
	IconRef     string `json:"icon_ref,omitempty"`
	Description string `json:"description,omitempty"`
	// Discovered is false for config-only links Caddy doesn't report.
	Discovered bool `json:"discovered"`
	// Hidden is set only in the editor view (see BuildEditor).
	Hidden bool `json:"hidden,omitempty"`
	// The card's Rive animation, the same for services and custom cards
	// (see config.CardRive): the .riv reference, the card's own playback
	// mode ("" follows the theme), whether it's on, and the state machine.
	RiveAsset   string `json:"rive_asset,omitempty"`
	RiveLoop    string `json:"rive_loop,omitempty"`
	RiveEnabled bool   `json:"rive_enabled"`
	RiveState   string `json:"rive_state,omitempty"`
	// Custom marks a link card added in Edit mode; its Host is
	// "custom/<id>" (see config.CustomCardKey) and Domain is the host
	// name of its URL, shown on the card instead.
	Custom bool   `json:"custom,omitempty"`
	ID     string `json:"id,omitempty"`
	Domain string `json:"domain,omitempty"`
	// Tab is the id of the tab the card is shown on, while the Tabs
	// add-on is on (see config.Tabs.Resolve); "" otherwise.
	Tab   string `json:"tab,omitempty"`
	order int
}

// Group is a titled set of cards.
type Group struct {
	Name     string `json:"name"`
	Services []Item `json:"services"`
}

// Dashboard is everything the UI renders.
type Dashboard struct {
	Title  string    `json:"title"`
	Groups []Group   `json:"groups"`
	Total  int       `json:"total"`
	Built  time.Time `json:"built"`
	// Warning describes a discovery failure; stale results may still be shown.
	Warning string `json:"warning,omitempty"`
	// Tabs is set while the Tabs add-on is on: every tab in order, each
	// with the groups and cards on it. Groups still holds every card.
	Tabs []TabView `json:"tabs,omitempty"`
}

// TabView is one tab of the dashboard and the cards on it, grouped as in
// Dashboard.Groups.
type TabView struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	System bool    `json:"system"`
	Count  int     `json:"count"`
	Groups []Group `json:"groups"`
}

// Build combines discovery results with cfg.
func Build(cfg config.Config, hosts []caddy.Host, discoveryErr error) Dashboard {
	defaultGroup := defaultGroupName(cfg)

	items := map[string]Item{}
	for _, h := range hosts {
		ov, configured := cfg.Services[h.Name]
		if ov.Hidden || (!configured && !cfg.Defaults.ShowUnconfigured) {
			continue
		}
		items[h.Name] = apply(Item{Host: h.Name, URL: h.URL, Discovered: true}, ov, defaultGroup)
	}
	// Config entries with an explicit URL appear even if Caddy doesn't list them.
	for host, ov := range cfg.Services {
		if _, ok := items[host]; ok || ov.Hidden || ov.URL == "" {
			continue
		}
		items[host] = apply(Item{Host: host}, ov, defaultGroup)
	}
	// Custom cards sit alongside; their keys can't clash with host names.
	for id, c := range cfg.CustomCards {
		if c.Hidden {
			continue
		}
		items[config.CustomCardKey(id)] = customItem(id, c, defaultGroup)
	}

	if cfg.Tabs.Enabled {
		for key, it := range items {
			if it.Custom {
				it.Tab = cfg.Tabs.Resolve(cfg.CustomCards[it.ID].Tab)
			} else {
				it.Tab = cfg.Tabs.Resolve(cfg.Services[key].Tab)
			}
			items[key] = it
		}
	}

	byGroup := map[string][]Item{}
	for _, it := range items {
		byGroup[it.Group] = append(byGroup[it.Group], it)
	}
	d := Dashboard{Title: cfg.Title, Total: len(items), Built: time.Now()}
	for _, name := range orderGroups(byGroup, cfg.Defaults.GroupOrder) {
		svcs := byGroup[name]
		sort.Slice(svcs, func(i, j int) bool {
			if svcs[i].order != svcs[j].order {
				return svcs[i].order < svcs[j].order
			}
			a, b := strings.ToLower(svcs[i].Name), strings.ToLower(svcs[j].Name)
			if a != b {
				return a < b
			}
			return svcs[i].Host < svcs[j].Host
		})
		d.Groups = append(d.Groups, Group{Name: name, Services: svcs})
	}
	if discoveryErr != nil {
		d.Warning = discoveryErr.Error()
	}
	if cfg.Tabs.Enabled {
		d.Tabs = tabViews(cfg.Tabs, d.Groups)
	}
	return d
}

// tabViews splits groups by tab, keeping the order of groups and cards.
func tabViews(tabs config.Tabs, groups []Group) []TabView {
	out := make([]TabView, 0, len(tabs.List))
	for _, t := range tabs.List {
		v := TabView{ID: t.ID, Name: t.Name, System: t.System, Groups: []Group{}}
		for _, g := range groups {
			var svcs []Item
			for _, it := range g.Services {
				if it.Tab == t.ID {
					svcs = append(svcs, it)
				}
			}
			if len(svcs) > 0 {
				v.Groups = append(v.Groups, Group{Name: g.Name, Services: svcs})
				v.Count += len(svcs)
			}
		}
		out = append(out, v)
	}
	return out
}

func apply(it Item, ov config.Service, defaultGroup string) Item {
	it.Name = firstNonEmpty(ov.Name, prettyName(it.Host))
	it.Group = firstNonEmpty(strings.TrimSpace(ov.Group), defaultGroup)
	it.Icon = ov.Icon
	it.IconRef = ov.Icon
	it.Description = ov.Description
	it.setRive(ov.Rive())
	it.order = ov.Order
	if ov.URL != "" {
		it.URL = ov.URL
	}
	return it
}

func customItem(id string, c config.CustomCard, defaultGroup string) Item {
	it := Item{
		Host:        config.CustomCardKey(id),
		Name:        c.Title,
		URL:         c.URL,
		Group:       firstNonEmpty(strings.TrimSpace(c.Group), defaultGroup),
		Icon:        c.Icon,
		IconRef:     c.Icon,
		Description: c.Description,
		Custom:      true,
		ID:          id,
		order:       c.Order,
	}
	it.setRive(c.Rive())
	if u, err := url.Parse(c.URL); err == nil {
		it.Domain = u.Hostname()
	}
	return it
}

func (it *Item) setRive(r config.CardRive) {
	it.RiveAsset, it.RiveLoop, it.RiveEnabled, it.RiveState = r.Asset, r.Loop, !r.Disabled, r.State
}

// CardRive returns the item's animation settings.
func (it Item) CardRive() config.CardRive {
	return config.CardRive{Asset: it.RiveAsset, Loop: it.RiveLoop, Disabled: !it.RiveEnabled, State: it.RiveState}
}

// orderGroups puts configured groups first in the given order, then the
// rest alphabetically.
func orderGroups(byGroup map[string][]Item, preferred []string) []string {
	var out []string
	used := map[string]bool{}
	for _, g := range preferred {
		if _, ok := byGroup[g]; ok && !used[g] {
			out = append(out, g)
			used[g] = true
		}
	}
	var rest []string
	for g := range byGroup {
		if !used[g] {
			rest = append(rest, g)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return strings.ToLower(rest[i]) < strings.ToLower(rest[j]) })
	return append(out, rest...)
}

// prettyName turns "jelly-fin.home.arpa" into "Jelly Fin".
func prettyName(host string) string {
	label := host
	if i := strings.IndexByte(label, '.'); i > 0 {
		label = label[:i]
	}
	words := strings.FieldsFunc(label, func(r rune) bool { return r == '-' || r == '_' })
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	if len(words) == 0 {
		return host
	}
	return strings.Join(words, " ")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ConfigStore holds the configuration the dashboard is built from: the
// dashboard database merged with config.toml's deployment settings.
type ConfigStore interface {
	Get() config.Config
	Snapshot() (config.Config, string)
	Update(ctx context.Context, expectVersion string, fn func(*config.Config) error) error
}

// Aggregator builds dashboards from a live config store and discoverer.
type Aggregator struct {
	Store      ConfigStore
	Discoverer Discoverer
	// Icons validates uploaded icon references; nil disables icon changes.
	Icons IconChecker
	// RiveOK reports whether a card animation reference names an existing
	// .riv file; nil disables card animation changes.
	RiveOK func(ref string) bool
}

// Dashboard returns the current dashboard.
func (a *Aggregator) Dashboard(ctx context.Context) Dashboard {
	cfg := a.Store.Get()
	hosts, err := a.hosts(ctx)
	return Build(cfg, hosts, err)
}
