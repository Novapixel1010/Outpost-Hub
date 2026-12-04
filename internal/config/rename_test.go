package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRenameGroup(t *testing.T) {
	c := Default()
	c.Defaults.GroupOrder = []string{"Media", "Home", "Kids"}
	c.Services = map[string]Service{
		"plex": {Group: "Media"},
		"ha":   {Group: "Home"},
		"none": {},
	}
	if err := c.RenameGroup(" Media ", "  Movies "); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Movies", "Home", "Kids"}; !reflect.DeepEqual(c.Defaults.GroupOrder, want) {
		t.Fatalf("order %v", c.Defaults.GroupOrder)
	}
	if c.Services["plex"].Group != "Movies" || c.Services["ha"].Group != "Home" || c.Services["none"].Group != "" {
		t.Fatalf("services %+v", c.Services)
	}

	// Renaming onto an existing name merges and dedupes, keeping the first slot.
	if err := c.RenameGroup("Kids", "Movies"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Movies", "Home"}; !reflect.DeepEqual(c.Defaults.GroupOrder, want) {
		t.Fatalf("dedupe: %v", c.Defaults.GroupOrder)
	}

	// The default group carries services without an explicit group.
	if err := c.RenameGroup("Services", "Apps"); err != nil {
		t.Fatal(err)
	}
	if c.Defaults.DefaultGroup != "Apps" {
		t.Fatalf("default group %q", c.Defaults.DefaultGroup)
	}

	for _, bad := range [][2]string{{"", "x"}, {"Home", "   "}, {"Home", strings.Repeat("x", 65)}, {"Home", "a\nb"}} {
		if err := c.RenameGroup(bad[0], bad[1]); err == nil {
			t.Errorf("rename %q -> %q should fail", bad[0], bad[1])
		}
	}
}

func TestRenameGroupsSwap(t *testing.T) {
	c := Default()
	c.Defaults.GroupOrder = []string{"A", "B"}
	c.Services = map[string]Service{"a": {Group: "A"}, "b": {Group: "B"}}
	if err := c.RenameGroups(map[string]string{"A": "B", "B": "A"}); err != nil {
		t.Fatal(err)
	}
	if c.Services["a"].Group != "B" || c.Services["b"].Group != "A" {
		t.Fatalf("swap merged groups: %+v", c.Services)
	}
	if want := []string{"B", "A"}; !reflect.DeepEqual(c.Defaults.GroupOrder, want) {
		t.Fatalf("order %v", c.Defaults.GroupOrder)
	}
}

func TestUpdateVersionsAndBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(path)
	v1 := s.Version()

	if err := s.Update(v1, func(c *Config) error { c.Title = "One"; return nil }); err != nil {
		t.Fatal(err)
	}
	if bak, _ := os.ReadFile(path + ".bak"); string(bak) != string(original) {
		t.Fatal("backup should hold the previous file")
	}
	if s.Version() == v1 {
		t.Fatal("version should change after a write")
	}
	// A stale version is refused and nothing is written.
	if err := s.Update(v1, func(c *Config) error { c.Title = "Stale"; return nil }); !errors.Is(err, ErrConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
	// A hand edit not yet picked up by the watcher also conflicts.
	v2 := s.Version()
	if err := os.WriteFile(path, []byte(`title = "Hand edit"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(v2, func(c *Config) error { c.Title = "Clobber"; return nil }); !errors.Is(err, ErrConflict) {
		t.Fatalf("want conflict on hand edit, got %v", err)
	}
	if err := s.Reload(); err != nil || s.Get().Title != "Hand edit" {
		t.Fatalf("hand edit lost: %v %q", err, s.Get().Title)
	}

	// An error from fn, or an invalid result, changes nothing.
	before, _ := os.ReadFile(path)
	if err := s.Update("", func(c *Config) error { return errors.New("nope") }); err == nil {
		t.Fatal("expected fn error")
	}
	if err := s.Update("", func(c *Config) error { c.CaddyAdminURL = "bad"; return nil }); err == nil {
		t.Fatal("expected validation error")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) || s.Get().Title != "Hand edit" {
		t.Fatal("failed update modified state")
	}
}

func TestUpdateKeepsEmptyIconBase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[defaults]\nicon_base_url = \"\"\nrefresh_seconds = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update("", func(c *Config) error { c.Title = "x"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	d := s.Get().Defaults
	if d.IconBaseURL != "" || d.RefreshSeconds != 0 {
		t.Fatalf("explicit empty values were lost on save: %+v", d)
	}
}

func TestUpdateWriteFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o555)
	defer os.Chmod(dir, 0o755)
	if err := s.Update("", func(c *Config) error { c.Title = "x"; return nil }); err == nil {
		t.Fatal("expected write error")
	}
	if s.Get().Title == "x" {
		t.Fatal("memory changed although the write failed")
	}
}

func TestUpdateBackupFailureChangesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// A directory where the backup should go makes the rename fail, even as root.
	if err := os.Mkdir(path+".bak", 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(path+".bak", "x"), nil, 0o644)
	before, _ := os.ReadFile(path)
	v := s.Version()
	if err := s.Update(v, func(c *Config) error { c.Title = "x"; return nil }); err == nil {
		t.Fatal("expected error")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) || s.Get().Title == "x" || s.Version() != v {
		t.Fatal("state changed although saving failed")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}
