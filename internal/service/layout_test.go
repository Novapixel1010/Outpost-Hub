package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

func layoutCfg() config.Config {
	cfg := config.Default()
	cfg.Defaults.GroupOrder = []string{"Media", "Home", "Spare"}
	cfg.Services = map[string]config.Service{
		"plex.lan":    {Name: "Plex", Group: "Media"},
		"jelly.lan":   {Name: "Jellyfin", Group: "Media"},
		"ha.lan":      {Name: "HA", Group: "Home"},
		"secret.lan":  {Name: "Secret", Group: "Home", Hidden: true},
		"offline.lan": {Name: "Offline", Group: "Media"}, // not discovered, no url
	}
	return cfg
}

var layoutHosts = []caddy.Host{
	{Name: "plex.lan"}, {Name: "jelly.lan"}, {Name: "ha.lan"}, {Name: "secret.lan"}, {Name: "new.lan"},
}

func knownIn(cfg *config.Config) func(string) bool {
	return func(h string) bool {
		for _, x := range layoutHosts {
			if x.Name == h {
				return true
			}
		}
		_, ok := cfg.Services[h]
		return ok
	}
}

func TestBuildEditorIncludesHidden(t *testing.T) {
	cfg := layoutCfg()
	cfg.Defaults.ShowUnconfigured = false
	ed := BuildEditor(cfg, "v1", layoutHosts, nil)
	var hidden []string
	for _, it := range ed.Hidden {
		hidden = append(hidden, it.Host+"/"+it.Group)
		if !it.Hidden {
			t.Errorf("%s not flagged hidden", it.Host)
		}
	}
	// secret is hidden = true; new.lan is unconfigured with show_unconfigured off.
	if want := []string{"secret.lan/Home", "new.lan/Services"}; !reflect.DeepEqual(hidden, want) {
		t.Fatalf("hidden %v", hidden)
	}
	if ed.Version != "v1" || len(ed.Groups) != 2 {
		t.Fatalf("%+v", ed)
	}
}

func TestApplyLayout(t *testing.T) {
	cfg := layoutCfg()
	l := Layout{
		Renames: []Rename{{From: "Media", To: "Movies & TV"}},
		Groups: []LayoutGroup{
			{Name: "Home", Services: []string{"secret.lan", "ha.lan"}}, // unhide secret, put it first
			{Name: " Movies & TV ", Services: []string{"jelly.lan"}},
			{Name: "Kids", Services: []string{"new.lan"}}, // new group, unconfigured host
		},
		Hidden: []string{"plex.lan"},
	}
	if err := ApplyLayout(&cfg, l, knownIn(&cfg), nil, nil); err != nil {
		t.Fatal(err)
	}
	s := cfg.Services
	check := func(h, group string, order int, hidden bool) {
		t.Helper()
		if got := s[h]; got.Group != group || got.Order != order || got.Hidden != hidden {
			t.Errorf("%s = %+v, want group=%q order=%d hidden=%v", h, got, group, order, hidden)
		}
	}
	check("secret.lan", "Home", 10, false)
	check("ha.lan", "Home", 20, false)
	check("jelly.lan", "Movies & TV", 10, false)
	check("new.lan", "Kids", 10, false)
	check("plex.lan", "Movies & TV", 0, true) // renamed with its group, then hidden
	check("offline.lan", "Movies & TV", 0, false)
	if s["plex.lan"].Name != "Plex" {
		t.Error("metadata should be kept")
	}
	if want := []string{"Home", "Movies & TV", "Kids", "Spare"}; !reflect.DeepEqual(cfg.Defaults.GroupOrder, want) {
		t.Errorf("group_order %v", cfg.Defaults.GroupOrder)
	}

	// The result shows what was saved.
	d := Build(cfg, layoutHosts, nil)
	var got []string
	for _, g := range d.Groups {
		for _, it := range g.Services {
			got = append(got, g.Name+":"+it.Host)
		}
	}
	want := []string{"Home:secret.lan", "Home:ha.lan", "Movies & TV:jelly.lan", "Kids:new.lan"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("dashboard %v", got)
	}
}

func TestApplyLayoutDropsEmptiedGroups(t *testing.T) {
	cfg := layoutCfg()
	l := Layout{Groups: []LayoutGroup{
		{Name: "Media", Services: []string{"plex.lan", "jelly.lan", "ha.lan"}},
		{Name: "Home"},
	}}
	if err := ApplyLayout(&cfg, l, knownIn(&cfg), nil, nil); err != nil {
		t.Fatal(err)
	}
	// Home still holds the hidden secret.lan, so it stays listed.
	if want := []string{"Media", "Home", "Spare"}; !reflect.DeepEqual(cfg.Defaults.GroupOrder, want) {
		t.Errorf("group_order %v", cfg.Defaults.GroupOrder)
	}
	cfg.Services["secret.lan"] = config.Service{Group: "Media", Hidden: true}
	if err := ApplyLayout(&cfg, l, knownIn(&cfg), nil, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Media", "Spare"}; !reflect.DeepEqual(cfg.Defaults.GroupOrder, want) {
		t.Errorf("empty group kept: %v", cfg.Defaults.GroupOrder)
	}
}

func TestApplyLayoutRejects(t *testing.T) {
	cases := map[string]Layout{
		"blank group":   {Groups: []LayoutGroup{{Name: "  ", Services: []string{"plex.lan"}}}},
		"dup group":     {Groups: []LayoutGroup{{Name: "A"}, {Name: " A"}}},
		"empty host":    {Groups: []LayoutGroup{{Name: "A", Services: []string{" "}}}},
		"dup host":      {Groups: []LayoutGroup{{Name: "A", Services: []string{"plex.lan"}}}, Hidden: []string{"plex.lan"}},
		"unknown host":  {Groups: []LayoutGroup{{Name: "A", Services: []string{"evil.example"}}}},
		"blank rename":  {Renames: []Rename{{From: "Media", To: ""}}},
		"double rename": {Renames: []Rename{{From: "Media", To: "X"}, {From: "Media", To: "Y"}}},
	}
	for name, l := range cases {
		cfg := layoutCfg()
		before := cfg.Clone()
		err := ApplyLayout(&cfg, l, knownIn(&cfg), nil, nil)
		if !errors.Is(err, ErrInvalidLayout) {
			t.Errorf("%s: want ErrInvalidLayout, got %v", name, err)
		}
		if !reflect.DeepEqual(cfg, before) {
			t.Errorf("%s: config changed on rejected layout", name)
		}
	}
}

func TestApplyLayoutHideUnconfiguredWhenNotShown(t *testing.T) {
	cfg := layoutCfg()
	cfg.Defaults.ShowUnconfigured = false
	if err := ApplyLayout(&cfg, Layout{Hidden: []string{"new.lan"}}, knownIn(&cfg), nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Services["new.lan"]; ok {
		t.Error("should not add an entry for a host that is already off the dashboard")
	}
}

func TestApplyLayoutIcons(t *testing.T) {
	ok := func(ref string) bool { return ref == "/icons/plex-0123456789ab.png" }
	cfg := layoutCfg()
	cfg.Services["jelly.lan"] = config.Service{Name: "Jellyfin", Group: "Media", Icon: "/icons/old-0123456789ab.png"}
	l := Layout{Icons: map[string]string{
		"Plex.lan":  "/icons/plex-0123456789ab.png",
		"jelly.lan": "", // remove
		"new.lan":   "", // no entry: nothing to remove, no entry created
	}}
	if err := ApplyLayout(&cfg, l, knownIn(&cfg), ok, nil); err != nil {
		t.Fatal(err)
	}
	if cfg.Services["plex.lan"].Icon != "/icons/plex-0123456789ab.png" || cfg.Services["plex.lan"].Name != "Plex" {
		t.Errorf("plex %+v", cfg.Services["plex.lan"])
	}
	if cfg.Services["jelly.lan"].Icon != "" {
		t.Errorf("jelly icon not removed")
	}
	if _, made := cfg.Services["new.lan"]; made {
		t.Error("entry created just to clear an icon")
	}

	for name, icons := range map[string]map[string]string{
		"not uploaded": {"plex.lan": "/icons/plex.png"},
		"external url": {"plex.lan": "https://evil.example/x.png"},
		"unknown host": {"evil.example": "/icons/plex-0123456789ab.png"},
		"blank host":   {" ": ""},
	} {
		cfg := layoutCfg()
		before := cfg.Clone()
		if err := ApplyLayout(&cfg, Layout{Icons: icons}, knownIn(&cfg), ok, nil); !errors.Is(err, ErrInvalidLayout) {
			t.Errorf("%s: got %v", name, err)
		}
		if !reflect.DeepEqual(cfg, before) {
			t.Errorf("%s: config changed", name)
		}
	}
	// Without an icon store, only removing is allowed.
	cfg = layoutCfg()
	if err := ApplyLayout(&cfg, Layout{Icons: map[string]string{"plex.lan": "/icons/plex-0123456789ab.png"}}, knownIn(&cfg), nil, nil); err == nil {
		t.Error("expected rejection without icon store")
	}
}

func TestApplyLayoutNames(t *testing.T) {
	cfg := layoutCfg()
	l := Layout{Names: map[string]string{
		"plex.lan":  "  Plex Media  ",
		"jelly.lan": "", // back to the hostname
		"new.lan":   "Brand New",
	}}
	if err := ApplyLayout(&cfg, l, knownIn(&cfg), nil, nil); err != nil {
		t.Fatal(err)
	}
	if cfg.Services["plex.lan"].Name != "Plex Media" || cfg.Services["plex.lan"].Group != "Media" {
		t.Errorf("plex %+v", cfg.Services["plex.lan"])
	}
	if cfg.Services["jelly.lan"].Name != "" {
		t.Errorf("jelly name not reset")
	}
	d := Build(cfg, layoutHosts, nil)
	names := map[string]string{}
	for _, g := range d.Groups {
		for _, it := range g.Services {
			names[it.Host] = it.Name
		}
	}
	if names["jelly.lan"] != "Jelly" || names["new.lan"] != "Brand New" {
		t.Errorf("names %v", names)
	}
	for name, names := range map[string]map[string]string{
		"too long":     {"plex.lan": strings.Repeat("x", 101)},
		"control char": {"plex.lan": "a\x00b"},
		"unknown host": {"evil.example": "x"},
	} {
		cfg := layoutCfg()
		before := cfg.Clone()
		if err := ApplyLayout(&cfg, Layout{Names: names}, knownIn(&cfg), nil, nil); !errors.Is(err, ErrInvalidLayout) {
			t.Errorf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(cfg, before) {
			t.Errorf("%s: config changed", name)
		}
	}
}

func TestApplyLayoutCardAnimations(t *testing.T) {
	cfg := layoutCfg()
	exists := func(ref string) bool { return ref == "movie-watcher.riv" || ref == "custom:mine.riv" }
	l := Layout{Rive: map[string]CardRive{
		"jelly.lan": {Asset: "movie-watcher.riv"},                    // follows the theme
		"ha.lan":    {Asset: " custom:mine.riv ", Trigger: "always"}, // the older name of loop
		"new.lan":   {Asset: ""},                                     // removing from a card without one adds nothing
	}}
	if err := ApplyLayout(&cfg, l, knownIn(&cfg), nil, exists); err != nil {
		t.Fatal(err)
	}
	if s := cfg.Services["jelly.lan"]; s.RiveAsset != "movie-watcher.riv" || s.RiveLoop != "" || s.RiveDisabled {
		t.Errorf("jelly: %+v", s)
	}
	if s := cfg.Services["ha.lan"]; s.RiveAsset != "custom:mine.riv" || s.RiveLoop != "always" {
		t.Errorf("ha: %+v", s)
	}
	if _, ok := cfg.Services["new.lan"]; ok {
		t.Error("entry added just to remove an animation")
	}
	// The dashboard carries it.
	d := Build(cfg, layoutHosts, nil)
	found := false
	for _, g := range d.Groups {
		for _, it := range g.Services {
			if it.Host == "jelly.lan" {
				found = it.RiveAsset == "movie-watcher.riv" && it.RiveLoop == "" && it.RiveEnabled
			}
		}
	}
	if !found {
		t.Error("card animation missing from the dashboard")
	}
	// Removing clears both fields.
	if err := ApplyLayout(&cfg, Layout{Rive: map[string]CardRive{"jelly.lan": {}}}, knownIn(&cfg), nil, exists); err != nil {
		t.Fatal(err)
	}
	if s := cfg.Services["jelly.lan"]; s.RiveAsset != "" || s.RiveLoop != "" || s.RiveState != "" {
		t.Errorf("removed: %+v", s)
	}

	for name, bad := range map[string]map[string]CardRive{
		"missing file":  {"jelly.lan": {Asset: "nope.riv"}},
		"path":          {"jelly.lan": {Asset: "../../etc/passwd"}},
		"not .riv":      {"jelly.lan": {Asset: "custom:x.png"}},
		"trigger":       {"jelly.lan": {Asset: "movie-watcher.riv", Trigger: "click"}},
		"loop":          {"jelly.lan": {Asset: "movie-watcher.riv", Loop: "disabled"}},
		"state":         {"jelly.lan": {Asset: "movie-watcher.riv", State: "../x"}},
		"unknown host":  {"ghost.lan": {Asset: "movie-watcher.riv"}},
		"empty host":    {" ": {Asset: "movie-watcher.riv"}},
		"no checker ok": nil,
	} {
		if bad == nil {
			if err := ApplyLayout(&cfg, Layout{Rive: map[string]CardRive{"jelly.lan": {Asset: "movie-watcher.riv"}}}, knownIn(&cfg), nil, nil); !errors.Is(err, ErrInvalidLayout) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err := ApplyLayout(&cfg, Layout{Rive: bad}, knownIn(&cfg), nil, exists); !errors.Is(err, ErrInvalidLayout) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
