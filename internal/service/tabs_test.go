package service

import (
	"errors"
	"reflect"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/config"
)

func tabsCfg() config.Config {
	cfg := layoutCfg()
	cfg.Tabs = config.Tabs{Enabled: true, DefaultCaddy: "services", List: append(config.SystemTabs(),
		config.Tab{ID: "media", Name: "Media"})}
	cfg.Services["plex.lan"] = config.Service{Name: "Plex", Group: "Media", Tab: "media"}
	cfg.Services["ha.lan"] = config.Service{Name: "HA", Group: "Home", Tab: "gone"} // a removed tab
	cfg.CustomCards = map[string]config.CustomCard{
		"blog": {Title: "Blog", URL: "https://blog.example", Group: "Reading", Tab: "bookmarks"},
	}
	return cfg
}

// tabCards lists "host@tab" for every card on each tab of d.
func tabCards(d Dashboard) map[string][]string {
	out := map[string][]string{}
	for _, t := range d.Tabs {
		out[t.ID] = []string{}
		for _, g := range t.Groups {
			for _, it := range g.Services {
				if it.Tab != t.ID {
					panic(it.Host + " on " + t.ID + " says " + it.Tab)
				}
				out[t.ID] = append(out[t.ID], g.Name+"/"+it.Host)
			}
		}
	}
	return out
}

func TestBuildTabs(t *testing.T) {
	cfg := tabsCfg()
	d := Build(cfg, layoutHosts, nil)
	want := map[string][]string{
		// jelly has no tab and ha's tab is gone: both on the default tab.
		"services":  {"Media/jelly.lan", "Home/ha.lan", "Services/new.lan"},
		"bookmarks": {"Reading/custom/blog"},
		"media":     {"Media/plex.lan"},
	}
	if got := tabCards(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("tabs %v", got)
	}
	if d.Tabs[0].Count != 3 || d.Tabs[2].Name != "Media" || !d.Tabs[0].System || d.Tabs[2].System {
		t.Fatalf("%+v", d.Tabs)
	}
	// Every card is still in Groups.
	n := 0
	for _, g := range d.Groups {
		n += len(g.Services)
	}
	if n != d.Total || n != 5 {
		t.Fatalf("groups hold %d of %d", n, d.Total)
	}

	// The default tab moves cards without one of their own.
	cfg.Tabs.DefaultCaddy = "media"
	if got := tabCards(Build(cfg, layoutHosts, nil)); len(got["media"]) != 4 || len(got["services"]) != 0 {
		t.Fatalf("default media: %v", got)
	}

	// Off: no tabs, nothing dropped, no tab on the cards.
	cfg.Tabs.Enabled = false
	d = Build(cfg, layoutHosts, nil)
	if d.Tabs != nil || d.Total != 5 {
		t.Fatalf("off: %+v", d)
	}
	for _, g := range d.Groups {
		for _, it := range g.Services {
			if it.Tab != "" {
				t.Fatalf("off: %s has tab %q", it.Host, it.Tab)
			}
		}
	}
}

func TestApplyTabs(t *testing.T) {
	hosts := []string{"plex.lan", "jelly.lan", "ha.lan", "secret.lan", "new.lan"}
	on, off := true, false

	t.Run("add rename reorder", func(t *testing.T) {
		cfg := tabsCfg()
		err := ApplyTabs(&cfg, TabsInput{Enabled: &off, Tabs: []TabInput{
			{ID: "media", Name: " Movies & TV "},
			{ID: "services", Name: "Apps"},
			{Name: "Kids"},
			{Name: "Media"}, // "media" is taken
			{ID: "bookmarks", Name: "Bookmarks"},
		}}, hosts)
		if err != nil {
			t.Fatal(err)
		}
		want := []config.Tab{
			{ID: "media", Name: "Movies & TV"},
			{ID: "services", Name: "Apps", System: true},
			{ID: "kids", Name: "Kids"},
			{ID: "media-2", Name: "Media"},
			{ID: "bookmarks", Name: "Bookmarks", System: true},
		}
		if !reflect.DeepEqual(cfg.Tabs.List, want) || cfg.Tabs.Enabled || cfg.Tabs.DefaultCaddy != "services" {
			t.Fatalf("%+v", cfg.Tabs)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
		// Nothing about the cards changed.
		if cfg.Services["plex.lan"].Tab != "media" || cfg.Services["jelly.lan"].Tab != "" || len(cfg.Services) != 5 {
			t.Fatalf("services %+v", cfg.Services)
		}
	})

	t.Run("remove reassigns cards", func(t *testing.T) {
		cfg := tabsCfg()
		cfg.CustomCards["blog"] = config.CustomCard{Title: "Blog", URL: "https://blog.example", Tab: "media"}
		if err := ApplyTabs(&cfg, TabsInput{Tabs: []TabInput{{ID: "services", Name: "Services"}, {ID: "bookmarks", Name: "Bookmarks"}}}, hosts); err != nil {
			t.Fatal(err)
		}
		if cfg.Tabs.Has("media") || cfg.Services["plex.lan"].Tab != "services" || cfg.CustomCards["blog"].Tab != "services" {
			t.Fatalf("%+v plex=%q blog=%q", cfg.Tabs, cfg.Services["plex.lan"].Tab, cfg.CustomCards["blog"].Tab)
		}
		if got := tabCards(Build(cfg, layoutHosts, nil)); len(got["services"]) != 5 {
			t.Fatalf("orphaned cards: %v", got)
		}
	})

	t.Run("remove the default tab", func(t *testing.T) {
		cfg := tabsCfg()
		cfg.Tabs.DefaultCaddy = "media"
		if err := ApplyTabs(&cfg, TabsInput{Tabs: []TabInput{{ID: "bookmarks", Name: "Bookmarks"}, {ID: "services", Name: "Services"}}}, hosts); err != nil {
			t.Fatal(err)
		}
		if cfg.Tabs.DefaultCaddy != "services" || cfg.Services["plex.lan"].Tab != "services" || cfg.Services["jelly.lan"].Tab != "" {
			t.Fatalf("%+v plex=%q", cfg.Tabs, cfg.Services["plex.lan"].Tab)
		}
	})

	t.Run("default tab keeps existing cards", func(t *testing.T) {
		cfg := tabsCfg()
		if err := ApplyTabs(&cfg, TabsInput{Enabled: &on, DefaultTab: "media"}, hosts); err != nil {
			t.Fatal(err)
		}
		if cfg.Tabs.DefaultCaddy != "media" {
			t.Fatalf("%+v", cfg.Tabs)
		}
		// Cards that followed the old default stay on Services; moved
		// cards stay where they were moved to.
		got := tabCards(Build(cfg, layoutHosts, nil))
		want := map[string][]string{
			"services":  {"Media/jelly.lan", "Home/ha.lan", "Services/new.lan"},
			"bookmarks": {"Reading/custom/blog"},
			"media":     {"Media/plex.lan"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("after: %v", got)
		}
		// new.lan has no config entry: it got one with just its tab.
		if s := cfg.Services["new.lan"]; s != (config.Service{Tab: "services"}) {
			t.Fatalf("new.lan %+v", s)
		}
		// A host Caddy reports from now on goes to the new default.
		more := append(layoutHosts, layoutHosts[0])
		more[len(more)-1].Name = "later.lan"
		if got := tabCards(Build(cfg, more, nil)); !reflect.DeepEqual(got["media"], []string{"Media/plex.lan", "Services/later.lan"}) {
			t.Fatalf("new host: %v", got)
		}
	})

	t.Run("unconfigured hosts off the dashboard get no entry", func(t *testing.T) {
		cfg := tabsCfg()
		cfg.Defaults.ShowUnconfigured = false
		if err := ApplyTabs(&cfg, TabsInput{DefaultTab: "media"}, hosts); err != nil {
			t.Fatal(err)
		}
		if _, ok := cfg.Services["new.lan"]; ok {
			t.Fatal("new.lan was added")
		}
	})

	for name, in := range map[string]TabsInput{
		"blank name":      {Tabs: []TabInput{{ID: "services", Name: "Services"}, {ID: "bookmarks", Name: "Bookmarks"}, {Name: "  "}}},
		"same name":       {Tabs: []TabInput{{ID: "services", Name: "Services"}, {ID: "bookmarks", Name: "services"}}},
		"system removed":  {Tabs: []TabInput{{ID: "services", Name: "Services"}, {ID: "media", Name: "Media"}}},
		"unknown id":      {Tabs: []TabInput{{ID: "services", Name: "Services"}, {ID: "bookmarks", Name: "Bookmarks"}, {ID: "nope", Name: "Nope"}}},
		"listed twice":    {Tabs: []TabInput{{ID: "services", Name: "Services"}, {ID: "bookmarks", Name: "Bookmarks"}, {ID: "media", Name: "A"}, {ID: "media", Name: "B"}}},
		"unknown default": {DefaultTab: "nope"},
		"long name":       {Tabs: []TabInput{{ID: "services", Name: "Services"}, {ID: "bookmarks", Name: "Bookmarks"}, {Name: "This tab name is far too long to fit in the bar"}}},
	} {
		cfg := tabsCfg()
		before := cfg.Clone()
		err := ApplyTabs(&cfg, in, hosts)
		if !errors.Is(err, ErrInvalidTabs) {
			t.Errorf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(cfg.Tabs, before.Tabs) {
			t.Errorf("%s: changed the tabs: %+v", name, cfg.Tabs)
		}
	}
}

func TestLayoutMovesCardsBetweenTabs(t *testing.T) {
	cfg := tabsCfg()
	l := Layout{
		Groups: []LayoutGroup{
			{Name: "Media", Services: []string{"plex.lan", "jelly.lan"}},
			{Name: "Home", Services: []string{"ha.lan", "new.lan"}},
			{Name: "Reading", Services: []string{"custom/blog"}},
		},
		Tabs: map[string]string{"jelly.lan": "media", "custom/blog": "media", "plex.lan": ""},
	}
	if err := ApplyLayout(&cfg, l, knownIn(&cfg), nil, nil); err != nil {
		t.Fatal(err)
	}
	got := tabCards(Build(cfg, layoutHosts, nil))
	want := map[string][]string{
		"services":  {"Media/plex.lan", "Home/ha.lan", "Home/new.lan"},
		"bookmarks": {},
		"media":     {"Media/jelly.lan", "Reading/custom/blog"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}

	for name, tabs := range map[string]map[string]string{
		"unknown tab":  {"plex.lan": "nope"},
		"unknown host": {"nope.lan": "media"},
	} {
		cfg := tabsCfg()
		err := ApplyLayout(&cfg, Layout{Tabs: tabs}, knownIn(&cfg), nil, nil)
		if !errors.Is(err, ErrInvalidLayout) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEditorTabs(t *testing.T) {
	cfg := tabsCfg()
	ed := BuildEditor(cfg, "v1", layoutHosts, nil)
	if ed.Tabs == nil || !ed.Tabs.Enabled || ed.Tabs.DefaultTab != "services" || len(ed.Tabs.Tabs) != 3 || ed.Tabs.Tabs[0].Cards != 3 {
		t.Fatalf("%+v", ed.Tabs)
	}
	for _, it := range ed.Hidden {
		if it.Tab == "" {
			t.Fatalf("hidden %s has no tab", it.Host)
		}
	}
	cfg.Tabs.Enabled = false
	if ed := BuildEditor(cfg, "v1", layoutHosts, nil); ed.Tabs != nil {
		t.Fatalf("off: %+v", ed.Tabs)
	}
}

func TestCardTab(t *testing.T) {
	if _, err := CleanCard(CardInput{Title: "A", URL: "https://a.example", Tab: "Not An ID"}, nil); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("bad tab: %v", err)
	}
	c, err := CleanCard(CardInput{Title: "A", URL: "https://a.example", Tab: "media"}, nil)
	if err != nil || c.Tab != "media" {
		t.Fatalf("%+v %v", c, err)
	}
}
