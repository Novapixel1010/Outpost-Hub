package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenWritesDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.toml")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := s.Get()
	if cfg.Title != "Home Portal" || !cfg.Defaults.ShowUnconfigured || cfg.Defaults.DefaultGroup != "Services" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("default file not written: %v", err)
	}
}

func TestParseSchema(t *testing.T) {
	cfg, err := Parse([]byte(`
title = "Home Portal"
caddy_admin_url = "http://localhost:2019"

[defaults]
default_group = "Services"
show_unconfigured = false

[services."Plex.Home.Arpa"]
name = "Plex"
group = "Media"
icon = "plex"
description = "Movies & TV Shows"
hidden = false
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Defaults.ShowUnconfigured {
		t.Error("show_unconfigured should be false")
	}
	if cfg.Defaults.RefreshSeconds != 30 {
		t.Errorf("omitted refresh_seconds should keep default, got %d", cfg.Defaults.RefreshSeconds)
	}
	p, ok := cfg.Services["plex.home.arpa"]
	if !ok || p.Name != "Plex" || p.Group != "Media" || p.Icon != "plex" {
		t.Errorf("host keys should be normalized: %+v", cfg.Services)
	}
}

func TestParseErrors(t *testing.T) {
	for name, in := range map[string]string{
		"unknown key": "titel = \"x\"",
		"bad syntax":  "title = ",
		"bad url":     "caddy_admin_url = \"localhost:2019\"",
		"bad svc url": "[services.a]\nurl = \"nope\"",
	} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSaveRoundTripAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := s.Get()
	cfg.Title = "Family"
	cfg.Services["nas.lan"] = Service{Name: "NAS", Hidden: true}
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	if got.Title != "Family" || !got.Services["nas.lan"].Hidden {
		t.Fatalf("round trip lost data: %+v", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}

	// External edit is picked up; a broken edit keeps the old config.
	future := time.Now().Add(time.Minute)
	if err := os.WriteFile(path, []byte(`title = "Edited"`), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, future, future)
	if changed, err := s.ReloadIfChanged(); !changed || err != nil {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if s.Get().Title != "Edited" {
		t.Fatal("reload did not apply")
	}
	if err := os.WriteFile(path, []byte(`title = `), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, future.Add(time.Minute), future.Add(time.Minute))
	if _, err := s.ReloadIfChanged(); err == nil {
		t.Fatal("expected parse error")
	}
	if s.Get().Title != "Edited" {
		t.Fatal("bad reload should keep previous config")
	}
}

func TestGetReturnsCopy(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "c.toml"))
	if err != nil {
		t.Fatal(err)
	}
	c := s.Get()
	c.Services["x"] = Service{Name: "x"}
	if _, ok := s.Get().Services["x"]; ok {
		t.Fatal("Get leaked internal map")
	}
}
