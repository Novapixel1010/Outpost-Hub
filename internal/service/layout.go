package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

// Editor is the data Edit mode starts from: every card that could be
// shown, including hidden ones, plus the config version it was built from.
type Editor struct {
	Version      string  `json:"version"`
	DefaultGroup string  `json:"default_group"`
	Groups       []Group `json:"groups"`
	// Hidden lists cards not on the dashboard: hosts with hidden = true,
	// and hosts without an entry when show_unconfigured is off.
	Hidden  []Item `json:"hidden"`
	Warning string `json:"warning,omitempty"`
	// Tabs is set while the Tabs add-on is on; every card then has its
	// Tab.
	Tabs *TabsView `json:"tabs,omitempty"`
}

// BuildEditor returns the editor view for cfg and the discovered hosts.
func BuildEditor(cfg config.Config, version string, hosts []caddy.Host, discoveryErr error) Editor {
	visible := Build(cfg, hosts, discoveryErr)

	// The hidden cards are what Build drops; build them as if shown.
	shown := map[string]bool{}
	for _, g := range visible.Groups {
		for _, it := range g.Services {
			shown[it.Host] = true
		}
	}
	all := cfg.Clone()
	all.Defaults.ShowUnconfigured = true
	for host, ov := range all.Services {
		ov.Hidden = false
		all.Services[host] = ov
	}
	for id, c := range all.CustomCards {
		c.Hidden = false
		all.CustomCards[id] = c
	}
	var hidden []Item
	for _, g := range Build(all, hosts, nil).Groups {
		for _, it := range g.Services {
			if !shown[it.Host] {
				it.Hidden = true
				hidden = append(hidden, it)
			}
		}
	}

	ed := Editor{
		Version:      version,
		DefaultGroup: defaultGroupName(cfg),
		Groups:       visible.Groups,
		Hidden:       hidden,
		Warning:      visible.Warning,
	}
	if ed.Groups == nil {
		ed.Groups = []Group{}
	}
	if ed.Hidden == nil {
		ed.Hidden = []Item{}
	}
	if cfg.Tabs.Enabled {
		v := tabsView(cfg, version, visible.Tabs)
		ed.Tabs = &v
	}
	return ed
}

// Layout is a save request from Edit mode.
type Layout struct {
	// Version is Editor.Version from when editing started.
	Version string `json:"version"`
	// Renames maps old group names to new ones. They are applied to the
	// whole config first, so services not on screen move with the group.
	Renames []Rename `json:"renames"`
	// Groups is the final order of groups and of the cards in each.
	Groups []LayoutGroup `json:"groups"`
	// Hidden lists hosts to hide.
	Hidden []string `json:"hidden"`
	// Icons sets the icon of the given hosts: an uploaded icon reference
	// ("/icons/<file>.png") or "" to remove the icon.
	Icons map[string]string `json:"icons,omitempty"`
	// Names sets the display name of the given hosts; "" goes back to the
	// name made from the hostname.
	Names map[string]string `json:"names,omitempty"`
	// Rive sets the Rive animation of the given hosts' cards; an empty
	// asset removes it.
	Rive map[string]CardRive `json:"rive,omitempty"`
	// Tabs moves the given hosts' cards to another tab (by id); ""
	// puts a card back on the default tab.
	Tabs map[string]string `json:"tabs,omitempty"`
}

// CardRive is a card's Rive animation: a .riv reference (see
// config.CleanRiveAsset), its playback mode (see config.CardRiveLoops; ""
// follows the theme), whether it's on, and the state machine to play.
// It applies to services and custom cards alike.
type CardRive struct {
	Asset string `json:"asset"`
	Loop  string `json:"loop"`
	// Enabled defaults to true when left out.
	Enabled *bool  `json:"enabled,omitempty"`
	State   string `json:"state,omitempty"`
	// Trigger is the older name of Loop ("hover", "focus" or "always"),
	// still accepted when Loop is empty.
	Trigger string `json:"trigger,omitempty"`
}

// Rename is one group rename.
type Rename struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// LayoutGroup is a group and its cards, in display order.
type LayoutGroup struct {
	Name     string   `json:"name"`
	Services []string `json:"services"`
}

// ErrInvalidLayout wraps problems with the request itself.
var ErrInvalidLayout = errors.New("invalid layout")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidLayout, fmt.Sprintf(format, args...))
}

// OrderStep is the gap between saved order values, leaving room for
// hand-inserted cards (10, 20, 30...).
const OrderStep = 10

// ApplyLayout writes l into cfg. known reports whether a host may be
// placed: it must be discovered or already have a config entry. iconOK
// reports whether an icon reference may be stored, riveOK whether a card
// animation may; "" (none) is always allowed.
//
// Keys starting with config.CustomCardPrefix name custom cards; they are
// known when the card exists, and their changes go to cfg.CustomCards,
// never to cfg.Services.
func ApplyLayout(cfg *config.Config, l Layout, knownHost func(host string) bool, iconOK, riveOK func(ref string) bool) error {
	customID := func(key string) (string, bool) {
		return strings.CutPrefix(key, config.CustomCardPrefix)
	}
	known := func(key string) bool {
		if id, ok := customID(key); ok {
			_, exists := cfg.CustomCards[id]
			return exists
		}
		return knownHost(key)
	}
	// Validate everything before changing anything.
	renames := map[string]string{}
	for _, r := range l.Renames {
		from, err := config.CleanGroupName(r.From)
		if err != nil {
			return invalid("rename: %v", err)
		}
		to, err := config.CleanGroupName(r.To)
		if err != nil {
			return invalid("rename %q: %v", from, err)
		}
		if prev, dup := renames[from]; dup && prev != to {
			return invalid("group %q renamed twice", from)
		}
		renames[from] = to
	}

	names := make([]string, len(l.Groups))
	seenGroup := map[string]bool{}
	seenHost := map[string]bool{}
	checkHost := func(raw string) (string, error) {
		h := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case h == "":
			return "", invalid("empty service host")
		case seenHost[h]:
			return "", invalid("service %q listed more than once", h)
		case !known(h):
			return "", invalid("unknown service %q", h)
		}
		seenHost[h] = true
		return h, nil
	}
	hosts := make([][]string, len(l.Groups))
	for i, g := range l.Groups {
		name, err := config.CleanGroupName(g.Name)
		if err != nil {
			return invalid("%v", err)
		}
		if seenGroup[name] {
			return invalid("group %q appears twice", name)
		}
		seenGroup[name] = true
		names[i] = name
		for _, raw := range g.Services {
			h, err := checkHost(raw)
			if err != nil {
				return err
			}
			hosts[i] = append(hosts[i], h)
		}
	}
	var hide []string
	for _, raw := range l.Hidden {
		h, err := checkHost(raw)
		if err != nil {
			return err
		}
		hide = append(hide, h)
	}

	setIcons := map[string]string{}
	for raw, ref := range l.Icons {
		h := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case h == "":
			return invalid("empty service host")
		case !known(h):
			return invalid("unknown service %q", h)
		case ref != "" && (iconOK == nil || !iconOK(ref)):
			return invalid("icon %q for %q is not an uploaded icon", ref, h)
		}
		setIcons[h] = ref
	}

	setNames := map[string]string{}
	for raw, name := range l.Names {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			return invalid("empty service host")
		}
		if !known(h) {
			return invalid("unknown service %q", h)
		}
		clean, err := config.CleanTitle(fmt.Sprintf("the name of %q", h), name)
		if err != nil {
			return invalid("%v", err)
		}
		if _, custom := customID(h); custom && clean == "" {
			return invalid("the title of %q is required", h)
		}
		setNames[h] = clean
	}

	setRive := map[string]config.CardRive{}
	for raw, cr := range l.Rive {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			return invalid("empty service host")
		}
		if !known(h) {
			return invalid("unknown service %q", h)
		}
		asset, err := config.CleanRiveAsset(cr.Asset)
		if err != nil {
			return invalid("%v", err)
		}
		if asset != "" && (riveOK == nil || !riveOK(asset)) {
			return invalid("there's no Rive animation %q", asset)
		}
		loop := strings.TrimSpace(cr.Loop)
		if loop == "" {
			loop = strings.TrimSpace(cr.Trigger)
		}
		if !config.ValidCardRiveLoop(loop) {
			return invalid("animation playback %q for %q must be empty (follow the theme) or one of %s", loop, h, strings.Join(config.CardRiveLoops, ", "))
		}
		state, err := config.CleanRiveState(cr.State)
		if err != nil {
			return invalid("%v", err)
		}
		r := config.CardRive{Asset: asset, Loop: loop, State: state, Disabled: cr.Enabled != nil && !*cr.Enabled}
		if asset == "" {
			r = config.CardRive{} // no animation: nothing else to keep
		}
		setRive[h] = r
	}

	setTabs := map[string]string{}
	for raw, tab := range l.Tabs {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			return invalid("empty service host")
		}
		if !known(h) {
			return invalid("unknown service %q", h)
		}
		if tab != "" && !cfg.Tabs.Has(tab) {
			return invalid("there's no tab %q (it may have been removed; reload the page)", tab)
		}
		setTabs[h] = tab
	}

	if err := cfg.RenameGroups(renames); err != nil {
		return invalid("%v", err)
	}

	for i, name := range names {
		for j, h := range hosts[i] {
			if id, ok := customID(h); ok {
				c := cfg.CustomCards[id]
				c.Group = name
				c.Order = (j + 1) * OrderStep
				c.Hidden = false
				cfg.CustomCards[id] = c
				continue
			}
			s := cfg.Services[h]
			s.Group = name
			s.Order = (j + 1) * OrderStep
			s.Hidden = false
			cfg.Services[h] = s
		}
	}
	for _, h := range hide {
		if id, ok := customID(h); ok {
			c := cfg.CustomCards[id]
			c.Hidden = true
			cfg.CustomCards[id] = c
			continue
		}
		s, ok := cfg.Services[h]
		if !ok && !cfg.Defaults.ShowUnconfigured {
			// Already off the dashboard; don't add an entry just to say so.
			continue
		}
		s.Hidden = true
		cfg.Services[h] = s
	}

	for h, name := range setNames {
		if id, ok := customID(h); ok {
			c := cfg.CustomCards[id]
			c.Title = name
			cfg.CustomCards[id] = c
			continue
		}
		s, ok := cfg.Services[h]
		if !ok && name == "" {
			continue
		}
		s.Name = name
		cfg.Services[h] = s
	}
	for h, cr := range setRive {
		if id, ok := customID(h); ok {
			c := cfg.CustomCards[id]
			c.SetRive(cr)
			cfg.CustomCards[id] = c
			continue
		}
		s, ok := cfg.Services[h]
		if !ok && cr.Asset == "" {
			continue // nothing to remove
		}
		s.SetRive(cr)
		cfg.Services[h] = s
	}
	for h, tab := range setTabs {
		if id, ok := customID(h); ok {
			c := cfg.CustomCards[id]
			c.Tab = tab
			cfg.CustomCards[id] = c
			continue
		}
		s, ok := cfg.Services[h]
		if !ok && (tab == "" || !cfg.Defaults.ShowUnconfigured) {
			continue // nothing to change, or it would show a card that's off
		}
		s.Tab = tab
		cfg.Services[h] = s
	}
	for h, ref := range setIcons {
		if id, ok := customID(h); ok {
			c := cfg.CustomCards[id]
			c.Icon = ref
			cfg.CustomCards[id] = c
			continue
		}
		s, ok := cfg.Services[h]
		if !ok && ref == "" {
			continue // nothing to remove
		}
		s.Icon = ref
		cfg.Services[h] = s
	}

	// Saved groups come first in the order shown. Groups that end up with
	// no cards are dropped; other names already in group_order are kept.
	used := map[string]bool{}
	for _, s := range cfg.Services {
		used[effectiveGroup(s, cfg)] = true
	}
	for _, c := range cfg.CustomCards {
		used[effectiveGroup(config.Service{Group: c.Group}, cfg)] = true
	}
	var order []string
	listed := map[string]bool{}
	add := func(g string) {
		if !listed[g] {
			listed[g] = true
			order = append(order, g)
		}
	}
	for i, name := range names {
		if len(hosts[i]) > 0 {
			add(name)
		}
	}
	for _, g := range cfg.Defaults.GroupOrder {
		if !seenGroup[g] || used[g] {
			add(g)
		}
	}
	cfg.Defaults.GroupOrder = order
	return nil
}

func effectiveGroup(s config.Service, cfg *config.Config) string {
	if g := strings.TrimSpace(s.Group); g != "" {
		return g
	}
	return defaultGroupName(*cfg)
}

func defaultGroupName(cfg config.Config) string {
	if g := strings.TrimSpace(cfg.Defaults.DefaultGroup); g != "" {
		return g
	}
	return "Services"
}

// IconChecker reports whether an icon reference may be stored by Edit
// mode (an uploaded icon that exists on disk).
type IconChecker interface {
	Exists(ref string) bool
}

// Editor returns the editor view.
func (a *Aggregator) Editor(ctx context.Context) Editor {
	cfg, version := a.Store.Snapshot()
	hosts, err := a.hosts(ctx)
	return BuildEditor(cfg, version, hosts, err)
}

// SaveLayout validates l and saves it. It returns the store's conflict
// error if the dashboard changed since l.Version, and wraps
// ErrInvalidLayout for bad requests.
func (a *Aggregator) SaveLayout(ctx context.Context, l Layout) error {
	discovered := map[string]bool{}
	hosts, _ := a.hosts(ctx) // on error, the last known hosts are still returned
	for _, h := range hosts {
		discovered[h.Name] = true
	}
	return a.Store.Update(ctx, l.Version, func(cfg *config.Config) error {
		var iconOK func(string) bool
		if a.Icons != nil {
			iconOK = a.Icons.Exists
		}
		return ApplyLayout(cfg, l, func(h string) bool {
			_, configured := cfg.Services[h]
			return discovered[h] || configured
		}, iconOK, a.RiveOK)
	})
}

func (a *Aggregator) hosts(ctx context.Context) ([]caddy.Host, error) {
	if a.Discoverer == nil {
		return nil, nil
	}
	return a.Discoverer.Hosts(ctx)
}
