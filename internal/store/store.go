// Package store keeps the dashboard's state (title, group order, and each
// service's name, group, position, icon and visibility) in a single SQLite
// file, dashboard.db, next to config.toml.
//
// It uses modernc.org/sqlite, a pure-Go SQLite, so the binary still builds
// with CGO_ENABLED=0. config.toml keeps the deployment settings (Caddy's
// admin URL, icon base URL, refresh interval, admin password hash); the
// first time the database is created, the dashboard parts of config.toml
// are imported into it.
//
// The whole state is small, so it is cached in memory: reads never touch
// the database, and every write goes through a transaction and only then
// updates the cache.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"github.com/novapixel1010/outpost-hub/internal/config"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// FileName is the database file name inside the data directory.
const FileName = "dashboard.db"

const (
	// applicationID marks a file as an Outpost Hub database ("OHUB"), so a
	// restore can tell it apart from any other SQLite file.
	applicationID = 0x4F485542
	// schemaVersion is stored in PRAGMA user_version. Version 2 added the
	// Caddy admin address to settings, version 3 enable_rive, version 4 the
	// themes (settings) and per-card Rive animations (services), version 5
	// the theme slug and the snow setting (base_theme, from version 4, is
	// left unused in upgraded databases), version 6 the Add-ons settings,
	// version 7 the Donetick add-on, version 8 the custom_cards table,
	// version 9 animation playback modes (settings.rive_loop and per-card
	// rive_loop, rive_enabled, rive_state, also on custom cards), version 10
	// the Time & Date add-on's calendar sync (addon_calendar_*), version 11
	// Linkding bookmark search (linkding_*), version 12 the Tabs add-on
	// (settings.tabs_enabled and default_caddy_tab, the tabs table, and
	// tab_id on services and custom cards), version 13 the /big-screen
	// wall display (the big_screen_settings table), version 14 the Home Map's
	// floor plans and pins (big_screen_floors, big_screen_map_pins).
	schemaVersion = 14
)

// ErrConflict means the dashboard changed since the caller read it.
var ErrConflict = errors.New("the dashboard was changed somewhere else since it was loaded")

// schema creates the tables. Statements are fixed strings; values always
// go through bound parameters.
var schema = []string{
	`CREATE TABLE IF NOT EXISTS settings (
		id                INTEGER PRIMARY KEY CHECK (id = 1),
		title             TEXT    NOT NULL,
		group_order       TEXT    NOT NULL DEFAULT '[]',
		default_group     TEXT    NOT NULL,
		show_unconfigured INTEGER NOT NULL DEFAULT 1,
		revision          INTEGER NOT NULL DEFAULT 0,
		caddy_admin_url   TEXT    NOT NULL DEFAULT '',
		caddy_admin_url_seed TEXT NOT NULL DEFAULT '',
		enable_rive       INTEGER NOT NULL DEFAULT 0,
		rive_theme        TEXT    NOT NULL DEFAULT 'default',
		theme             TEXT    NOT NULL DEFAULT 'default',
		snow_enabled      INTEGER,
		addon_clock_enabled INTEGER NOT NULL DEFAULT 0,
		addon_clock_format  TEXT    NOT NULL DEFAULT 'auto',
		addon_donetick_enabled INTEGER NOT NULL DEFAULT 0,
		addon_donetick_url     TEXT    NOT NULL DEFAULT '',
		addon_donetick_token   TEXT    NOT NULL DEFAULT '',
		rive_loop         TEXT    NOT NULL DEFAULT '',
		addon_calendar_sync_enabled INTEGER NOT NULL DEFAULT 0,
		addon_calendar_url          TEXT    NOT NULL DEFAULT '',
		addon_calendar_api_key      TEXT    NOT NULL DEFAULT '',
		linkding_enabled  INTEGER NOT NULL DEFAULT 0,
		linkding_url      TEXT    NOT NULL DEFAULT '',
		linkding_token    TEXT    NOT NULL DEFAULT '',
		linkding_name     TEXT    NOT NULL DEFAULT 'Linkding',
		tabs_enabled      INTEGER NOT NULL DEFAULT 0,
		default_caddy_tab TEXT    NOT NULL DEFAULT 'services'
	) STRICT`,
	`CREATE TABLE IF NOT EXISTS services (
		host        TEXT    PRIMARY KEY,
		name        TEXT    NOT NULL DEFAULT '',
		group_name  TEXT    NOT NULL DEFAULT '',
		sort_order  INTEGER NOT NULL DEFAULT 0,
		icon        TEXT    NOT NULL DEFAULT '',
		description TEXT    NOT NULL DEFAULT '',
		url         TEXT    NOT NULL DEFAULT '',
		hidden      INTEGER NOT NULL DEFAULT 0,
		rive_asset  TEXT    NOT NULL DEFAULT '',
		rive_trigger TEXT   NOT NULL DEFAULT 'hover',
		rive_loop   TEXT    NOT NULL DEFAULT '',
		rive_enabled INTEGER NOT NULL DEFAULT 1,
		rive_state  TEXT    NOT NULL DEFAULT '',
		tab_id      TEXT    NOT NULL DEFAULT ''
	) STRICT`,
	`CREATE INDEX IF NOT EXISTS services_group_order ON services (group_name, sort_order)`,
	// Link cards added in Edit mode. STRICT tables have no BOOLEAN type;
	// hidden is 0 or 1 like services.hidden.
	`CREATE TABLE IF NOT EXISTS custom_cards (
		id          TEXT    PRIMARY KEY,
		title       TEXT    NOT NULL,
		url         TEXT    NOT NULL,
		group_name  TEXT    NOT NULL DEFAULT '',
		icon        TEXT    NOT NULL DEFAULT '',
		description TEXT    NOT NULL DEFAULT '',
		sort_order  INTEGER NOT NULL DEFAULT 0,
		hidden      INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
		rive_asset  TEXT    NOT NULL DEFAULT '',
		rive_loop   TEXT    NOT NULL DEFAULT '',
		rive_enabled INTEGER NOT NULL DEFAULT 1,
		rive_state  TEXT    NOT NULL DEFAULT '',
		tab_id      TEXT    NOT NULL DEFAULT ''
	) STRICT`,
	// The Tabs add-on's tabs, in sort_order. The built-in ones
	// (is_system = 1) are seeded by initSchema and never removed.
	`CREATE TABLE IF NOT EXISTS tabs (
		id         TEXT    PRIMARY KEY,
		name       TEXT    NOT NULL,
		sort_order INTEGER NOT NULL DEFAULT 0,
		is_system  INTEGER NOT NULL DEFAULT 0 CHECK (is_system IN (0, 1))
	) STRICT`,
	// The /big-screen wall display: one row, like settings. Tokens are
	// secrets, as in settings.
	`CREATE TABLE IF NOT EXISTS big_screen_settings (
		id                    INTEGER PRIMARY KEY CHECK (id = 1),
		big_screen_enabled    INTEGER NOT NULL DEFAULT 0 CHECK (big_screen_enabled IN (0, 1)),
		title                 TEXT    NOT NULL DEFAULT '',
		donetick_url          TEXT    NOT NULL DEFAULT '',
		donetick_token        TEXT    NOT NULL DEFAULT '',
		donetick_members_json TEXT    NOT NULL DEFAULT '[]',
		voice_ws_url          TEXT    NOT NULL DEFAULT '',
		voice_webhook_token   TEXT    NOT NULL DEFAULT '',
		ai_endpoint_url       TEXT    NOT NULL DEFAULT '',
		beaconcal_url         TEXT    NOT NULL DEFAULT '',
		beaconcal_token       TEXT    NOT NULL DEFAULT '',
		immich_url            TEXT    NOT NULL DEFAULT '',
		immich_token          TEXT    NOT NULL DEFAULT '',
		immich_album          TEXT    NOT NULL DEFAULT '',
		map_mode              TEXT    NOT NULL DEFAULT '',
		map_config_json       TEXT    NOT NULL DEFAULT '',
		show_calendar         INTEGER NOT NULL DEFAULT 1,
		show_photos           INTEGER NOT NULL DEFAULT 1,
		show_map              INTEGER NOT NULL DEFAULT 1,
		show_timers           INTEGER NOT NULL DEFAULT 1,
		wall_nets             TEXT    NOT NULL DEFAULT 'private',
		newspaper_minutes     INTEGER NOT NULL DEFAULT 10,
		show_note             INTEGER NOT NULL DEFAULT 1,
		beaconcal_calendar_id TEXT    NOT NULL DEFAULT '',
		beaconcal_write_calendar_id INTEGER NOT NULL DEFAULT 0,
		show_unassigned       INTEGER NOT NULL DEFAULT 1,
		ha_url                TEXT    NOT NULL DEFAULT '',
		ha_token              TEXT    NOT NULL DEFAULT '',
		masthead_title        TEXT    NOT NULL DEFAULT 'THE DAILY DASHBOARD',
		voice_button_label    TEXT    NOT NULL DEFAULT 'Talk to AI',
		supper_weekly_json    TEXT    NOT NULL DEFAULT '',
		supper_override_date  TEXT    NOT NULL DEFAULT '',
		supper_override_text  TEXT    NOT NULL DEFAULT '',
		countdown_mode        TEXT    NOT NULL DEFAULT 'auto',
		countdown_title       TEXT    NOT NULL DEFAULT '',
		countdown_date        TEXT    NOT NULL DEFAULT '',
		weather_location      TEXT    NOT NULL DEFAULT '',
		weather_lat           REAL    NOT NULL DEFAULT 0,
		weather_lon           REAL    NOT NULL DEFAULT 0,
		weather_unit          TEXT    NOT NULL DEFAULT 'fahrenheit',
		tandoor_url           TEXT    NOT NULL DEFAULT '',
		tandoor_token         TEXT    NOT NULL DEFAULT '',
		tandoor_meal_type     TEXT    NOT NULL DEFAULT 'Dinner',
		tandoor_cached_date   TEXT    NOT NULL DEFAULT '',
		tandoor_cached_supper TEXT    NOT NULL DEFAULT '',
		tandoor_cached_recipes_json TEXT NOT NULL DEFAULT ''
	) STRICT`,
	// The wall display's family roster, one row per person, in order. The
	// Donetick token is a secret like the others; pin_hash is a bcrypt
	// hash of the person's 4-digit PIN (never the PIN itself).
	`CREATE TABLE IF NOT EXISTS big_screen_members (
		id               TEXT    PRIMARY KEY,
		name             TEXT    NOT NULL,
		avatar_color     TEXT    NOT NULL DEFAULT '',
		donetick_user_id INTEGER NOT NULL DEFAULT 0,
		donetick_token   TEXT    NOT NULL DEFAULT '',
		pin_hash         TEXT    NOT NULL DEFAULT '',
		sort_order       INTEGER NOT NULL DEFAULT 0
	) STRICT`,
	// Events added on the wall display (BeaconCal itself is read only).
	// Like The Note, they're content rather than settings: a restore keeps
	// the current ones.
	`CREATE TABLE IF NOT EXISTS big_screen_events (
		id         TEXT    PRIMARY KEY,
		title      TEXT    NOT NULL,
		start_at   TEXT    NOT NULL,
		end_at     TEXT    NOT NULL,
		all_day    INTEGER NOT NULL DEFAULT 0 CHECK (all_day IN (0, 1)),
		start_date TEXT    NOT NULL DEFAULT '',
		end_date   TEXT    NOT NULL DEFAULT '',
		who_json   TEXT    NOT NULL DEFAULT '[]',
		added_by   TEXT    NOT NULL DEFAULT '',
		created_at TEXT    NOT NULL
	) STRICT`,
	// The Note: the family's handwritten note on the wall display, one row.
	// It's content written on the wall rather than a setting, so a restore
	// keeps the current note (see Restore).
	`CREATE TABLE IF NOT EXISTS big_screen_note (
		id           INTEGER PRIMARY KEY CHECK (id = 1),
		strokes_json TEXT    NOT NULL DEFAULT '[]',
		cleared_json TEXT    NOT NULL DEFAULT '',
		rev          INTEGER NOT NULL DEFAULT 0,
		updated_at   TEXT    NOT NULL DEFAULT ''
	) STRICT`,
	// The Home Map's floor plans: each a cleaned SVG (internal/floorplan),
	// in order. Replacing a floor's SVG keeps its pins.
	`CREATE TABLE IF NOT EXISTS big_screen_floors (
		id         TEXT    PRIMARY KEY,
		name       TEXT    NOT NULL,
		sort_order INTEGER NOT NULL DEFAULT 0,
		svg        TEXT    NOT NULL,
		width      REAL    NOT NULL CHECK (width > 0),
		height     REAL    NOT NULL CHECK (height > 0),
		updated_at TEXT    NOT NULL
	) STRICT`,
	// The pins placed on the floors, as percentages of the floor's
	// drawing (so they stay put at any screen size, and in a replaced SVG
	// of the same house). Never stored in the SVG itself.
	`CREATE TABLE IF NOT EXISTS big_screen_map_pins (
		id         INTEGER PRIMARY KEY,
		floor_id   TEXT    NOT NULL,
		label      TEXT    NOT NULL DEFAULT '',
		kind       TEXT    NOT NULL CHECK (kind IN ('candle', 'presence', 'media')),
		entity_id  TEXT    NOT NULL DEFAULT '',
		x_pct      REAL    NOT NULL CHECK (x_pct >= 0 AND x_pct <= 100),
		y_pct      REAL    NOT NULL CHECK (y_pct >= 0 AND y_pct <= 100),
		lit        INTEGER NOT NULL DEFAULT 0 CHECK (lit IN (0, 1)),
		updated_at TEXT    NOT NULL
	) STRICT`,
	`CREATE INDEX IF NOT EXISTS big_screen_map_pins_floor ON big_screen_map_pins (floor_id)`,
	adminSchema,
}

// State is the dashboard part of the configuration.
type State struct {
	Title            string
	DefaultGroup     string
	ShowUnconfigured bool
	GroupOrder       []string
	Services         map[string]config.Service
	// CaddyAdminURL is the admin API address set in the Admin panel (or
	// seeded from the flag, env or config.toml); "" leaves config.toml's.
	CaddyAdminURL string
	// EnableRive is the global switch for Rive animations.
	EnableRive bool
	// Theme is the CSS theme's slug, RiveTheme the header badge's pack.
	Theme     string
	RiveTheme string
	// SnowEnabled turns the snow overlay on or off; nil (NULL) follows
	// the theme's default.
	SnowEnabled *bool
	// Addons are the Add-ons tab's settings.
	Addons config.Addons
	// CustomCards are the link cards added in Edit mode, keyed by id.
	CustomCards map[string]config.CustomCard
	// RiveLoop is the theme-level card animation playback mode; "" follows
	// the theme.
	RiveLoop string
	// Tabs is the Tabs add-on: on or off, the default tab and the tabs.
	Tabs config.Tabs
	// BigScreen is the /big-screen wall display's settings.
	BigScreen config.BigScreen
	// hasRive, hasTheme, hasCardRive, hasSnow and hasAddons are false for
	// state read from a database made before those columns existed (an
	// old backup).
	hasRive, hasTheme, hasCardRive, hasSnow, hasAddons, hasDonetick, hasCustomCards, hasRiveLoop, hasCalendar, hasLinkding, hasTabs, hasBigScreen, hasHA, hasFront, hasTandoor bool
}

func stateOf(c config.Config) State {
	c = c.Clone()
	return State{
		Title:            c.Title,
		DefaultGroup:     c.Defaults.DefaultGroup,
		ShowUnconfigured: c.Defaults.ShowUnconfigured,
		GroupOrder:       c.Defaults.GroupOrder,
		Services:         c.Services,
		CaddyAdminURL:    c.CaddyAdminURL,
		EnableRive:       c.EnableRive,
		Theme:            c.Theme,
		RiveTheme:        c.RiveTheme,
		SnowEnabled:      c.SnowEnabled,
		Addons:           c.Addons,
		CustomCards:      c.CustomCards,
		RiveLoop:         c.RiveLoop,
		Tabs:             c.Tabs.Clone(),
		BigScreen:        c.BigScreen.Clone(),
		hasRive:          true,
		hasTheme:         true,
		hasCardRive:      true,
		hasSnow:          true,
		hasAddons:        true,
		hasDonetick:      true,
		hasCustomCards:   true,
		hasRiveLoop:      true,
		hasCalendar:      true,
		hasLinkding:      true,
		hasTabs:          true,
		hasBigScreen:     true,
		hasHA:            true,
		hasFront:         true,
		hasTandoor:       true,
	}
}

// apply overlays the state on a deployment config.
func (st State) apply(c config.Config) config.Config {
	c = c.Clone()
	c.Title = st.Title
	if st.CaddyAdminURL != "" {
		c.CaddyAdminURL = st.CaddyAdminURL
	}
	c.EnableRive = st.EnableRive
	if st.Theme != "" {
		c.Theme = st.Theme
	}
	c.SnowEnabled = nil
	if st.SnowEnabled != nil {
		v := *st.SnowEnabled
		c.SnowEnabled = &v
	}
	if st.RiveTheme != "" {
		c.RiveTheme = st.RiveTheme
	}
	c.Addons = st.Addons
	c.RiveLoop = st.RiveLoop
	c.Tabs = st.Tabs.Clone()
	c.BigScreen = st.BigScreen.Clone()
	if c.Addons.ClockFormat == "" {
		c.Addons.ClockFormat = config.ClockAuto
	}
	c.Defaults.DefaultGroup = st.DefaultGroup
	c.Defaults.ShowUnconfigured = st.ShowUnconfigured
	c.Defaults.GroupOrder = append([]string(nil), st.GroupOrder...)
	c.Services = make(map[string]config.Service, len(st.Services))
	for k, v := range st.Services {
		c.Services[k] = v
	}
	c.CustomCards = make(map[string]config.CustomCard, len(st.CustomCards))
	for k, v := range st.CustomCards {
		c.CustomCards[k] = v
	}
	return c
}

// Base supplies the deployment settings from config.toml.
type Base interface {
	Get() config.Config
}

// DB is the dashboard database. All methods are safe for concurrent use.
type DB struct {
	path string
	base Base

	mu    sync.RWMutex // guards everything below; held for writing during a restore
	db    *sql.DB
	state State
	rev   int64
	nonce string // changes on every open and restore, so old versions never match
	admin string // admin password hash, "" until first-run setup
	// caddySeed is the last flag/env/config.toml Caddy address applied
	// (see SeedCaddyAdminURL).
	caddySeed string
}

// Path returns the database file path.
func (s *DB) Path() string { return s.path }

// Dir returns the directory the database lives in.
func (s *DB) Dir() string { return filepath.Dir(s.path) }

// Open opens (creating if needed) the database at path. When the file is
// new, the dashboard settings and services in base's config are imported.
// Afterwards, services listed in config.toml that the database doesn't
// have yet are added (see Sync).
func Open(ctx context.Context, path string, base Base) (*DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	s := &DB{path: abs, base: base}
	db, err := openSQL(abs, false)
	if err != nil {
		return nil, err
	}
	if err := initSchema(ctx, db, stateOf(base.Get())); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	st, rev, err := load(ctx, db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	admin, err := loadAdmin(ctx, db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	seed, err := loadCaddySeed(ctx, db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	s.db, s.state, s.rev, s.nonce, s.admin, s.caddySeed = db, st, rev, newNonce(), admin, seed
	if _, err := s.Sync(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// dsn builds a SQLite URI for path. The path is percent-escaped, so
// characters such as '?' or '#' in a directory name can't change its
// meaning. busy_timeout makes concurrent access (a backup while someone
// saves, or the sqlite3 CLI poking at the file) wait instead of failing.
func dsn(path string, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	// Temporary data (for VACUUM INTO) stays in memory: in the container
	// the root filesystem, /tmp included, is read-only.
	q.Add("_pragma", "temp_store(memory)")
	if readOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
	}
	return "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() + "?" + q.Encode()
}

func openSQL(path string, readOnly bool) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn(path, readOnly))
	if err != nil {
		return nil, err
	}
	// One connection: SQLite serializes writers anyway, and the pragmas
	// above then apply to every statement.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func initSchema(ctx context.Context, db *sql.DB, seed State) error {
	var appID, ver int64
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil {
		return err
	}
	if ver > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than this Outpost Hub understands (%d); upgrade Outpost Hub", ver, schemaVersion)
	}
	if appID != 0 && appID != applicationID {
		return errors.New("not an Outpost Hub database")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range schema {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
	}
	// Older databases lack columns added since. Names and definitions are
	// constants.
	for _, col := range []struct{ table, name, def string }{
		{"settings", "caddy_admin_url", "TEXT NOT NULL DEFAULT ''"},                              // version 2
		{"settings", "caddy_admin_url_seed", "TEXT NOT NULL DEFAULT ''"},                         // version 2
		{"settings", "enable_rive", "INTEGER NOT NULL DEFAULT 0"},                                // version 3
		{"settings", "rive_theme", "TEXT NOT NULL DEFAULT 'default'"},                            // version 4
		{"settings", "theme", "TEXT NOT NULL DEFAULT 'default'"},                                 // version 5
		{"settings", "snow_enabled", "INTEGER"},                                                  // version 5
		{"settings", "addon_clock_enabled", "INTEGER NOT NULL DEFAULT 0"},                        // version 6
		{"settings", "addon_clock_format", "TEXT NOT NULL DEFAULT 'auto'"},                       // version 6
		{"settings", "addon_donetick_enabled", "INTEGER NOT NULL DEFAULT 0"},                     // version 7
		{"settings", "addon_donetick_url", "TEXT NOT NULL DEFAULT ''"},                           // version 7
		{"settings", "addon_donetick_token", "TEXT NOT NULL DEFAULT ''"},                         // version 7
		{"services", "rive_asset", "TEXT NOT NULL DEFAULT ''"},                                   // version 4
		{"services", "rive_trigger", "TEXT NOT NULL DEFAULT 'hover'"},                            // version 4
		{"settings", "rive_loop", "TEXT NOT NULL DEFAULT ''"},                                    // version 9
		{"services", "rive_loop", "TEXT NOT NULL DEFAULT ''"},                                    // version 9
		{"services", "rive_enabled", "INTEGER NOT NULL DEFAULT 1"},                               // version 9
		{"services", "rive_state", "TEXT NOT NULL DEFAULT ''"},                                   // version 9
		{"custom_cards", "rive_asset", "TEXT NOT NULL DEFAULT ''"},                               // version 9
		{"custom_cards", "rive_loop", "TEXT NOT NULL DEFAULT ''"},                                // version 9
		{"custom_cards", "rive_enabled", "INTEGER NOT NULL DEFAULT 1"},                           // version 9
		{"custom_cards", "rive_state", "TEXT NOT NULL DEFAULT ''"},                               // version 9
		{"settings", "addon_calendar_sync_enabled", "INTEGER NOT NULL DEFAULT 0"},                // version 10
		{"settings", "addon_calendar_url", "TEXT NOT NULL DEFAULT ''"},                           // version 10
		{"settings", "addon_calendar_api_key", "TEXT NOT NULL DEFAULT ''"},                       // version 10
		{"settings", "linkding_enabled", "INTEGER NOT NULL DEFAULT 0"},                           // version 11
		{"settings", "linkding_url", "TEXT NOT NULL DEFAULT ''"},                                 // version 11
		{"settings", "linkding_token", "TEXT NOT NULL DEFAULT ''"},                               // version 11
		{"settings", "linkding_name", "TEXT NOT NULL DEFAULT 'Linkding'"},                        // version 11
		{"settings", "tabs_enabled", "INTEGER NOT NULL DEFAULT 0"},                               // version 12
		{"settings", "default_caddy_tab", "TEXT NOT NULL DEFAULT 'services'"},                    // version 12
		{"services", "tab_id", "TEXT NOT NULL DEFAULT ''"},                                       // version 12
		{"custom_cards", "tab_id", "TEXT NOT NULL DEFAULT ''"},                                   // version 12
		{"big_screen_settings", "wall_nets", "TEXT NOT NULL DEFAULT 'private'"},                  // version 13
		{"big_screen_settings", "newspaper_minutes", "INTEGER NOT NULL DEFAULT 10"},              // version 13
		{"big_screen_settings", "show_note", "INTEGER NOT NULL DEFAULT 1"},                       // version 13
		{"big_screen_settings", "beaconcal_calendar_id", "TEXT NOT NULL DEFAULT ''"},             // version 13
		{"big_screen_settings", "beaconcal_write_calendar_id", "INTEGER NOT NULL DEFAULT 0"},     // version 13
		{"big_screen_settings", "show_unassigned", "INTEGER NOT NULL DEFAULT 1"},                 // version 13
		{"big_screen_settings", "ha_url", "TEXT NOT NULL DEFAULT ''"},                            // version 14
		{"big_screen_settings", "ha_token", "TEXT NOT NULL DEFAULT ''"},                          // version 14
		{"big_screen_settings", "masthead_title", "TEXT NOT NULL DEFAULT 'THE DAILY DASHBOARD'"}, // version 14
		{"big_screen_settings", "voice_button_label", "TEXT NOT NULL DEFAULT 'Talk to AI'"},      // version 14
		{"big_screen_settings", "supper_weekly_json", "TEXT NOT NULL DEFAULT ''"},                // version 14
		{"big_screen_settings", "supper_override_date", "TEXT NOT NULL DEFAULT ''"},              // version 14
		{"big_screen_settings", "supper_override_text", "TEXT NOT NULL DEFAULT ''"},              // version 14
		{"big_screen_settings", "countdown_mode", "TEXT NOT NULL DEFAULT 'auto'"},                // version 14
		{"big_screen_settings", "countdown_title", "TEXT NOT NULL DEFAULT ''"},                   // version 14
		{"big_screen_settings", "countdown_date", "TEXT NOT NULL DEFAULT ''"},                    // version 14
		{"big_screen_settings", "weather_location", "TEXT NOT NULL DEFAULT ''"},                  // version 14
		{"big_screen_settings", "weather_lat", "REAL NOT NULL DEFAULT 0"},                        // version 14
		{"big_screen_settings", "weather_lon", "REAL NOT NULL DEFAULT 0"},                        // version 14
		{"big_screen_settings", "weather_unit", "TEXT NOT NULL DEFAULT 'fahrenheit'"},            // version 14
		{"big_screen_settings", "tandoor_url", "TEXT NOT NULL DEFAULT ''"},                       // version 14
		{"big_screen_settings", "tandoor_token", "TEXT NOT NULL DEFAULT ''"},                     // version 14
		{"big_screen_settings", "tandoor_meal_type", "TEXT NOT NULL DEFAULT 'Dinner'"},           // version 14
		{"big_screen_settings", "tandoor_cached_date", "TEXT NOT NULL DEFAULT ''"},               // version 14
		{"big_screen_settings", "tandoor_cached_supper", "TEXT NOT NULL DEFAULT ''"},             // version 14
		{"big_screen_settings", "tandoor_cached_recipes_json", "TEXT NOT NULL DEFAULT ''"},       // version 14
	} {
		has, err := hasColumn(ctx, tx, col.table, col.name)
		if err != nil {
			return err
		}
		if !has {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE "+col.table+" ADD COLUMN "+col.name+" "+col.def); err != nil {
				return fmt.Errorf("upgrade schema: %w", err)
			}
			if col.table == "services" && col.name == "rive_loop" {
				// Animated cards keep how they played: their trigger
				// becomes their own playback mode.
				if _, err := tx.ExecContext(ctx, `UPDATE services SET rive_loop = rive_trigger
					WHERE rive_asset != '' AND rive_trigger IN ('hover', 'focus', 'always')`); err != nil {
					return fmt.Errorf("upgrade schema: %w", err)
				}
			}
			if col.name == "theme" {
				// Version 4 kept the CSS theme in base_theme, where the
				// default was called "classic".
				hasBase, err := hasColumn(ctx, tx, "settings", "base_theme")
				if err != nil {
					return err
				}
				if hasBase {
					if _, err := tx.ExecContext(ctx, `UPDATE settings SET theme = CASE base_theme WHEN 'classic' THEN 'default' WHEN '' THEN 'default' ELSE base_theme END`); err != nil {
						return fmt.Errorf("upgrade schema: %w", err)
					}
				}
			}
		}
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM settings").Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		// A new database: import what config.toml had.
		if err := writeState(ctx, tx, seed, nil, 1); err != nil {
			return err
		}
	}
	// The built-in tabs always exist (renamed or moved, perhaps).
	for i, t := range config.SystemTabs() {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tabs (id, name, sort_order, is_system) VALUES (?, ?, ?, 1)`,
			t.ID, t.Name, (i+1)*tabOrderStep); err != nil {
			return fmt.Errorf("seed tabs: %w", err)
		}
	}
	// PRAGMA values can't be bound; these are constants.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d", applicationID)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// load reads the whole state.
func load(ctx context.Context, q querier) (State, int64, error) {
	var st State
	var order string
	var rev int64
	// Backups from older schema versions lack newer columns.
	hasCaddy, err := hasColumn(ctx, q, "settings", "caddy_admin_url")
	if err != nil {
		return State{}, 0, err
	}
	if st.hasRive, err = hasColumn(ctx, q, "settings", "enable_rive"); err != nil {
		return State{}, 0, err
	}
	hasThemeSlug, err := hasColumn(ctx, q, "settings", "theme")
	if err != nil {
		return State{}, 0, err
	}
	hasBaseTheme, err := hasColumn(ctx, q, "settings", "base_theme")
	if err != nil {
		return State{}, 0, err
	}
	st.hasTheme = hasThemeSlug || hasBaseTheme
	if st.hasSnow, err = hasColumn(ctx, q, "settings", "snow_enabled"); err != nil {
		return State{}, 0, err
	}
	if st.hasCardRive, err = hasColumn(ctx, q, "services", "rive_asset"); err != nil {
		return State{}, 0, err
	}
	if st.hasAddons, err = hasColumn(ctx, q, "settings", "addon_clock_enabled"); err != nil {
		return State{}, 0, err
	}
	if st.hasDonetick, err = hasColumn(ctx, q, "settings", "addon_donetick_enabled"); err != nil {
		return State{}, 0, err
	}
	// Column names are constants.
	caddyCol, riveCol, themeCols, snowCol := "''", "0", "'', ''", "NULL"
	if hasCaddy {
		caddyCol = "caddy_admin_url"
	}
	if st.hasRive {
		riveCol = "enable_rive"
	}
	switch {
	case hasThemeSlug:
		themeCols = "theme, rive_theme"
	case hasBaseTheme: // version 4
		themeCols = "CASE base_theme WHEN 'classic' THEN 'default' ELSE base_theme END, rive_theme"
	}
	if st.hasSnow {
		snowCol = "snow_enabled"
	}
	var snow sql.NullBool
	err = q.QueryRowContext(ctx,
		`SELECT title, group_order, default_group, show_unconfigured, revision, `+caddyCol+`, `+riveCol+`, `+themeCols+`, `+snowCol+` FROM settings WHERE id = 1`,
	).Scan(&st.Title, &order, &st.DefaultGroup, &st.ShowUnconfigured, &rev, &st.CaddyAdminURL, &st.EnableRive, &st.Theme, &st.RiveTheme, &snow)
	if snow.Valid {
		v := snow.Bool
		st.SnowEnabled = &v
	}
	if errors.Is(err, sql.ErrNoRows) {
		return State{}, 0, errors.New("settings are missing")
	}
	if err == nil && st.hasAddons {
		err = q.QueryRowContext(ctx, `SELECT addon_clock_enabled, addon_clock_format FROM settings WHERE id = 1`).
			Scan(&st.Addons.ClockEnabled, &st.Addons.ClockFormat)
	}
	if err == nil {
		st.hasRiveLoop, err = hasColumn(ctx, q, "settings", "rive_loop")
	}
	if err == nil && st.hasRiveLoop {
		err = q.QueryRowContext(ctx, `SELECT rive_loop FROM settings WHERE id = 1`).Scan(&st.RiveLoop)
	}
	if err == nil && st.hasDonetick {
		err = q.QueryRowContext(ctx, `SELECT addon_donetick_enabled, addon_donetick_url, addon_donetick_token FROM settings WHERE id = 1`).
			Scan(&st.Addons.DonetickEnabled, &st.Addons.DonetickURL, &st.Addons.DonetickToken)
	}
	if err == nil {
		st.hasCalendar, err = hasColumn(ctx, q, "settings", "addon_calendar_sync_enabled")
	}
	if err == nil && st.hasCalendar {
		err = q.QueryRowContext(ctx, `SELECT addon_calendar_sync_enabled, addon_calendar_url, addon_calendar_api_key FROM settings WHERE id = 1`).
			Scan(&st.Addons.CalendarSyncEnabled, &st.Addons.CalendarURL, &st.Addons.CalendarAPIKey)
	}
	if err == nil {
		st.hasLinkding, err = hasColumn(ctx, q, "settings", "linkding_enabled")
	}
	if err == nil && st.hasLinkding {
		err = q.QueryRowContext(ctx, `SELECT linkding_enabled, linkding_url, linkding_token, linkding_name FROM settings WHERE id = 1`).
			Scan(&st.Addons.LinkdingEnabled, &st.Addons.LinkdingURL, &st.Addons.LinkdingToken, &st.Addons.LinkdingName)
	}
	if err == nil {
		st.hasTabs, err = hasColumn(ctx, q, "settings", "tabs_enabled")
	}
	if err == nil && st.hasTabs {
		err = q.QueryRowContext(ctx, `SELECT tabs_enabled, default_caddy_tab FROM settings WHERE id = 1`).
			Scan(&st.Tabs.Enabled, &st.Tabs.DefaultCaddy)
		if err == nil {
			st.Tabs.List, err = loadTabs(ctx, q)
		}
	}
	if st.Addons.LinkdingName == "" {
		st.Addons.LinkdingName = config.DefaultLinkdingName
	}
	if !config.ValidClockFormat(st.Addons.ClockFormat) {
		st.Addons.ClockFormat = config.ClockAuto
	}
	if err != nil {
		return State{}, 0, fmt.Errorf("read settings: %w", err)
	}
	if err := json.Unmarshal([]byte(order), &st.GroupOrder); err != nil {
		return State{}, 0, fmt.Errorf("settings.group_order is not a JSON list of names: %w", err)
	}

	cardRiveCols := "'', ''"
	if st.hasCardRive {
		cardRiveCols = "rive_asset, rive_trigger"
	}
	hasCardLoop, err := hasColumn(ctx, q, "services", "rive_loop")
	if err != nil {
		return State{}, 0, err
	}
	// Before version 9, an animated card's trigger was its playback mode.
	loopCols := "CASE WHEN rive_asset != '' AND rive_trigger IN ('hover', 'focus', 'always') THEN rive_trigger ELSE '' END, 1, ''"
	switch {
	case hasCardLoop:
		loopCols = "rive_loop, rive_enabled, rive_state"
	case !st.hasCardRive:
		loopCols = "'', 1, ''"
	}
	tabCol := "''"
	if has, err := hasColumn(ctx, q, "services", "tab_id"); err != nil {
		return State{}, 0, err
	} else if has {
		tabCol = "tab_id"
	}
	rows, err := q.QueryContext(ctx,
		`SELECT host, name, group_name, sort_order, icon, description, url, hidden, `+cardRiveCols+`, `+loopCols+`, `+tabCol+` FROM services`)
	if err != nil {
		return State{}, 0, fmt.Errorf("read services: %w", err)
	}
	defer rows.Close()
	st.Services = map[string]config.Service{}
	for rows.Next() {
		var host string
		var sv config.Service
		var enabled bool
		if err := rows.Scan(&host, &sv.Name, &sv.Group, &sv.Order, &sv.Icon, &sv.Description, &sv.URL, &sv.Hidden, &sv.RiveAsset, &sv.RiveTrigger,
			&sv.RiveLoop, &enabled, &sv.RiveState, &sv.Tab); err != nil {
			return State{}, 0, fmt.Errorf("read services: %w", err)
		}
		sv.RiveDisabled = !enabled
		st.Services[host] = sv
	}
	if err := rows.Err(); err != nil {
		return State{}, 0, fmt.Errorf("read services: %w", err)
	}
	if st.CustomCards, st.hasCustomCards, err = loadCustomCards(ctx, q); err != nil {
		return State{}, 0, err
	}
	if st.BigScreen, st.hasBigScreen, err = loadBigScreen(ctx, q); err != nil {
		return State{}, 0, err
	}
	if st.hasHA, err = hasColumn(ctx, q, "big_screen_settings", "ha_token"); err != nil {
		return State{}, 0, err
	}
	st.hasHA = st.hasHA && st.hasBigScreen
	if st.hasFront, err = hasColumn(ctx, q, "big_screen_settings", "masthead_title"); err != nil {
		return State{}, 0, err
	}
	st.hasFront = st.hasFront && st.hasBigScreen
	if st.hasTandoor, err = hasColumn(ctx, q, "big_screen_settings", "tandoor_token"); err != nil {
		return State{}, 0, err
	}
	st.hasTandoor = st.hasTandoor && st.hasBigScreen
	return st, rev, nil
}

// loadCustomCards reads the custom_cards table; ok is false for a
// database made before it existed (an old backup).
func loadCustomCards(ctx context.Context, q querier) (cards map[string]config.CustomCard, ok bool, err error) {
	cards = map[string]config.CustomCard{}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'custom_cards'`).Scan(&n); err != nil {
		return nil, false, fmt.Errorf("read custom cards: %w", err)
	}
	if n == 0 {
		return cards, false, nil
	}
	riveCols := "'', '', 1, ''"
	if has, err := hasColumn(ctx, q, "custom_cards", "rive_asset"); err != nil {
		return nil, false, err
	} else if has {
		riveCols = "rive_asset, rive_loop, rive_enabled, rive_state"
	}
	tabCol := "''"
	if has, err := hasColumn(ctx, q, "custom_cards", "tab_id"); err != nil {
		return nil, false, err
	} else if has {
		tabCol = "tab_id"
	}
	rows, err := q.QueryContext(ctx, `SELECT id, title, url, group_name, icon, description, sort_order, hidden, `+riveCols+`, `+tabCol+` FROM custom_cards`)
	if err != nil {
		return nil, false, fmt.Errorf("read custom cards: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var c config.CustomCard
		var enabled bool
		if err := rows.Scan(&id, &c.Title, &c.URL, &c.Group, &c.Icon, &c.Description, &c.Order, &c.Hidden,
			&c.RiveAsset, &c.RiveLoop, &enabled, &c.RiveState, &c.Tab); err != nil {
			return nil, false, fmt.Errorf("read custom cards: %w", err)
		}
		c.RiveDisabled = !enabled
		cards[id] = c
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("read custom cards: %w", err)
	}
	return cards, true, nil
}

// loadBigScreen reads the big_screen_settings row; ok is false for a
// database made before the table existed (an old backup). A table
// without its row holds the defaults.
func loadBigScreen(ctx context.Context, q querier) (b config.BigScreen, ok bool, err error) {
	b = config.DefaultBigScreen()
	var n int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'big_screen_settings'`).Scan(&n); err != nil {
		return b, false, fmt.Errorf("read big screen settings: %w", err)
	}
	if n == 0 {
		return b, false, nil
	}
	// Databases from early version 13 builds lack the newest columns.
	hasNets, err := hasColumn(ctx, q, "big_screen_settings", "wall_nets")
	if err != nil {
		return b, false, err
	}
	extra := `'private', 10`
	if hasNets {
		extra = `wall_nets, newspaper_minutes`
	}
	hasNote, err := hasColumn(ctx, q, "big_screen_settings", "show_note")
	if err != nil {
		return b, false, err
	}
	if hasNote {
		extra += `, show_note`
	} else {
		extra += `, 1`
	}
	hasCal, err := hasColumn(ctx, q, "big_screen_settings", "beaconcal_calendar_id")
	if err != nil {
		return b, false, err
	}
	if hasCal {
		extra += `, beaconcal_calendar_id`
	} else {
		extra += `, ''`
	}
	hasWrite, err := hasColumn(ctx, q, "big_screen_settings", "beaconcal_write_calendar_id")
	if err != nil {
		return b, false, err
	}
	if hasWrite {
		extra += `, beaconcal_write_calendar_id`
	} else {
		extra += `, 0`
	}
	hasUnassigned, err := hasColumn(ctx, q, "big_screen_settings", "show_unassigned")
	if err != nil {
		return b, false, err
	}
	if hasUnassigned {
		extra += `, show_unassigned`
	} else {
		extra += `, 1`
	}
	hasHA, err := hasColumn(ctx, q, "big_screen_settings", "ha_token")
	if err != nil {
		return b, false, err
	}
	if hasHA {
		extra += `, ha_url, ha_token`
	} else {
		extra += `, '', ''`
	}
	hasFront, err := hasColumn(ctx, q, "big_screen_settings", "masthead_title")
	if err != nil {
		return b, false, err
	}
	if hasFront {
		extra += `, masthead_title, voice_button_label, supper_weekly_json, supper_override_date, supper_override_text,
			countdown_mode, countdown_title, countdown_date, weather_location, weather_lat, weather_lon, weather_unit`
	} else {
		extra += `, 'THE DAILY DASHBOARD', 'Talk to AI', '', '', '', 'auto', '', '', '', 0, 0, 'fahrenheit'`
	}
	hasTandoor, err := hasColumn(ctx, q, "big_screen_settings", "tandoor_token")
	if err != nil {
		return b, false, err
	}
	if hasTandoor {
		extra += `, tandoor_url, tandoor_token, tandoor_meal_type, tandoor_cached_date, tandoor_cached_supper, tandoor_cached_recipes_json`
	} else {
		extra += `, '', '', 'Dinner', '', '', ''`
	}
	var members, week string
	err = q.QueryRowContext(ctx, `SELECT big_screen_enabled, title, donetick_url, donetick_token, donetick_members_json,
			voice_ws_url, voice_webhook_token, ai_endpoint_url, beaconcal_url, beaconcal_token,
			immich_url, immich_token, immich_album, map_mode, map_config_json,
			show_calendar, show_photos, show_map, show_timers, `+extra+`
		FROM big_screen_settings WHERE id = 1`).Scan(
		&b.Enabled, &b.Title, &b.DonetickURL, &b.DonetickToken, &members,
		&b.VoiceWSURL, &b.VoiceWebhookToken, &b.AIEndpointURL, &b.BeaconCalURL, &b.BeaconCalToken,
		&b.ImmichURL, &b.ImmichToken, &b.ImmichAlbum, &b.MapMode, &b.MapConfigJSON,
		&b.ShowCalendar, &b.ShowPhotos, &b.ShowMap, &b.ShowTimers, &b.WallNets, &b.NewspaperMinutes, &b.ShowNote, &b.BeaconCalCalendarID, &b.BeaconCalWriteCalendarID, &b.ShowUnassigned, &b.HAURL, &b.HAToken,
		&b.MastheadTitle, &b.VoiceButtonLabel, &week, &b.SupperOverrideDate, &b.SupperOverrideText,
		&b.CountdownMode, &b.CountdownTitle, &b.CountdownDate, &b.WeatherLocation, &b.WeatherLat, &b.WeatherLon, &b.WeatherUnit,
		&b.TandoorURL, &b.TandoorToken, &b.TandoorMealType, &b.TandoorCachedDate, &b.TandoorCachedSupper, &b.TandoorCachedRecipes)
	if errors.Is(err, sql.ErrNoRows) {
		return config.DefaultBigScreen(), true, nil
	}
	if err != nil {
		return b, false, fmt.Errorf("read big screen settings: %w", err)
	}
	if b.SupperWeek, err = config.ParseSupperWeek(week); err != nil {
		return b, false, fmt.Errorf("big_screen_settings.supper_weekly_json: %w", err)
	}
	if err := json.Unmarshal([]byte(members), &b.Members); err != nil {
		return b, false, fmt.Errorf("big_screen_settings.donetick_members_json is not a JSON list of people: %w", err)
	}
	// The members table holds the roster (with each person's token and PIN
	// hash); the JSON column is the roster as early builds kept it.
	if rows, ok, err := loadMembers(ctx, q); err != nil {
		return b, false, err
	} else if ok {
		b.Members = rows
	}
	if len(b.Members) == 0 {
		b.Members = nil
	}
	return b, true, nil
}

// loadMembers reads big_screen_members; ok is false when the table is
// missing or empty (then the JSON roster stands).
func loadMembers(ctx context.Context, q querier) ([]config.Member, bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'big_screen_members'`).Scan(&n); err != nil || n == 0 {
		return nil, false, err
	}
	rows, err := q.QueryContext(ctx, `SELECT id, name, avatar_color, donetick_user_id, donetick_token, pin_hash
		FROM big_screen_members ORDER BY sort_order, rowid`)
	if err != nil {
		return nil, false, fmt.Errorf("read big screen members: %w", err)
	}
	defer rows.Close()
	var out []config.Member
	for rows.Next() {
		var m config.Member
		if err := rows.Scan(&m.ID, &m.Name, &m.Color, &m.DonetickUserID, &m.DonetickToken, &m.PinHash); err != nil {
			return nil, false, fmt.Errorf("read big screen members: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("read big screen members: %w", err)
	}
	return out, len(out) > 0, nil
}

// writeBigScreen stores the big_screen_settings row.
func writeBigScreen(ctx context.Context, tx *sql.Tx, b config.BigScreen) error {
	members := b.Members
	if members == nil {
		members = []config.Member{}
	}
	membersJSON, err := json.Marshal(members)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO big_screen_settings (id, big_screen_enabled, title, donetick_url, donetick_token, donetick_members_json,
			voice_ws_url, voice_webhook_token, ai_endpoint_url, beaconcal_url, beaconcal_token,
			immich_url, immich_token, immich_album, map_mode, map_config_json,
			show_calendar, show_photos, show_map, show_timers, wall_nets, newspaper_minutes, show_note, beaconcal_calendar_id, beaconcal_write_calendar_id, show_unassigned, ha_url, ha_token,
			masthead_title, voice_button_label, supper_weekly_json, supper_override_date, supper_override_text,
			countdown_mode, countdown_title, countdown_date, weather_location, weather_lat, weather_lon, weather_unit,
			tandoor_url, tandoor_token, tandoor_meal_type, tandoor_cached_date, tandoor_cached_supper, tandoor_cached_recipes_json)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			big_screen_enabled = excluded.big_screen_enabled, title = excluded.title,
			donetick_url = excluded.donetick_url, donetick_token = excluded.donetick_token,
			donetick_members_json = excluded.donetick_members_json,
			voice_ws_url = excluded.voice_ws_url, voice_webhook_token = excluded.voice_webhook_token,
			ai_endpoint_url = excluded.ai_endpoint_url,
			beaconcal_url = excluded.beaconcal_url, beaconcal_token = excluded.beaconcal_token,
			immich_url = excluded.immich_url, immich_token = excluded.immich_token, immich_album = excluded.immich_album,
			map_mode = excluded.map_mode, map_config_json = excluded.map_config_json,
			show_calendar = excluded.show_calendar, show_photos = excluded.show_photos,
			show_map = excluded.show_map, show_timers = excluded.show_timers,
			wall_nets = excluded.wall_nets, newspaper_minutes = excluded.newspaper_minutes, show_note = excluded.show_note,
			beaconcal_calendar_id = excluded.beaconcal_calendar_id,
			beaconcal_write_calendar_id = excluded.beaconcal_write_calendar_id,
			show_unassigned = excluded.show_unassigned,
			ha_url = excluded.ha_url, ha_token = excluded.ha_token,
			masthead_title = excluded.masthead_title, voice_button_label = excluded.voice_button_label,
			supper_weekly_json = excluded.supper_weekly_json, supper_override_date = excluded.supper_override_date,
			supper_override_text = excluded.supper_override_text, countdown_mode = excluded.countdown_mode,
			countdown_title = excluded.countdown_title, countdown_date = excluded.countdown_date,
			weather_location = excluded.weather_location,
			weather_lat = excluded.weather_lat, weather_lon = excluded.weather_lon, weather_unit = excluded.weather_unit,
			tandoor_url = excluded.tandoor_url, tandoor_token = excluded.tandoor_token, tandoor_meal_type = excluded.tandoor_meal_type,
			tandoor_cached_date = excluded.tandoor_cached_date, tandoor_cached_supper = excluded.tandoor_cached_supper,
			tandoor_cached_recipes_json = excluded.tandoor_cached_recipes_json`,
		b.Enabled, b.Title, b.DonetickURL, b.DonetickToken, string(membersJSON),
		b.VoiceWSURL, b.VoiceWebhookToken, b.AIEndpointURL, b.BeaconCalURL, b.BeaconCalToken,
		b.ImmichURL, b.ImmichToken, b.ImmichAlbum, b.MapMode, b.MapConfigJSON,
		b.ShowCalendar, b.ShowPhotos, b.ShowMap, b.ShowTimers, b.WallNets, b.NewspaperMinutes, b.ShowNote, b.BeaconCalCalendarID, b.BeaconCalWriteCalendarID, b.ShowUnassigned,
		b.HAURL, b.HAToken,
		b.MastheadTitle, b.VoiceButtonLabel, config.SupperWeekJSON(b.SupperWeek), b.SupperOverrideDate, b.SupperOverrideText,
		b.CountdownMode, b.CountdownTitle, b.CountdownDate, b.WeatherLocation, b.WeatherLat, b.WeatherLon, b.WeatherUnit,
		b.TandoorURL, b.TandoorToken, b.TandoorMealType, b.TandoorCachedDate, b.TandoorCachedSupper, b.TandoorCachedRecipes,
	); err != nil {
		return fmt.Errorf("save big screen settings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM big_screen_members`); err != nil {
		return fmt.Errorf("save big screen members: %w", err)
	}
	for i, m := range b.Members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO big_screen_members
			(id, name, avatar_color, donetick_user_id, donetick_token, pin_hash, sort_order) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.Name, m.Color, m.DonetickUserID, m.DonetickToken, m.PinHash, i); err != nil {
			return fmt.Errorf("save big screen members: %w", err)
		}
	}
	return nil
}

// tabOrderStep spaces the tabs' sort_order values (10, 20, 30...).
const tabOrderStep = 10

// loadTabs reads the tabs in display order. The built-in tabs are always
// there, even if the rows were deleted by hand.
func loadTabs(ctx context.Context, q querier) ([]config.Tab, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, is_system FROM tabs ORDER BY sort_order, rowid`)
	if err != nil {
		return nil, fmt.Errorf("read tabs: %w", err)
	}
	defer rows.Close()
	var list []config.Tab
	for rows.Next() {
		var t config.Tab
		if err := rows.Scan(&t.ID, &t.Name, &t.System); err != nil {
			return nil, fmt.Errorf("read tabs: %w", err)
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read tabs: %w", err)
	}
	return withSystemTabs(list), nil
}

// withSystemTabs marks the built-in tabs as such and adds any missing.
func withSystemTabs(list []config.Tab) []config.Tab {
	for _, sys := range config.SystemTabs() {
		found := false
		for i := range list {
			if list[i].ID == sys.ID {
				list[i].System, found = true, true
			}
		}
		if !found {
			list = append(list, sys)
		}
	}
	return list
}

// writeState stores next, writing only the services that differ from
// prev (nil writes them all).
func writeState(ctx context.Context, tx *sql.Tx, next State, prev *State, rev int64) error {
	order := next.GroupOrder
	if order == nil {
		order = []string{}
	}
	orderJSON, err := json.Marshal(order)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO settings (id, title, group_order, default_group, show_unconfigured, revision, caddy_admin_url, enable_rive, theme, rive_theme, snow_enabled,
			addon_clock_enabled, addon_clock_format, addon_donetick_enabled, addon_donetick_url, addon_donetick_token, rive_loop,
			addon_calendar_sync_enabled, addon_calendar_url, addon_calendar_api_key,
			linkding_enabled, linkding_url, linkding_token, linkding_name, tabs_enabled, default_caddy_tab)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			title = excluded.title, group_order = excluded.group_order,
			default_group = excluded.default_group,
			show_unconfigured = excluded.show_unconfigured, revision = excluded.revision,
			caddy_admin_url = excluded.caddy_admin_url, enable_rive = excluded.enable_rive,
			theme = excluded.theme, rive_theme = excluded.rive_theme,
			snow_enabled = excluded.snow_enabled,
			addon_clock_enabled = excluded.addon_clock_enabled, addon_clock_format = excluded.addon_clock_format,
			addon_donetick_enabled = excluded.addon_donetick_enabled, addon_donetick_url = excluded.addon_donetick_url,
			addon_donetick_token = excluded.addon_donetick_token, rive_loop = excluded.rive_loop,
			addon_calendar_sync_enabled = excluded.addon_calendar_sync_enabled,
			addon_calendar_url = excluded.addon_calendar_url, addon_calendar_api_key = excluded.addon_calendar_api_key,
			linkding_enabled = excluded.linkding_enabled, linkding_url = excluded.linkding_url,
			linkding_token = excluded.linkding_token, linkding_name = excluded.linkding_name,
			tabs_enabled = excluded.tabs_enabled, default_caddy_tab = excluded.default_caddy_tab`,
		next.Title, string(orderJSON), next.DefaultGroup, next.ShowUnconfigured, rev, next.CaddyAdminURL, next.EnableRive,
		orDefault(next.Theme, config.DefaultTheme), orDefault(next.RiveTheme, config.DefaultRiveTheme), next.SnowEnabled,
		next.Addons.ClockEnabled, orDefault(next.Addons.ClockFormat, config.ClockAuto),
		next.Addons.DonetickEnabled, next.Addons.DonetickURL, next.Addons.DonetickToken, next.RiveLoop,
		next.Addons.CalendarSyncEnabled, next.Addons.CalendarURL, next.Addons.CalendarAPIKey,
		next.Addons.LinkdingEnabled, next.Addons.LinkdingURL, next.Addons.LinkdingToken,
		orDefault(next.Addons.LinkdingName, config.DefaultLinkdingName),
		next.Tabs.Enabled, orDefault(next.Tabs.DefaultCaddy, config.TabServices),
	); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	if prev == nil || !prev.BigScreen.Equal(next.BigScreen) {
		if err := writeBigScreen(ctx, tx, next.BigScreen); err != nil {
			return err
		}
	}
	// The tabs are few: when anything about them changed, rewrite them.
	if prev == nil || !slices.Equal(prev.Tabs.List, next.Tabs.List) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tabs`); err != nil {
			return fmt.Errorf("save tabs: %w", err)
		}
		for i, t := range next.Tabs.List {
			if _, err := tx.ExecContext(ctx, `INSERT INTO tabs (id, name, sort_order, is_system) VALUES (?, ?, ?, ?)`,
				t.ID, t.Name, (i+1)*tabOrderStep, t.System); err != nil {
				return fmt.Errorf("save tab %q: %w", t.ID, err)
			}
		}
	}

	hosts := make([]string, 0, len(next.Services))
	for h := range next.Services {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	for _, h := range hosts {
		sv := next.Services[h]
		if prev != nil {
			if old, ok := prev.Services[h]; ok && old == sv {
				continue
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO services (host, name, group_name, sort_order, icon, description, url, hidden, rive_asset, rive_trigger,
				rive_loop, rive_enabled, rive_state, tab_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (host) DO UPDATE SET
				name = excluded.name, group_name = excluded.group_name,
				sort_order = excluded.sort_order, icon = excluded.icon,
				description = excluded.description, url = excluded.url, hidden = excluded.hidden,
				rive_asset = excluded.rive_asset, rive_trigger = excluded.rive_trigger,
				rive_loop = excluded.rive_loop, rive_enabled = excluded.rive_enabled, rive_state = excluded.rive_state,
				tab_id = excluded.tab_id`,
			h, sv.Name, sv.Group, sv.Order, sv.Icon, sv.Description, sv.URL, sv.Hidden,
			sv.RiveAsset, orDefault(sv.RiveTrigger, config.DefaultRiveTrigger),
			sv.Rive().Loop, !sv.RiveDisabled, sv.RiveState, sv.Tab,
		); err != nil {
			return fmt.Errorf("save service %q: %w", h, err)
		}
	}
	if prev != nil {
		for h := range prev.Services {
			if _, ok := next.Services[h]; !ok {
				if _, err := tx.ExecContext(ctx, `DELETE FROM services WHERE host = ?`, h); err != nil {
					return fmt.Errorf("remove service %q: %w", h, err)
				}
			}
		}
	}

	// Custom cards are written the same way, in their own table; saving
	// them never adds or removes a service row.
	ids := make([]string, 0, len(next.CustomCards))
	for id := range next.CustomCards {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := next.CustomCards[id]
		if prev != nil {
			if old, ok := prev.CustomCards[id]; ok && old == c {
				continue
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO custom_cards (id, title, url, group_name, icon, description, sort_order, hidden,
				rive_asset, rive_loop, rive_enabled, rive_state, tab_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET
				title = excluded.title, url = excluded.url, group_name = excluded.group_name,
				icon = excluded.icon, description = excluded.description,
				sort_order = excluded.sort_order, hidden = excluded.hidden,
				rive_asset = excluded.rive_asset, rive_loop = excluded.rive_loop,
				rive_enabled = excluded.rive_enabled, rive_state = excluded.rive_state,
				tab_id = excluded.tab_id`,
			id, c.Title, c.URL, c.Group, c.Icon, c.Description, c.Order, c.Hidden,
			c.RiveAsset, c.RiveLoop, !c.RiveDisabled, c.RiveState, c.Tab,
		); err != nil {
			return fmt.Errorf("save custom card %q: %w", id, err)
		}
	}
	if prev != nil {
		for id := range prev.CustomCards {
			if _, ok := next.CustomCards[id]; !ok {
				if _, err := tx.ExecContext(ctx, `DELETE FROM custom_cards WHERE id = ?`, id); err != nil {
					return fmt.Errorf("remove custom card %q: %w", id, err)
				}
			}
		}
	}
	return nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func newNonce() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *DB) versionLocked() string { return fmt.Sprintf("%s.%d", s.nonce, s.rev) }

// Version identifies the current state. It changes on every save and on
// every restart or restore.
func (s *DB) Version() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.versionLocked()
}

// Get returns the deployment config from config.toml with the dashboard
// state from the database on top.
func (s *DB) Get() config.Config {
	c, _ := s.Snapshot()
	return c
}

// Snapshot returns Get() and the version it corresponds to.
func (s *DB) Snapshot() (config.Config, string) {
	base := s.base.Get()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.apply(base), s.versionLocked()
}

// Update changes the dashboard state: fn edits a copy of the merged
// config, which is validated and written in one transaction; only then is
// it made current. Changes fn makes to deployment settings are ignored.
//
// If expectVersion is not empty and differs from the current version,
// Update returns ErrConflict without calling fn.
func (s *DB) Update(ctx context.Context, expectVersion string, fn func(*config.Config) error) error {
	base := s.base.Get()
	s.mu.Lock()
	defer s.mu.Unlock()
	if expectVersion != "" && expectVersion != s.versionLocked() {
		return ErrConflict
	}
	next := s.state.apply(base)
	if err := fn(&next); err != nil {
		return err
	}
	next.Normalize()
	if err := next.Validate(); err != nil {
		return err
	}
	return s.commitLocked(ctx, stateOf(next))
}

func (s *DB) commitLocked(ctx context.Context, next State) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rev := s.rev + 1
	if err := writeState(ctx, tx, next, &s.state, rev); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save %s: %w", FileName, err)
	}
	s.state, s.rev = next, rev
	return nil
}

// Sync adds services listed in config.toml that the database doesn't
// have yet, so a link can still be added by hand ([services."router"]
// with a url). Existing entries are never changed by it. It reports how
// many were added.
func (s *DB) Sync(ctx context.Context) (int, error) {
	base := s.base.Get()
	base.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.Services = make(map[string]config.Service, len(s.state.Services))
	for k, v := range s.state.Services {
		next.Services[k] = v
	}
	added := 0
	for h, sv := range base.Services {
		if _, ok := next.Services[h]; !ok {
			next.Services[h] = sv
			added++
		}
	}
	if added == 0 {
		return 0, nil
	}
	return added, s.commitLocked(ctx, next)
}

// Close closes the database.
func (s *DB) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

// Backup is a consistent copy of the database in a temporary file. Close
// removes the file.
type Backup struct {
	*os.File
	Size int64
	name string
}

// Close closes and deletes the backup file.
func (b *Backup) Close() error {
	err := b.File.Close()
	if rerr := os.Remove(b.name); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && err == nil {
		err = rerr
	}
	return err
}

// Backup writes a snapshot of the live database with VACUUM INTO to a
// temporary file in the data directory and returns it open for reading.
// The caller must Close it, which deletes the file. On error nothing is
// left behind.
func (s *DB) Backup(ctx context.Context) (_ *Backup, err error) {
	f, err := os.CreateTemp(s.Dir(), ".backup-*.db")
	if err != nil {
		return nil, fmt.Errorf("create backup file: %w", err)
	}
	name := f.Name()
	f.Close()
	defer func() {
		if err != nil {
			_ = os.Remove(name)
		}
	}()

	// VACUUM INTO accepts an existing empty file. The path is bound as a
	// parameter, never spliced into the SQL text. The read lock keeps a
	// restore from swapping the file underneath; reads are served from
	// the cache meanwhile, and saves wait for the copy to finish.
	s.mu.RLock()
	_, err = s.db.ExecContext(ctx, `VACUUM INTO ?`, name)
	s.mu.RUnlock()
	if err != nil {
		return nil, fmt.Errorf("back up database: %w", err)
	}
	// A backup is a file people keep around; leave the password hash out.
	if err = stripAdmin(ctx, name); err != nil {
		return nil, fmt.Errorf("back up database: %w", err)
	}

	f, err = os.Open(name)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Backup{File: f, Size: fi.Size(), name: name}, nil
}

// stripAdmin removes the admin password from a backup copy, and vacuums
// so the deleted row doesn't linger in a free page.
func stripAdmin(ctx context.Context, path string) error {
	db, err := openSQL(path, false)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `DELETE FROM admin`); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `VACUUM`); err != nil {
		return err
	}
	return db.Close()
}

// hasColumn reports whether table has column. Both are constants chosen
// by this package, bound as parameters all the same.
func hasColumn(ctx context.Context, q querier, table, column string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx,
		`SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("read schema: %w", err)
	}
	return n > 0, nil
}
