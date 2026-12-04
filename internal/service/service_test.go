package service

import (
	"errors"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

func TestBuild(t *testing.T) {
	cfg := config.Default()
	cfg.Defaults.GroupOrder = []string{"Media"}
	cfg.Services = map[string]config.Service{
		"plex.home.arpa":   {Name: "Plex", Group: "Media", Icon: "plex", Description: "Movies & TV Shows"},
		"jellyfin.lan":     {Name: "Jellyfin", Group: "Media", Order: -1},
		"secret.home.arpa": {Hidden: true},
		"router":           {Name: "Router", URL: "http://192.168.1.1", Group: "Network"},
		"notdiscovered":    {Name: "No URL"},
	}
	hosts := []caddy.Host{
		{Name: "plex.home.arpa", URL: "https://plex.home.arpa"},
		{Name: "jellyfin.lan", URL: "https://jellyfin.lan"},
		{Name: "secret.home.arpa", URL: "https://secret.home.arpa"},
		{Name: "home-assistant.lan", URL: "https://home-assistant.lan"},
	}
	d := Build(cfg, hosts, nil)

	if d.Total != 4 {
		t.Fatalf("total=%d groups=%+v", d.Total, d.Groups)
	}
	gotGroups := []string{}
	for _, g := range d.Groups {
		gotGroups = append(gotGroups, g.Name)
	}
	if want := []string{"Media", "Network", "Services"}; !equal(gotGroups, want) {
		t.Fatalf("groups %v want %v", gotGroups, want)
	}
	media := d.Groups[0].Services
	if media[0].Name != "Jellyfin" || media[1].Name != "Plex" {
		t.Errorf("order within group: %+v", media)
	}
	if media[1].Description != "Movies & TV Shows" || media[1].Icon != "plex" {
		t.Errorf("overrides not applied: %+v", media[1])
	}
	net := d.Groups[1].Services[0]
	if net.URL != "http://192.168.1.1" || net.Discovered {
		t.Errorf("config-only service: %+v", net)
	}
	if got := d.Groups[2].Services[0].Name; got != "Home Assistant" {
		t.Errorf("pretty name: %q", got)
	}
}

func TestBuildHidesUnconfigured(t *testing.T) {
	cfg := config.Default()
	cfg.Defaults.ShowUnconfigured = false
	cfg.Services = map[string]config.Service{"a.lan": {}}
	d := Build(cfg, []caddy.Host{{Name: "a.lan"}, {Name: "b.lan"}}, errors.New("down"))
	if d.Total != 1 || d.Groups[0].Services[0].Host != "a.lan" {
		t.Fatalf("%+v", d)
	}
	if d.Warning != "down" {
		t.Errorf("warning %q", d.Warning)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
