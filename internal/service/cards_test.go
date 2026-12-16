package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

var errConflict = errors.New("conflict")

// memStore is an in-memory ConfigStore.
type memStore struct {
	mu  sync.Mutex
	cfg config.Config
	rev int
}

func (m *memStore) Get() config.Config { c, _ := m.Snapshot(); return c }
func (m *memStore) Snapshot() (config.Config, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Clone(), fmt.Sprint(m.rev)
}
func (m *memStore) Update(_ context.Context, v string, fn func(*config.Config) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v != "" && v != fmt.Sprint(m.rev) {
		return errConflict
	}
	next := m.cfg.Clone()
	if err := fn(&next); err != nil {
		return err
	}
	if err := next.Validate(); err != nil {
		return err
	}
	m.cfg = next
	m.rev++
	return nil
}

type uploaded map[string]bool

func (u uploaded) Exists(ref string) bool { return u[ref] }

func cardAgg() (*Aggregator, *memStore) {
	st := &memStore{cfg: layoutCfg()}
	return &Aggregator{Store: st, Discoverer: fakeDiscoverer(layoutHosts), Icons: uploaded{"/icons/blog-0123456789ab.png": true}}, st
}

type fakeDiscoverer []caddy.Host

func (f fakeDiscoverer) Hosts(context.Context) ([]caddy.Host, error) { return f, nil }

func groupKeys(d Dashboard) map[string][]string {
	out := map[string][]string{}
	for _, g := range d.Groups {
		for _, it := range g.Services {
			out[g.Name] = append(out[g.Name], it.Host)
		}
	}
	return out
}

func TestCleanCard(t *testing.T) {
	ok := func(ref string) bool { return ref == "/icons/blog-0123456789ab.png" }
	c, err := CleanCard(CardInput{Title: "  My Blog ", URL: " https://blog.example.com/x?y=1 ", Group: " Reading ", Icon: "Plex", Description: " hi "}, ok)
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "My Blog" || c.URL != "https://blog.example.com/x?y=1" || c.Group != "Reading" || c.Icon != "plex" || c.Description != "hi" {
		t.Fatalf("%+v", c)
	}
	for _, bad := range []CardInput{
		{Title: "  ", URL: "https://x.example"},
		{Title: "X", URL: ""},
		{Title: "X", URL: "javascript:alert(1)"},
		{Title: "X", URL: "JavaScript:alert(1)"},
		{Title: "X", URL: "data:text/html,<script>alert(1)</script>"},
		{Title: "X", URL: "ftp://x.example"},
		{Title: "X", URL: "//x.example"},
		{Title: "X", URL: "https://"},
		{Title: "X", URL: "https://user:pw@x.example"},
		{Title: "X", URL: "https://x.example/a b"},
		{Title: "X", URL: "https://x.example", Icon: "/icons/missing-0123456789ab.png"},
		{Title: "X", URL: "https://x.example", Icon: "<svg>"},
		{Title: strings.Repeat("x", 101), URL: "https://x.example"},
		{Title: "X", URL: "https://x.example", Description: strings.Repeat("x", 301)},
	} {
		if _, err := CleanCard(bad, ok); !errors.Is(err, ErrInvalidCard) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestCustomCardsCRUDAndMerge(t *testing.T) {
	ctx := context.Background()
	a, st := cardAgg()
	before := st.Get().Services

	_, v := st.Snapshot()
	id, err := a.CreateCard(ctx, CardInput{Title: "My Blog", URL: "https://blog.example.com", Group: "Media", Version: v})
	if err != nil || id != "my-blog" {
		t.Fatalf("create: %q %v", id, err)
	}
	// A second card with the same title gets its own id.
	id2, err := a.CreateCard(ctx, CardInput{Title: "My Blog", URL: "https://other.example", Group: "Reading"})
	if err != nil || id2 != "my-blog-2" {
		t.Fatalf("create 2: %q %v", id2, err)
	}
	// A stale version is refused.
	if _, err := a.CreateCard(ctx, CardInput{Title: "Z", URL: "https://z.example", Version: v}); !errors.Is(err, errConflict) {
		t.Fatalf("stale create: %v", err)
	}
	if !reflect.DeepEqual(st.Get().Services, before) {
		t.Fatal("services changed by adding cards")
	}

	d := a.Dashboard(ctx)
	g := groupKeys(d)
	// Last in Media; Reading is a new group after the listed ones.
	if got := g["Media"]; got[len(got)-1] != "custom/my-blog" {
		t.Fatalf("media %v", got)
	}
	if names := groupNames(d); !reflect.DeepEqual(names, []string{"Media", "Home", "Reading", "Services"}) {
		t.Fatalf("groups %v", names)
	}
	for _, grp := range d.Groups {
		for _, it := range grp.Services {
			if it.Host == "custom/my-blog" && (!it.Custom || it.Domain != "blog.example.com" || it.URL != "https://blog.example.com" || it.Name != "My Blog") {
				t.Fatalf("item %+v", it)
			}
		}
	}

	// Edit: hide it; it leaves the dashboard and shows in the editor's hidden list.
	if err := a.UpdateCard(ctx, "my-blog-2", CardInput{Title: "Other", URL: "https://other.example", Group: "Reading", Hidden: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok := groupKeys(a.Dashboard(ctx))["Reading"]; ok {
		t.Fatal("hidden card still shown")
	}
	ed := a.Editor(ctx)
	found := false
	for _, it := range ed.Hidden {
		found = found || (it.Host == "custom/my-blog-2" && it.Hidden && it.Name == "Other")
	}
	if !found {
		t.Fatalf("hidden card not in editor: %+v", ed.Hidden)
	}
	if err := a.UpdateCard(ctx, "nope", CardInput{Title: "X", URL: "https://x.example"}); !errors.Is(err, ErrCardNotFound) {
		t.Fatalf("missing: %v", err)
	}

	// Layout: move the blog to Home first, rename it, unhide the other into Media.
	_, v = st.Snapshot()
	err = a.SaveLayout(ctx, Layout{
		Version: v,
		Groups: []LayoutGroup{
			{Name: "Home", Services: []string{"custom/my-blog", "ha.lan"}},
			{Name: "Media", Services: []string{"plex.lan", "custom/my-blog-2", "jelly.lan"}},
		},
		Hidden: []string{"secret.lan"},
		Names:  map[string]string{"custom/my-blog": "Blog"},
		Icons:  map[string]string{"custom/my-blog": "/icons/blog-0123456789ab.png"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cards := st.Get().CustomCards
	if c := cards["my-blog"]; c.Group != "Home" || c.Order != 10 || c.Title != "Blog" || c.Icon != "/icons/blog-0123456789ab.png" {
		t.Fatalf("blog %+v", c)
	}
	if c := cards["my-blog-2"]; c.Group != "Media" || c.Order != 20 || c.Hidden {
		t.Fatalf("other %+v", c)
	}
	if _, ok := st.Get().Services["custom/my-blog"]; ok {
		t.Fatal("a custom card leaked into services")
	}
	g = groupKeys(a.Dashboard(ctx))
	if !reflect.DeepEqual(g["Home"], []string{"custom/my-blog", "ha.lan"}) || !reflect.DeepEqual(g["Media"], []string{"plex.lan", "custom/my-blog-2", "jelly.lan"}) {
		t.Fatalf("after layout %v", g)
	}

	// Layout requests can't blank a custom title, animate it, or name unknown cards.
	for _, l := range []Layout{
		{Names: map[string]string{"custom/my-blog": " "}},
		{Rive: map[string]CardRive{"custom/my-blog": {Asset: "movie-watcher.riv"}}},
		{Hidden: []string{"custom/ghost"}},
		{Icons: map[string]string{"custom/my-blog": "/icons/missing-0123456789ab.png"}},
	} {
		if err := a.SaveLayout(ctx, l); !errors.Is(err, ErrInvalidLayout) {
			t.Errorf("%+v: %v", l, err)
		}
	}

	// Renaming a group carries its custom cards along.
	err = a.SaveLayout(ctx, Layout{
		Renames: []Rename{{From: "Home", To: "House"}},
		Groups: []LayoutGroup{
			{Name: "House", Services: []string{"custom/my-blog", "ha.lan"}},
			{Name: "Media", Services: []string{"plex.lan", "custom/my-blog-2", "jelly.lan"}},
		},
	})
	if err != nil || st.Get().CustomCards["my-blog"].Group != "House" {
		t.Fatalf("rename: %v %+v", err, st.Get().CustomCards["my-blog"])
	}

	// Delete.
	before = st.Get().Services
	if err := a.DeleteCard(ctx, "my-blog", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteCard(ctx, "my-blog", ""); !errors.Is(err, ErrCardNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if _, ok := st.Get().CustomCards["my-blog"]; ok {
		t.Fatal("not deleted")
	}
	if !reflect.DeepEqual(st.Get().Services, before) {
		t.Fatal("services changed by deleting a card")
	}
}

func TestCustomCardSortFallback(t *testing.T) {
	cfg := config.Default()
	cfg.CustomCards = map[string]config.CustomCard{
		"b": {Title: "beta", URL: "https://b.example", Group: "Links"},
		"a": {Title: "Alpha", URL: "https://a.example", Group: "Links"},
		"z": {Title: "Zed", URL: "https://z.example", Group: "Links", Order: -1},
	}
	cfg.Services = map[string]config.Service{"m.lan": {Name: "Middle", Group: "Links", URL: "https://m.example"}}
	d := Build(cfg, nil, nil)
	if got := groupKeys(d)["Links"]; !reflect.DeepEqual(got, []string{"custom/z", "custom/a", "custom/b", "m.lan"}) {
		t.Fatalf("%v", got)
	}
}

func groupNames(d Dashboard) []string {
	var out []string
	for _, g := range d.Groups {
		out = append(out, g.Name)
	}
	return out
}

func TestCustomCardAnimation(t *testing.T) {
	ctx := context.Background()
	a, st := cardAgg()
	a.RiveOK = func(ref string) bool { return ref == "movie-watcher.riv" }
	id, err := a.CreateCard(ctx, CardInput{Title: "Blog", URL: "https://blog.example", Group: "Media"})
	if err != nil {
		t.Fatal(err)
	}
	off := false
	err = a.SaveLayout(ctx, Layout{Rive: map[string]CardRive{
		"custom/" + id: {Asset: "movie-watcher.riv", Loop: "always", State: "Main"},
		"plex.lan":     {Asset: "movie-watcher.riv", Enabled: &off},
	}})
	if err != nil {
		t.Fatal(err)
	}
	c := st.Get().CustomCards[id]
	if c.RiveAsset != "movie-watcher.riv" || c.RiveLoop != "always" || c.RiveState != "Main" || c.RiveDisabled {
		t.Fatalf("custom card %+v", c)
	}
	if p := st.Get().Services["plex.lan"]; !p.RiveDisabled || p.RiveAsset != "movie-watcher.riv" {
		t.Fatalf("plex %+v", p)
	}
	// The dashboard item carries it, like a service's.
	for _, g := range a.Dashboard(ctx).Groups {
		for _, it := range g.Services {
			if it.Host == "custom/"+id && (it.RiveAsset != "movie-watcher.riv" || it.RiveLoop != "always" || !it.RiveEnabled || it.RiveState != "Main") {
				t.Fatalf("item %+v", it)
			}
			if it.Host == "plex.lan" && it.RiveEnabled {
				t.Fatal("plex should be off")
			}
		}
	}
	// Editing the card's details keeps its animation.
	if err := a.UpdateCard(ctx, id, CardInput{Title: "My Blog", URL: "https://blog.example"}); err != nil {
		t.Fatal(err)
	}
	if c := st.Get().CustomCards[id]; c.Title != "My Blog" || c.RiveAsset != "movie-watcher.riv" || c.RiveLoop != "always" {
		t.Fatalf("after edit %+v", c)
	}
	// Removing the animation clears everything.
	if err := a.SaveLayout(ctx, Layout{Rive: map[string]CardRive{"custom/" + id: {Asset: "", Loop: "always"}}}); err != nil {
		t.Fatal(err)
	}
	if c := st.Get().CustomCards[id]; c.RiveAsset != "" || c.RiveLoop != "" || c.RiveState != "" {
		t.Fatalf("after removing %+v", c)
	}
}
