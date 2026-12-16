package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	raw     []byte // file contents cfg was parsed from
	version string // hash of raw
	modTime time.Time
	size    int64
}

// ErrConflict means the file changed since the caller read it.
var ErrConflict = errors.New("config.toml changed since it was loaded")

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

// Snapshot returns a copy of the configuration and its version token.
func (s *Store) Snapshot() (Config, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Clone(), s.version
}

// Version identifies the file contents the current config came from.
func (s *Store) Version() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version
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
	s.cfg, s.raw, s.version, s.modTime, s.size = cfg, data, hashOf(data), fi.ModTime(), fi.Size()
	s.mu.Unlock()
	return nil
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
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
	return s.Update("", func(c *Config) error {
		*c = cfg.Clone()
		return nil
	})
}

// Update changes the configuration under the write lock: fn edits a copy,
// which is validated, written to disk atomically and only then made
// current. If writing fails, nothing changes in memory or on disk.
//
// If expectVersion is not empty and the file has changed since that
// version was handed out, Update returns ErrConflict without calling fn,
// so an editor never overwrites changes made by hand.
//
// The previous file is kept as <config>.bak, since rewriting loses
// comments.
func (s *Store) Update(expectVersion string, fn func(*Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Catch hand edits the background watcher hasn't loaded yet.
	if data, err := os.ReadFile(s.path); err == nil && hashOf(data) != s.version {
		if expectVersion != "" {
			return ErrConflict
		}
	}
	if expectVersion != "" && expectVersion != s.version {
		return ErrConflict
	}

	next := s.cfg.Clone()
	if err := fn(&next); err != nil {
		return err
	}
	next.normalize()
	if err := next.Validate(); err != nil {
		return err
	}
	body, err := Marshal(next)
	if err != nil {
		return err
	}
	data := append([]byte(savedHeader), body...)
	// Round-trip so what's in memory is exactly what a reload would give.
	parsed, err := Parse(data)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}

	if len(s.raw) > 0 && !bytes.Equal(s.raw, data) {
		if err := WriteFileAtomic(s.path+".bak", s.raw, 0o644); err != nil {
			return fmt.Errorf("back up %s: %w", filepath.Base(s.path), err)
		}
	}
	if err := WriteFileAtomic(s.path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(s.path), err)
	}
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.cfg, s.raw, s.version, s.modTime, s.size = parsed, data, hashOf(data), fi.ModTime(), fi.Size()
	return nil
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

const savedHeader = `# Outpost Hub configuration.
# This file was last written by Outpost Hub's Edit mode, which rewrites the
# whole file (comments are not kept; the previous version is in
# config.toml.bak). Hand edits are fine and are picked up automatically.

`

const defaultFile = `# Outpost Hub configuration.
# Changes are picked up automatically; no restart needed.
#
# The dashboard itself (title, groups, card names, order, icons, hidden
# cards) is kept in dashboard.db next to this file and edited in the
# browser. The title, [defaults] display settings and [services] below are
# imported into it once, when dashboard.db is first created; after that,
# only [services] entries for hosts the dashboard doesn't know yet are
# added from here.

title = "Home Portal"

# Caddy admin API used to discover proxied hosts: http://host:port or
# unix:///path/to/admin.sock. Used when the dashboard database is created
# and whenever you change it here; the Admin panel can change it too.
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
# # Optional Rive card animation, usually picked in Edit mode (✨). Plays
# # only while Rive is enabled (Admin panel → Theme). A built-in file, or
# # "custom:<file>.riv" for one uploaded to the data folder's rive/ folder:
# rive_asset = "movie-watcher.riv"
# # How it plays: leave out to follow Admin panel → Theme → Card animation
# # playback, or visible (while on screen), hover, focus or always:
# rive_loop = "visible"
# # rive_disabled = true   # keep the settings but don't play it
# # rive_state = "card"    # the state machine to play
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
