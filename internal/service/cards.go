package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/icons"
)

// CardInput is a request to add or change a custom card.
type CardInput struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Group       string `json:"group"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
	Hidden      bool   `json:"hidden"`
	// Tab is the id of the tab to put the card on (see config.Tabs); ""
	// is the default tab for a new card and leaves an edited card's tab
	// as it is.
	Tab string `json:"tab,omitempty"`
	// Order places the card within its group (see OrderStep). Nil puts a
	// new card, or one moved to another group, last in its group and
	// leaves an edited card where it is.
	Order *int `json:"order,omitempty"`
	// Version, when set, is the dashboard version the change was made
	// against; a different current version fails with the store's
	// conflict error, as in SaveLayout.
	Version string `json:"version,omitempty"`
}

// ErrInvalidCard wraps problems with a custom card request.
var ErrInvalidCard = errors.New("invalid card")

// ErrCardNotFound means there is no custom card with the given id.
var ErrCardNotFound = errors.New("there's no custom card with that id")

func invalidCard(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidCard, fmt.Sprintf(format, args...))
}

// CleanCard checks in and returns the card to store, without its order.
// iconOK reports whether an uploaded icon ("/icons/...") exists; icon
// names such as "plex" and "" (the letter badge) are always allowed.
func CleanCard(in CardInput, iconOK func(ref string) bool) (config.CustomCard, error) {
	var c config.CustomCard
	var err error
	if c.Title, err = config.CleanCardTitle(in.Title); err != nil {
		return c, invalidCard("%v", err)
	}
	if c.URL, err = config.CleanCardURL(in.URL); err != nil {
		return c, invalidCard("%v", err)
	}
	if g := strings.TrimSpace(in.Group); g != "" {
		if c.Group, err = config.CleanGroupName(g); err != nil {
			return c, invalidCard("%v", err)
		}
	}
	if c.Description, err = config.CleanCardDescription(in.Description); err != nil {
		return c, invalidCard("%v", err)
	}
	if c.Icon, err = config.CleanCardIcon(in.Icon); err != nil {
		return c, invalidCard("%v", err)
	}
	if strings.HasPrefix(c.Icon, icons.URLPrefix) && (iconOK == nil || !iconOK(c.Icon)) {
		return c, invalidCard("icon %q is not an uploaded icon", c.Icon)
	}
	if in.Order != nil {
		if *in.Order < 0 || *in.Order > 1_000_000 {
			return c, invalidCard("order must be between 0 and 1000000")
		}
		c.Order = *in.Order
	}
	c.Hidden = in.Hidden
	if in.Tab != "" && !config.ValidTabID(in.Tab) {
		return c, invalidCard("there's no tab %q", in.Tab)
	}
	c.Tab = in.Tab
	return c, nil
}

// lastOrder is the order that puts a card after everything already in
// group (an effective group name: "" is the default group).
func lastOrder(cfg *config.Config, group, skipID string) int {
	max := 0
	for _, s := range cfg.Services {
		if effectiveGroup(s, cfg) == group && s.Order > max {
			max = s.Order
		}
	}
	for id, c := range cfg.CustomCards {
		if id != skipID && effectiveGroup(config.Service{Group: c.Group}, cfg) == group && c.Order > max {
			max = c.Order
		}
	}
	return (max/OrderStep + 1) * OrderStep
}

// newCardID returns an unused id made from title.
func newCardID(cfg *config.Config, title string) string {
	base := config.CardSlug(title)
	id := base
	for n := 2; ; n++ {
		if _, taken := cfg.CustomCards[id]; !taken {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}

// listGroup adds a new group to the end of group_order, so a card added
// to a new group shows up after the existing ones (when the order is
// left to the alphabet, it stays that way).
func listGroup(cfg *config.Config, group string) {
	if group == "" || len(cfg.Defaults.GroupOrder) == 0 {
		return
	}
	for _, g := range cfg.Defaults.GroupOrder {
		if g == group {
			return
		}
	}
	cfg.Defaults.GroupOrder = append(cfg.Defaults.GroupOrder, group)
}

func (a *Aggregator) iconOK() func(string) bool {
	if a.Icons == nil {
		return nil
	}
	return a.Icons.Exists
}

// CreateCard validates in and adds it as a new custom card, returning its
// id. Services are left as they are.
func (a *Aggregator) CreateCard(ctx context.Context, in CardInput) (string, error) {
	card, err := CleanCard(in, a.iconOK())
	if err != nil {
		return "", err
	}
	var id string
	err = a.Store.Update(ctx, in.Version, func(cfg *config.Config) error {
		if cfg.CustomCards == nil {
			cfg.CustomCards = map[string]config.CustomCard{}
		}
		if card.Tab != "" && !cfg.Tabs.Has(card.Tab) {
			return invalidCard("there's no tab %q (it may have been removed; reload the page)", card.Tab)
		}
		id = newCardID(cfg, card.Title)
		if in.Order == nil {
			card.Order = lastOrder(cfg, effectiveGroup(config.Service{Group: card.Group}, cfg), "")
		}
		listGroup(cfg, card.Group)
		cfg.CustomCards[id] = card
		return nil
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// UpdateCard replaces the custom card id with in.
func (a *Aggregator) UpdateCard(ctx context.Context, id string, in CardInput) error {
	card, err := CleanCard(in, a.iconOK())
	if err != nil {
		return err
	}
	return a.Store.Update(ctx, in.Version, func(cfg *config.Config) error {
		old, ok := cfg.CustomCards[id]
		if !ok {
			return ErrCardNotFound
		}
		if in.Order == nil {
			oldGroup := effectiveGroup(config.Service{Group: old.Group}, cfg)
			newGroup := effectiveGroup(config.Service{Group: card.Group}, cfg)
			if oldGroup == newGroup {
				card.Order = old.Order
			} else {
				card.Order = lastOrder(cfg, newGroup, id)
			}
		}
		// The card's animation is set from its ✨ button (PUT /api/layout)
		// and stays as it is here.
		card.SetRive(old.Rive())
		if card.Tab == "" {
			card.Tab = old.Tab
		} else if card.Tab != old.Tab && !cfg.Tabs.Has(card.Tab) {
			return invalidCard("there's no tab %q (it may have been removed; reload the page)", card.Tab)
		}
		listGroup(cfg, card.Group)
		cfg.CustomCards[id] = card
		return nil
	})
}

// DeleteCard removes the custom card id. version works as in CardInput.
func (a *Aggregator) DeleteCard(ctx context.Context, id, version string) error {
	return a.Store.Update(ctx, version, func(cfg *config.Config) error {
		if _, ok := cfg.CustomCards[id]; !ok {
			return ErrCardNotFound
		}
		delete(cfg.CustomCards, id)
		return nil
	})
}

// Cards lists every custom card, hidden ones included, in dashboard order
// (group, then order, then title).
func (a *Aggregator) Cards() []Item {
	cfg := a.Store.Get()
	def := defaultGroupName(cfg)
	out := make([]Item, 0, len(cfg.CustomCards))
	for id, c := range cfg.CustomCards {
		it := customItem(id, c, def)
		it.Hidden = c.Hidden
		if cfg.Tabs.Enabled {
			it.Tab = cfg.Tabs.Resolve(c.Tab)
		}
		out = append(out, it)
	}
	rank := map[string]int{}
	for i, g := range cfg.Defaults.GroupOrder {
		if _, ok := rank[g]; !ok {
			rank[g] = i
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Group != b.Group {
			ra, oka := rank[a.Group]
			rb, okb := rank[b.Group]
			switch {
			case oka && okb:
				return ra < rb
			case oka != okb:
				return oka
			}
			return strings.ToLower(a.Group) < strings.ToLower(b.Group)
		}
		if a.order != b.order {
			return a.order < b.order
		}
		if x, y := strings.ToLower(a.Name), strings.ToLower(b.Name); x != y {
			return x < y
		}
		return a.ID < b.ID
	})
	return out
}

// CardByID returns the custom card id as an item, hidden or not.
func (a *Aggregator) CardByID(id string) (Item, bool) {
	cfg := a.Store.Get()
	c, ok := cfg.CustomCards[id]
	if !ok {
		return Item{}, false
	}
	it := customItem(id, c, defaultGroupName(cfg))
	it.Hidden = c.Hidden
	if cfg.Tabs.Enabled {
		it.Tab = cfg.Tabs.Resolve(c.Tab)
	}
	return it, true
}
