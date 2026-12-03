package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// Store holds the current configuration and the file it came from.
// All methods are safe for concurrent use.
type Store struct {
	path string

	mu      sync.RWMutex
	cfg     Config
	modTime time.Time
	size    int64
}

// Open loads the config at path, writing a commented default file first
// if none exists.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create config dir: %w", err)
		}
		if err := WriteFileAtomic(path, []byte(defaultFile), 0o644); err != nil {
			return nil, fmt.Errorf("write default config: %w", err)
		}
	} else if err != nil {
		return nil, err
	}
	if err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// Path returns the backing file path.
func (s *Store) Path() string { return s.path }

// Get returns a copy of the current configuration.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Clone()
}

// Reload re-reads the file unconditionally. On error the previous
// configuration is kept.
func (s *Store) Reload() error {
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	cfg, err := Parse(data)
	if err != nil {
		return fmt.Errorf("%s: %w", s.path, err)
	}
	s.mu.Lock()
	s.cfg, s.modTime, s.size = cfg, fi.ModTime(), fi.Size()
	s.mu.Unlock()
	return nil
}

// ReloadIfChanged reloads when the file's mtime or size changed. It
// reports whether a reload happened.
func (s *Store) ReloadIfChanged() (bool, error) {
	fi, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}
	s.mu.RLock()
	same := fi.ModTime().Equal(s.modTime) && fi.Size() == s.size
	s.mu.RUnlock()
	if same {
		return false, nil
	}
	return true, s.Reload()
}

// Save validates cfg, writes it atomically and makes it current.
func (s *Store) Save(cfg Config) error {
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	data, err := Marshal(cfg)
	if err != nil {
		return err
	}
	if err := WriteFileAtomic(s.path, data, 0o644); err != nil {
		return err
	}
	return s.Reload()
}

// Parse decodes TOML on top of Default(), rejecting unknown keys so typos
// surface instead of being silently ignored.
func Parse(data []byte) (Config, error) {
	cfg := Default()
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		var sm *toml.StrictMissingError
		if errors.As(err, &sm) {
			return Config{}, fmt.Errorf("unknown config keys:\n%s", sm.String())
		}
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			return Config{}, fmt.Errorf("line %d, column %d: %s", row, col, de.Error())
		}
		return Config{}, err
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Marshal encodes cfg as TOML.
func Marshal(cfg Config) ([]byte, error) {
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.SetIndentTables(true)
	if err := enc.Encode(cfg); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteFileAtomic writes data to a temp file in the target directory,
// fsyncs it and renames it over path, so readers never see a partial file.
func WriteFileAtomic(path string, data []byte, perm fs.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		return err
	}
	// Persist the rename itself; best effort on platforms without dir fsync.
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

const defaultFile = `# Outpost Hub configuration.
# Changes are picked up automatically; no restart needed.

title = "Home Portal"

# Caddy admin API used to discover proxied hosts.
caddy_admin_url = "http://localhost:2019"

[defaults]
# Group for services that don't name one.
default_group = "Services"
# Show hosts Caddy knows about even when they have no [services] entry.
show_unconfigured = true
# Groups shown first, in this order. Others follow alphabetically.
# group_order = ["Media", "Home", "Services"]
# Named icons not bundled with Outpost Hub are loaded from here as <name>.svg.
# Set to "" to never contact an external server for icons.
icon_base_url = "https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons/svg"
# Seconds to cache the host list discovered from Caddy.
refresh_seconds = 30

# Per-host overrides, keyed by the hostname Caddy serves.
#
# [services."plex.home.arpa"]
# name = "Plex"
# group = "Media"
# icon = "plex"
# description = "Movies & TV Shows"
#
# Hide a host from the dashboard:
# [services."caddy-internal.home.arpa"]
# hidden = true
#
# Add a link Caddy doesn't proxy:
# [services."router"]
# name = "Router"
# url = "http://192.168.1.1"
# icon = "router"
`
