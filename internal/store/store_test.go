package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/calendar"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

type fixedBase struct {
	mu  sync.Mutex
	cfg config.Config
}

func (b *fixedBase) Get() config.Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg.Clone()
}

func (b *fixedBase) set(fn func(*config.Config)) {
	b.mu.Lock()
	fn(&b.cfg)
	b.mu.Unlock()
}

func seedBase() *fixedBase {
	c := config.Default()
	c.Title = "From TOML"
	c.Defaults.GroupOrder = []string{"Media", "Home"}
	c.Services["plex.home.arpa"] = config.Service{Name: "Plex", Group: "Media", Order: 10, Icon: "plex"}
	c.Services["router"] = config.Service{Name: "Router", URL: "http://192.168.1.1"}
	return &fixedBase{cfg: c}
}

func openTest(t *testing.T, dir string, base Base) *DB {
	t.Helper()
	db, err := Open(context.Background(), filepath.Join(dir, FileName), base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestFirstRunImportAndPersistence(t *testing.T) {
	dir := t.TempDir()
	base := seedBase()
	db := openTest(t, dir, base)
	cfg, v1 := db.Snapshot()
	if cfg.Title != "From TOML" || cfg.Services["plex.home.arpa"].Name != "Plex" ||
		cfg.Services["router"].URL != "http://192.168.1.1" || len(cfg.Defaults.GroupOrder) != 2 {
		t.Fatalf("import: %+v", cfg)
	}
	// Deployment settings come from config.toml.
	if cfg.CaddyAdminURL != base.cfg.CaddyAdminURL {
		t.Fatal("deployment settings not merged")
	}

	err := db.Update(context.Background(), v1, func(c *config.Config) error {
		c.Title = "From DB"
		c.Defaults.GroupOrder = []string{"Home"}
		s := c.Services["plex.home.arpa"]
		s.Hidden = true
		c.Services["plex.home.arpa"] = s
		delete(c.Services, "router")
		c.Services["NAS.Lan"] = config.Service{Group: "Home", Order: 20, Description: "it's \"quoted\"; DROP TABLE services;--"}
		c.CaddyAdminURL = "http://saved:2019"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if db.Version() == v1 {
		t.Fatal("version unchanged after save")
	}
	if err := db.Update(context.Background(), v1, func(*config.Config) error { return nil }); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}

	// config.toml now says something else; the database wins, except
	// that hosts it doesn't know are added.
	base.set(func(c *config.Config) {
		c.Title = "Changed TOML"
		c.Services["new.lan"] = config.Service{Name: "New"}
	})
	db.Close()
	db2 := openTest(t, dir, base)
	cfg = db2.Get()
	if cfg.Title != "From DB" || !cfg.Services["plex.home.arpa"].Hidden || len(cfg.Defaults.GroupOrder) != 1 {
		t.Fatalf("not persisted: %+v", cfg)
	}
	if got := cfg.Services["nas.lan"].Description; !strings.Contains(got, "DROP TABLE") {
		t.Fatalf("host not normalized or text mangled: %+v", cfg.Services)
	}
	if cfg.Services["new.lan"].Name != "New" {
		t.Fatal("new config.toml service not added")
	}
	// "router" was deleted in the DB but is still in config.toml: it's back.
	if _, ok := cfg.Services["router"]; !ok {
		t.Fatal("config.toml service not re-added")
	}
	// The Caddy address is a dashboard setting now and outlives config.toml.
	if cfg.CaddyAdminURL != "http://saved:2019" {
		t.Fatalf("caddy address not persisted: %q", cfg.CaddyAdminURL)
	}
}

func TestUpdateValidationLeavesStateAlone(t *testing.T) {
	db := openTest(t, t.TempDir(), seedBase())
	before, v := db.Snapshot()
	err := db.Update(context.Background(), v, func(c *config.Config) error {
		c.Title = "half"
		c.Services["bad"] = config.Service{URL: "not a url"}
		return nil
	})
	if err == nil {
		t.Fatal("invalid URL accepted")
	}
	after, v2 := db.Snapshot()
	if after.Title != before.Title || v2 != v {
		t.Fatal("failed update changed state")
	}
}

func backupBytes(t *testing.T, db *DB) []byte {
	t.Helper()
	b, err := db.Backup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(b)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) != b.Size {
		t.Fatalf("size %d, read %d", b.Size, len(data))
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	return data
}

// leftovers lists temporary files in dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestBackupAndRestore(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	ctx := context.Background()
	if err := db.Update(ctx, "", func(c *config.Config) error { c.Title = "Before backup"; return nil }); err != nil {
		t.Fatal(err)
	}
	snap := backupBytes(t, db)
	if !bytes.HasPrefix(snap, []byte(sqliteHeader)) {
		t.Fatal("backup is not a SQLite file")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("backup left files behind: %v", l)
	}

	if err := db.Update(ctx, "", func(c *config.Config) error {
		c.Title = "After backup"
		delete(c.Services, "plex.home.arpa")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	v := db.Version()
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	cfg := db.Get()
	if cfg.Title != "Before backup" || cfg.Services["plex.home.arpa"].Name != "Plex" {
		t.Fatalf("restore: %+v", cfg)
	}
	if db.Version() == v {
		t.Fatal("version must change on restore so open editors reload")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName+".pre-restore")); err != nil {
		t.Fatal("previous database not kept")
	}
	if a, b := modeOf(t, db.Path()), modeOf(t, db.Path()+".pre-restore"); a != b {
		t.Errorf("restored file mode %v, previous %v", a, b)
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("restore left files behind: %v", l)
	}
	// The connection works after the swap, and changes persist.
	if err := db.Update(ctx, "", func(c *config.Config) error { c.Title = "After restore"; return nil }); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if got := openTest(t, dir, seedBase()).Get().Title; got != "After restore" {
		t.Fatalf("after reopen: %q", got)
	}
}

func TestRestoreRejects(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	ctx := context.Background()
	good := backupBytes(t, db)
	if err := db.Update(ctx, "", func(c *config.Config) error { c.Title = "Live"; return nil }); err != nil {
		t.Fatal(err)
	}
	live, _ := os.ReadFile(db.Path())

	// A plain SQLite database that isn't ours.
	other := filepath.Join(t.TempDir(), "other.db")
	odb, _ := sql.Open("sqlite", dsn(other, false))
	odb.Exec(`CREATE TABLE settings (x)`)
	odb.Close()
	otherBytes, _ := os.ReadFile(other)

	// Ours, but with bad data in it.
	badTitle := withSQL(t, good, `UPDATE settings SET title = ''`)
	badOrder := withSQL(t, good, `UPDATE settings SET group_order = 'nope'`)
	badURL := withSQL(t, good, `INSERT INTO services (host, url) VALUES ('x.lan', 'javascript-ish')`)
	future := withSQL(t, good, `PRAGMA user_version = 99`)
	noTable := withSQL(t, good, `DROP TABLE services`)

	// Damage a page past the header.
	corrupt := append([]byte(nil), good...)
	for i := 100; i < len(corrupt) && i < 4096*2; i++ {
		corrupt[i] ^= 0x5a
	}

	// Damage the last page only, so the file opens and the integrity
	// check is what notices. Two pages of data are needed for that.
	big := withSQL(t, good, `INSERT INTO services (host, description) WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 40) SELECT 'h' || i || '.lan', printf('%.500c', 'x') FROM n`)
	late := append([]byte(nil), big...)
	for i := len(late) - 3000; i < len(late)-8; i++ {
		late[i] ^= 0xff
	}

	cases := map[string][]byte{
		"late":      late,
		"empty":     {},
		"text":      []byte("hello, this is not a database at all"),
		"header":    []byte(sqliteHeader),
		"truncated": good[:len(good)/2],
		"corrupt":   corrupt,
		"other":     otherBytes,
		"title":     badTitle,
		"order":     badOrder,
		"url":       badURL,
		"future":    future,
		"notable":   noTable,
	}
	for name, data := range cases {
		err := db.Restore(ctx, bytes.NewReader(data))
		if !errors.Is(err, ErrInvalidBackup) {
			t.Errorf("%s: got %v", name, err)
		}
		if db.Get().Title != "Live" {
			t.Fatalf("%s: state changed", name)
		}
		if l := leftovers(t, dir); len(l) != 0 {
			t.Fatalf("%s: left files behind: %v", name, l)
		}
		if _, err := os.Stat(db.Path() + ".pre-restore"); err == nil {
			t.Fatalf("%s: live database was moved", name)
		}
	}
	if now, _ := os.ReadFile(db.Path()); !bytes.Equal(now, live) {
		t.Fatal("live database file changed")
	}
}

// withSQL returns a copy of a database file with stmt applied.
func withSQL(t *testing.T, data []byte, stmt string) []byte {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.db")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn(p, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
	db.Close()
	out, _ := os.ReadFile(p)
	return out
}

func TestRestoreDropsExtraSchema(t *testing.T) {
	db := openTest(t, t.TempDir(), seedBase())
	ctx := context.Background()
	// A trigger in the upload must not come along into the live database.
	evil := withSQL(t, backupBytes(t, db),
		`CREATE TRIGGER t AFTER UPDATE ON settings BEGIN DELETE FROM services; END`)
	if err := db.Restore(ctx, bytes.NewReader(evil)); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, "", func(c *config.Config) error { c.Title = "x"; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(db.Get().Services) == 0 {
		t.Fatal("trigger from the backup ran")
	}
	var n int
	db.db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type = 'trigger'`).Scan(&n)
	if n != 0 {
		t.Fatal("trigger copied into the live database")
	}
}

func TestPathsWithSpecialCharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a dir?with#odd%chars'")
	db := openTest(t, dir, seedBase())
	snap := backupBytes(t, db)
	if err := db.Restore(context.Background(), bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Fatal("database not at the expected path")
	}
}

func TestConcurrentBackupsAndSaves(t *testing.T) {
	db := openTest(t, t.TempDir(), seedBase())
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			b, err := db.Backup(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, b)
			b.Close()
		}()
		go func(i int) {
			defer wg.Done()
			if err := db.Update(ctx, "", func(c *config.Config) error {
				c.Services["svc.lan"] = config.Service{Order: i}
				return nil
			}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if l := leftovers(t, db.Dir()); len(l) != 0 {
		t.Fatalf("left files behind: %v", l)
	}
}

func modeOf(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

const (
	hashA = "$2a$10$aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB = "$2a$10$bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestAdminPassword(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if db.AdminHash() != "" {
		t.Fatal("new database has a password")
	}
	if err := db.SetupAdmin(ctx, "plain text"); err == nil {
		t.Fatal("non-bcrypt value accepted")
	}

	// Only one of many concurrent setups wins.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := db.SetupAdmin(ctx, hashA)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				wins++
			} else if !errors.Is(err, ErrAdminExists) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins != 1 || db.AdminHash() != hashA {
		t.Fatalf("wins %d, hash %q", wins, db.AdminHash())
	}

	// Backups leave the hash out, even in free pages.
	snap := backupBytes(t, db)
	if bytes.Contains(snap, []byte(hashA)) {
		t.Fatal("backup contains the password hash")
	}

	// Change the password, then restore the backup: the new one stays.
	if err := db.SetAdminHash(ctx, hashB); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if db.AdminHash() != hashB {
		t.Fatalf("restore changed the password to %q", db.AdminHash())
	}
	db.Close()
	if h := openTest(t, dir, seedBase()).AdminHash(); h != hashB {
		t.Fatalf("after reopen: %q", h)
	}
}

func TestRestoreIgnoresPasswordInUpload(t *testing.T) {
	ctx := context.Background()
	db := openTest(t, t.TempDir(), seedBase())
	if err := db.SetupAdmin(ctx, hashA); err != nil {
		t.Fatal(err)
	}
	// A crafted backup with someone else's password in it.
	evil := withSQL(t, backupBytes(t, db), `INSERT INTO admin VALUES (1, '`+hashB+`', 0)`)
	if err := db.Restore(ctx, bytes.NewReader(evil)); err != nil {
		t.Fatal(err)
	}
	var stored string
	db.db.QueryRow(`SELECT password_hash FROM admin`).Scan(&stored)
	if db.AdminHash() != hashA || stored != hashA {
		t.Fatalf("password taken from the upload: cache %q, file %q", db.AdminHash(), stored)
	}
}

// v4 turns a backup into one from schema version 4 (the CSS theme in
// base_theme, with "classic" for the default, and no snow setting), v3
// before themes and card animations, v2 before enable_rive, v1 before the
// Caddy address.
// v12 turns a current database into a schema version 12 one (no Big
// Screen).
func v12(t *testing.T, data []byte) []byte {
	t.Helper()
	for _, stmt := range []string{
		`DROP TABLE big_screen_settings`,
		`PRAGMA user_version = 12`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

// v11 turns a current database into a schema version 11 one (no Tabs
// add-on).
func v11(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v12(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings DROP COLUMN tabs_enabled`,
		`ALTER TABLE settings DROP COLUMN default_caddy_tab`,
		`ALTER TABLE services DROP COLUMN tab_id`,
		`ALTER TABLE custom_cards DROP COLUMN tab_id`,
		`DROP TABLE tabs`,
		`PRAGMA user_version = 11`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

// v10 turns a current database into a schema version 10 one (no
// Linkding search).
func v10(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v11(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings DROP COLUMN linkding_enabled`,
		`ALTER TABLE settings DROP COLUMN linkding_url`,
		`ALTER TABLE settings DROP COLUMN linkding_token`,
		`ALTER TABLE settings DROP COLUMN linkding_name`,
		`PRAGMA user_version = 10`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

// v9 turns a current database into a schema version 9 one (no calendar
// sync).
func v9(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v10(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings DROP COLUMN addon_calendar_sync_enabled`,
		`ALTER TABLE settings DROP COLUMN addon_calendar_url`,
		`ALTER TABLE settings DROP COLUMN addon_calendar_api_key`,
		`PRAGMA user_version = 9`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

// v8 turns a current database into a schema version 8 one (no playback
// modes).
func v8(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v9(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings DROP COLUMN rive_loop`,
		`ALTER TABLE services DROP COLUMN rive_loop`,
		`ALTER TABLE services DROP COLUMN rive_enabled`,
		`ALTER TABLE services DROP COLUMN rive_state`,
		`ALTER TABLE custom_cards DROP COLUMN rive_asset`,
		`ALTER TABLE custom_cards DROP COLUMN rive_loop`,
		`ALTER TABLE custom_cards DROP COLUMN rive_enabled`,
		`ALTER TABLE custom_cards DROP COLUMN rive_state`,
		`PRAGMA user_version = 8`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

// v7 turns a current database into a schema version 7 one (no custom
// cards).
func v7(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v8(t, data)
	for _, stmt := range []string{`DROP TABLE custom_cards`, `PRAGMA user_version = 7`} {
		data = withSQL(t, data, stmt)
	}
	return data
}

// v6 turns a current database into a schema version 6 one (no Donetick).
func v6(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v7(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings DROP COLUMN addon_donetick_enabled`,
		`ALTER TABLE settings DROP COLUMN addon_donetick_url`,
		`ALTER TABLE settings DROP COLUMN addon_donetick_token`,
		`PRAGMA user_version = 6`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

// v5 turns a current database into a schema version 5 one (no add-ons).
func v5(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v6(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings DROP COLUMN addon_clock_enabled`,
		`ALTER TABLE settings DROP COLUMN addon_clock_format`,
		`PRAGMA user_version = 5`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

func v4(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v5(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings ADD COLUMN base_theme TEXT NOT NULL DEFAULT 'classic'`,
		`UPDATE settings SET base_theme = CASE theme WHEN 'default' THEN 'classic' ELSE theme END`,
		`ALTER TABLE settings DROP COLUMN theme`,
		`ALTER TABLE settings DROP COLUMN snow_enabled`,
		`PRAGMA user_version = 4`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

func v3(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v4(t, data)
	for _, stmt := range []string{
		`ALTER TABLE settings DROP COLUMN base_theme`,
		`ALTER TABLE settings DROP COLUMN rive_theme`,
		`ALTER TABLE services DROP COLUMN rive_asset`,
		`ALTER TABLE services DROP COLUMN rive_trigger`,
		`PRAGMA user_version = 3`,
	} {
		data = withSQL(t, data, stmt)
	}
	return data
}

func v2(t *testing.T, data []byte) []byte {
	t.Helper()
	data = withSQL(t, v3(t, data), `ALTER TABLE settings DROP COLUMN enable_rive`)
	return withSQL(t, data, `PRAGMA user_version = 2`)
}

func v1(t *testing.T, data []byte) []byte {
	t.Helper()
	data = v2(t, data)
	data = withSQL(t, data, `ALTER TABLE settings DROP COLUMN caddy_admin_url`)
	data = withSQL(t, data, `ALTER TABLE settings DROP COLUMN caddy_admin_url_seed`)
	return withSQL(t, data, `PRAGMA user_version = 1`)
}

func TestCaddyAdminURLSeedAndSave(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())

	// First start: the seed (flag, env or config.toml) is applied.
	if ok, err := db.SeedCaddyAdminURL(ctx, "http://caddy:2019/"); !ok || err != nil {
		t.Fatalf("first seed: %v %v", ok, err)
	}
	if got := db.Get().CaddyAdminURL; got != "http://caddy:2019" {
		t.Fatalf("seeded %q", got)
	}
	if _, err := db.SeedCaddyAdminURL(ctx, "gopher://x"); err == nil {
		t.Fatal("invalid seed accepted")
	}

	// Saved in the Admin panel, then a restart with the same seed: kept.
	if got, err := db.SetCaddyAdminURL(ctx, " unix:/run/caddy/admin.sock "); err != nil || got != "unix:///run/caddy/admin.sock" {
		t.Fatalf("save: %q %v", got, err)
	}
	if _, err := db.SetCaddyAdminURL(ctx, "ftp://nope"); err == nil {
		t.Fatal("bad address saved")
	}
	db.Close()
	db = openTest(t, dir, seedBase())
	if ok, _ := db.SeedCaddyAdminURL(ctx, "http://caddy:2019"); ok {
		t.Fatal("unchanged seed overwrote the saved address")
	}
	if got := db.Get().CaddyAdminURL; got != "unix:///run/caddy/admin.sock" {
		t.Fatalf("after restart: %q", got)
	}

	// The operator changes the env var: that wins once.
	if ok, _ := db.SeedCaddyAdminURL(ctx, "http://other:2019"); !ok || db.Get().CaddyAdminURL != "http://other:2019" {
		t.Fatalf("changed seed not applied: %q", db.Get().CaddyAdminURL)
	}

	// A backup restores its address; the seed stays, so the next start
	// doesn't undo the restore.
	if _, err := db.SetCaddyAdminURL(ctx, "http://from-backup:2019"); err != nil {
		t.Fatal(err)
	}
	snap := backupBytes(t, db)
	db.SetCaddyAdminURL(ctx, "http://later:2019")
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().CaddyAdminURL; got != "http://from-backup:2019" {
		t.Fatalf("restored address %q", got)
	}
	if ok, _ := db.SeedCaddyAdminURL(ctx, "http://other:2019"); ok {
		t.Fatal("restore reset the seed")
	}

	// An old (v1) backup has no address: the current one is kept.
	if err := db.Restore(ctx, bytes.NewReader(v1(t, snap))); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().CaddyAdminURL; got != "http://from-backup:2019" {
		t.Fatalf("after v1 restore: %q", got)
	}
}

func TestUpgradeFromSchema1(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	db.Update(context.Background(), "", func(c *config.Config) error { c.Title = "Old install"; return nil })
	old := v1(t, backupBytes(t, db))
	db.Close()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	if db.Get().Title != "Old install" {
		t.Fatal("data lost in upgrade")
	}
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if ver != schemaVersion {
		t.Fatalf("user_version %d", ver)
	}
	if ok, err := db.SeedCaddyAdminURL(context.Background(), "http://caddy:2019"); !ok || err != nil {
		t.Fatalf("seed after upgrade: %v %v", ok, err)
	}
}

func setRive(t *testing.T, db *DB, on bool) {
	t.Helper()
	if err := db.Update(context.Background(), "", func(c *config.Config) error { c.EnableRive = on; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestEnableRive(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if db.Get().EnableRive {
		t.Fatal("animations are on by default")
	}

	// Saved, and kept across a restart.
	setRive(t, db, true)
	db.Close()
	db = openTest(t, dir, seedBase())
	if !db.Get().EnableRive {
		t.Fatal("enable_rive lost on restart")
	}
	var col int
	db.db.QueryRow(`SELECT enable_rive FROM settings`).Scan(&col)
	if col != 1 {
		t.Fatalf("enable_rive column = %d", col)
	}

	// A backup carries it, both ways.
	on := backupBytes(t, db)
	setRive(t, db, false)
	off := backupBytes(t, db)
	if err := db.Restore(ctx, bytes.NewReader(on)); err != nil {
		t.Fatal(err)
	}
	if !db.Get().EnableRive {
		t.Fatal("restore didn't turn animations on")
	}
	if err := db.Restore(ctx, bytes.NewReader(off)); err != nil {
		t.Fatal(err)
	}
	if db.Get().EnableRive {
		t.Fatal("restore didn't turn animations off")
	}

	// Backups from before the setting existed keep the current value.
	for name, old := range map[string][]byte{"v1": v1(t, on), "v2": v2(t, on)} {
		for _, current := range []bool{true, false} {
			setRive(t, db, current)
			if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if db.Get().EnableRive != current {
				t.Fatalf("%s backup changed enable_rive from %v", name, current)
			}
		}
	}
}

func TestUpgradeFromSchema2(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	db.Update(context.Background(), "", func(c *config.Config) error { c.Title = "Before animations"; return nil })
	if _, err := db.SetCaddyAdminURL(context.Background(), "http://kept:2019"); err != nil {
		t.Fatal(err)
	}
	old := v2(t, backupBytes(t, db))
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	if c := db.Get(); c.Title != "Before animations" || c.CaddyAdminURL != "http://kept:2019" || c.EnableRive {
		t.Fatalf("after upgrade: %+v", c)
	}
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if ver != schemaVersion {
		t.Fatalf("user_version %d", ver)
	}
	setRive(t, db, true)
	if !db.Get().EnableRive {
		t.Fatal("can't turn animations on after upgrade")
	}
}

func TestThemesAndCardAnimations(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if c := db.Get(); c.Theme != "default" || c.RiveTheme != "default" || c.SnowEnabled != nil {
		t.Fatalf("defaults: %q %q %v", c.Theme, c.RiveTheme, c.SnowEnabled)
	}
	set := func(base, pack, movies, trigger string) {
		t.Helper()
		err := db.Update(ctx, "", func(c *config.Config) error {
			c.Theme, c.RiveTheme = base, pack
			sv := c.Services["plex.home.arpa"]
			sv.RiveAsset, sv.RiveTrigger = movies, trigger
			c.Services["plex.home.arpa"] = sv
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	set("halloween", "halloween", "movie-watcher.riv", "always")

	// Kept across a restart, in the columns the task names.
	db.Close()
	db = openTest(t, dir, seedBase())
	c := db.Get()
	if c.Theme != "halloween" || c.RiveTheme != "halloween" ||
		c.Services["plex.home.arpa"].RiveAsset != "movie-watcher.riv" || c.Services["plex.home.arpa"].RiveTrigger != "always" {
		t.Fatalf("after restart: %+v", c)
	}
	var base, pack, asset, trigger string
	db.db.QueryRow(`SELECT theme, rive_theme FROM settings`).Scan(&base, &pack)
	db.db.QueryRow(`SELECT rive_asset, rive_trigger FROM services WHERE host = 'plex.home.arpa'`).Scan(&asset, &trigger)
	if base != "halloween" || pack != "halloween" || asset != "movie-watcher.riv" || trigger != "always" {
		t.Fatalf("columns: %q %q %q %q", base, pack, asset, trigger)
	}
	// A card without a trigger is stored as "hover".
	db.db.QueryRow(`SELECT rive_trigger FROM services WHERE host = 'router'`).Scan(&trigger)
	if trigger != "hover" {
		t.Fatalf("default trigger %q", trigger)
	}

	// Backups carry everything.
	snap := backupBytes(t, db)
	set("default", "none", "", "hover")
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	c = db.Get()
	if c.Theme != "halloween" || c.RiveTheme != "halloween" || c.Services["plex.home.arpa"].RiveAsset != "movie-watcher.riv" {
		t.Fatalf("after restore: %q %q %+v", c.Theme, c.RiveTheme, c.Services["plex.home.arpa"])
	}

	// A backup from before themes keeps the current themes and the current
	// cards' animations.
	old := v3(t, snap)
	set("default", "none", "custom:mine.riv", "focus")
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	c = db.Get()
	if c.Theme != "default" || c.RiveTheme != "none" || c.Services["plex.home.arpa"].RiveAsset != "custom:mine.riv" || c.Services["plex.home.arpa"].RiveTrigger != "focus" {
		t.Fatalf("after v3 restore: %q %q %+v", c.Theme, c.RiveTheme, c.Services["plex.home.arpa"])
	}

	// Unknown values are refused, in saves and in backups.
	for _, bad := range []string{"../etc", "Neon", "a/b", `a\b`, "..", strings.Repeat("x", 41)} {
		if err := db.Update(ctx, "", func(c *config.Config) error { c.Theme = bad; return nil }); err == nil {
			t.Errorf("theme %q saved", bad)
		}
	}
	bad := withSQL(t, snap, `UPDATE services SET rive_asset = '../../etc/passwd' WHERE host = 'plex.home.arpa'`)
	if err := db.Restore(ctx, bytes.NewReader(bad)); !errors.Is(err, ErrInvalidBackup) {
		t.Errorf("backup with a path as rive_asset: %v", err)
	}
}

func TestUpgradeFromSchema3(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	setRive(t, db, true)
	old := v3(t, backupBytes(t, db))
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	c := db.Get()
	if !c.EnableRive || c.Theme != "default" || c.RiveTheme != "default" {
		t.Fatalf("after upgrade: %v %q %q", c.EnableRive, c.Theme, c.RiveTheme)
	}
	var trigger string
	db.db.QueryRow(`SELECT rive_trigger FROM services LIMIT 1`).Scan(&trigger)
	if trigger != "hover" {
		t.Fatalf("migrated trigger %q", trigger)
	}
}

func setThemeSnow(t *testing.T, db *DB, theme string, snow *bool) {
	t.Helper()
	if err := db.Update(context.Background(), "", func(c *config.Config) error {
		c.Theme, c.SnowEnabled = theme, snow
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestThemeAndSnow(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())

	// NULL follows the theme; true and false are kept as such.
	for _, snow := range []*bool{nil, boolPtr(false), boolPtr(true)} {
		setThemeSnow(t, db, "christmas", snow)
		db.Close()
		db = openTest(t, dir, seedBase())
		c := db.Get()
		var col sql.NullBool
		var theme string
		db.db.QueryRow(`SELECT theme, snow_enabled FROM settings`).Scan(&theme, &col)
		if c.Theme != "christmas" || theme != "christmas" || (c.SnowEnabled == nil) != (snow == nil) ||
			(snow != nil && (*c.SnowEnabled != *snow || !col.Valid || col.Bool != *snow)) || (snow == nil && col.Valid) {
			t.Fatalf("snow %v: got %q %v, column %v", snow, c.Theme, c.SnowEnabled, col)
		}
	}

	// Backups carry both.
	snap := backupBytes(t, db)
	setThemeSnow(t, db, "default", boolPtr(false))
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if c := db.Get(); c.Theme != "christmas" || c.SnowEnabled == nil || !*c.SnowEnabled {
		t.Fatalf("after restore: %q %v", c.Theme, c.SnowEnabled)
	}

	// A version 4 backup: its theme ("classic" means "default"); the
	// current snow setting stays.
	setThemeSnow(t, db, "halloween", nil)
	old := v4(t, backupBytes(t, db))
	setThemeSnow(t, db, "christmas", boolPtr(false))
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	if c := db.Get(); c.Theme != "halloween" || c.SnowEnabled == nil || *c.SnowEnabled {
		t.Fatalf("after v4 restore: %q %v", c.Theme, c.SnowEnabled)
	}
	setThemeSnow(t, db, "default", nil)
	old = v4(t, backupBytes(t, db))
	setThemeSnow(t, db, "christmas", nil)
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	if c := db.Get(); c.Theme != "default" {
		t.Fatalf("classic not mapped to default: %q", c.Theme)
	}
}

func TestUpgradeFromSchema4(t *testing.T) {
	for _, c := range []struct{ theme, want string }{{"default", "default"}, {"halloween", "halloween"}} {
		dir := t.TempDir()
		db := openTest(t, dir, seedBase())
		setThemeSnow(t, db, c.theme, nil)
		old := v4(t, backupBytes(t, db))
		db.Close()
		if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
			t.Fatal(err)
		}
		db = openTest(t, dir, seedBase())
		var ver int
		db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
		if got := db.Get(); got.Theme != c.want || got.SnowEnabled != nil || ver != schemaVersion {
			t.Fatalf("%s: after upgrade %q %v v%d", c.theme, got.Theme, got.SnowEnabled, ver)
		}
		// Saving works on the upgraded file, which keeps the old column.
		setThemeSnow(t, db, "christmas", boolPtr(true))
		db.Close()
		db = openTest(t, dir, seedBase())
		if got := db.Get(); got.Theme != "christmas" || got.SnowEnabled == nil || !*got.SnowEnabled {
			t.Fatalf("%s: save after upgrade: %q %v", c.theme, got.Theme, got.SnowEnabled)
		}
		db.Close()
	}
}

func setAddons(t *testing.T, db *DB, a config.Addons) {
	t.Helper()
	if err := db.Update(context.Background(), "", func(c *config.Config) error {
		c.Addons = a
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAddons(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if a := db.Get().Addons; a.ClockEnabled || a.ClockFormat != config.ClockAuto {
		t.Fatalf("defaults: %+v", a)
	}

	// Kept across restarts.
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockEnabled: true, ClockFormat: config.Clock24h})
	db.Close()
	db = openTest(t, dir, seedBase())
	var on bool
	var format string
	db.db.QueryRow(`SELECT addon_clock_enabled, addon_clock_format FROM settings`).Scan(&on, &format)
	if a := db.Get().Addons; !a.ClockEnabled || a.ClockFormat != "24h" || !on || format != "24h" {
		t.Fatalf("after restart: %+v (%v %q)", a, on, format)
	}

	// Backups carry them.
	snap := backupBytes(t, db)
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockFormat: config.Clock12h})
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if a := db.Get().Addons; !a.ClockEnabled || a.ClockFormat != "24h" {
		t.Fatalf("after restore: %+v", a)
	}

	// A version 5 backup has none: the current ones stay.
	old := v5(t, backupBytes(t, db))
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockEnabled: true, ClockFormat: config.Clock12h})
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	if a := db.Get().Addons; !a.ClockEnabled || a.ClockFormat != "12h" {
		t.Fatalf("after v5 restore: %+v", a)
	}

	// A bad stored format reads as auto.
	db.db.Exec(`UPDATE settings SET addon_clock_format = 'sundial'`)
	db.Close()
	db = openTest(t, dir, seedBase())
	if a := db.Get().Addons; a.ClockFormat != config.ClockAuto {
		t.Fatalf("bad format: %+v", a)
	}
}

func TestUpgradeFromSchema5(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	setThemeSnow(t, db, "christmas", boolPtr(false))
	old := v5(t, backupBytes(t, db))
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	got := db.Get()
	if ver != schemaVersion || got.Theme != "christmas" || got.SnowEnabled == nil || *got.SnowEnabled ||
		got.Addons.ClockEnabled || got.Addons.ClockFormat != config.ClockAuto {
		t.Fatalf("after upgrade: v%d %q %v %+v", ver, got.Theme, got.SnowEnabled, got.Addons)
	}
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockEnabled: true, ClockFormat: config.Clock12h})
	db.Close()
	db = openTest(t, dir, seedBase())
	if a := db.Get().Addons; !a.ClockEnabled || a.ClockFormat != "12h" {
		t.Fatalf("save after upgrade: %+v", a)
	}
}

func TestDonetickSettings(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if a := db.Get().Addons; a.DonetickEnabled || a.DonetickURL != "" || a.DonetickToken != "" {
		t.Fatalf("defaults: %v", a)
	}
	dt := config.Addons{LinkdingName: config.DefaultLinkdingName, ClockFormat: config.ClockAuto, DonetickEnabled: true, DonetickURL: "http://donetick:2021", DonetickToken: "tok-1"}
	setAddons(t, db, dt)
	db.Close()
	db = openTest(t, dir, seedBase())
	if a := db.Get().Addons; a != dt {
		t.Fatalf("after restart: %v", a)
	}
	if s := fmt.Sprintf("%v %+v %#v", dt, dt, dt); strings.Contains(s, "tok-1") {
		t.Fatalf("token printed: %s", s)
	}

	// Backups carry them (VACUUM INTO copies the row as is).
	snap := backupBytes(t, db)
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockFormat: config.ClockAuto})
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if a := db.Get().Addons; a != dt {
		t.Fatalf("after restore: %v", a)
	}

	// A version 6 backup has no Donetick settings: the current ones stay,
	// while its clock setting is restored.
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockEnabled: true, ClockFormat: config.Clock24h})
	old := v6(t, backupBytes(t, db))
	setAddons(t, db, dt)
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	want := dt
	want.ClockEnabled, want.ClockFormat = true, config.Clock24h
	if a := db.Get().Addons; a != want {
		t.Fatalf("after v6 restore: %v", a)
	}
}

func TestCalendarSettings(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if a := db.Get().Addons; a.CalendarSyncEnabled || a.CalendarURL != "" || a.CalendarAPIKey != "" {
		t.Fatalf("defaults: %v", a)
	}
	cal := config.Addons{LinkdingName: config.DefaultLinkdingName, ClockEnabled: true, ClockFormat: config.ClockAuto, CalendarSyncEnabled: true,
		CalendarURL: "https://cal.example", CalendarAPIKey: "bcal_ro_secret"}
	setAddons(t, db, cal)
	db.Close()
	db = openTest(t, dir, seedBase())
	if a := db.Get().Addons; a != cal {
		t.Fatalf("after restart: %v", a)
	}
	if s := fmt.Sprintf("%v %+v %#v", cal, cal, cal); strings.Contains(s, "bcal_ro_secret") {
		t.Fatalf("key printed: %s", s)
	}

	snap := backupBytes(t, db)
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockFormat: config.ClockAuto})
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if a := db.Get().Addons; a != cal {
		t.Fatalf("after restore: %v", a)
	}

	// A version 9 backup has no calendar settings: the current ones stay.
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockFormat: config.Clock24h})
	old := v9(t, backupBytes(t, db))
	setAddons(t, db, cal)
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	want := cal
	want.ClockEnabled, want.ClockFormat = false, config.Clock24h
	if a := db.Get().Addons; a != want {
		t.Fatalf("after v9 restore: %v", a)
	}

	// Upgrading a version 9 file adds the columns, off.
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if a := db.Get().Addons; ver != schemaVersion || a.CalendarSyncEnabled || a.CalendarURL != "" || a.ClockFormat != config.Clock24h {
		t.Fatalf("after upgrade: v%d %v", ver, a)
	}
}

func TestLinkdingSettings(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if a := db.Get().Addons; a.LinkdingEnabled || a.LinkdingURL != "" || a.LinkdingToken != "" || a.LinkdingName != "Linkding" {
		t.Fatalf("defaults: %v", a)
	}
	ld := config.Addons{ClockFormat: config.ClockAuto, LinkdingEnabled: true, LinkdingURL: "https://ld.example",
		LinkdingToken: "ld-secret-token", LinkdingName: "Bookmarks"}
	setAddons(t, db, ld)
	db.Close()
	db = openTest(t, dir, seedBase())
	if a := db.Get().Addons; a != ld {
		t.Fatalf("after restart: %v", a)
	}
	if s := fmt.Sprintf("%v %+v %#v", ld, ld, ld); strings.Contains(s, "ld-secret-token") {
		t.Fatalf("token printed: %s", s)
	}
	snap := backupBytes(t, db)
	setAddons(t, db, config.Addons{ClockFormat: config.ClockAuto, LinkdingName: "Linkding"})
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if a := db.Get().Addons; a != ld {
		t.Fatalf("after restore: %v", a)
	}
	// A version 10 backup has no Linkding settings: the current ones stay.
	old := v10(t, backupBytes(t, db))
	setAddons(t, db, ld)
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	if a := db.Get().Addons; a != ld {
		t.Fatalf("after v10 restore: %v", a)
	}
	// Upgrading a version 10 file adds the columns: off, named Linkding.
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if a := db.Get().Addons; ver != schemaVersion || a.LinkdingEnabled || a.LinkdingToken != "" || a.LinkdingName != "Linkding" {
		t.Fatalf("after upgrade: v%d %v", ver, a)
	}
}

func TestUpgradeFromSchema6(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockEnabled: true, ClockFormat: config.Clock12h})
	old := v6(t, backupBytes(t, db))
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	a := db.Get().Addons
	if ver != schemaVersion || !a.ClockEnabled || a.ClockFormat != "12h" || a.DonetickEnabled || a.DonetickURL != "" || a.DonetickToken != "" {
		t.Fatalf("after upgrade: v%d %v", ver, a)
	}
	a.DonetickEnabled, a.DonetickURL, a.DonetickToken = true, "https://d.example", "t"
	setAddons(t, db, a)
	db.Close()
	db = openTest(t, dir, seedBase())
	if got := db.Get().Addons; got != a {
		t.Fatalf("save after upgrade: %v", got)
	}
}

func setCards(t *testing.T, db *DB, cards map[string]config.CustomCard) {
	t.Helper()
	if err := db.Update(context.Background(), "", func(c *config.Config) error {
		c.CustomCards = cards
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCustomCards(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	if n := len(db.Get().CustomCards); n != 0 {
		t.Fatalf("new database has %d custom cards", n)
	}
	services := db.Get().Services
	blog := config.CustomCard{Title: "My Blog", URL: "https://blog.example.com/", Group: "Reading", Icon: "/icons/blog-0123456789ab.png", Description: "Posts", Order: 10}
	notes := config.CustomCard{Title: "Notes", URL: "http://notes.lan", Hidden: true}
	setCards(t, db, map[string]config.CustomCard{"my-blog": blog, "notes": notes})

	// Saved in their own table; services untouched.
	var n int
	db.db.QueryRow(`SELECT count(*) FROM custom_cards`).Scan(&n)
	if n != 2 {
		t.Fatalf("custom_cards has %d rows", n)
	}
	var title, url, group, icon, desc string
	var order, hidden int
	if err := db.db.QueryRow(`SELECT title, url, group_name, icon, description, sort_order, hidden FROM custom_cards WHERE id = 'notes'`).
		Scan(&title, &url, &group, &icon, &desc, &order, &hidden); err != nil || title != "Notes" || hidden != 1 || group != "" {
		t.Fatalf("row: %v %q %q %d", err, title, group, hidden)
	}
	if got := db.Get().Services; len(got) != len(services) {
		t.Fatalf("services changed: %v", got)
	}

	// Survives a restart.
	db.Close()
	db = openTest(t, dir, seedBase())
	got := db.Get().CustomCards
	if got["my-blog"] != blog || got["notes"] != notes {
		t.Fatalf("after reopen: %+v", got)
	}

	// Backup and restore carry them.
	data := backupBytes(t, db)
	setCards(t, db, map[string]config.CustomCard{})
	db.db.QueryRow(`SELECT count(*) FROM custom_cards`).Scan(&n)
	if n != 0 {
		t.Fatalf("deleted cards left %d rows", n)
	}
	if err := db.Restore(context.Background(), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().CustomCards; got["my-blog"] != blog || len(got) != 2 {
		t.Fatalf("after restore: %+v", got)
	}

	// A backup from before custom cards keeps the current ones.
	old := v7(t, backupBytes(t, db))
	setCards(t, db, map[string]config.CustomCard{"notes": notes})
	if err := db.Restore(context.Background(), bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().CustomCards; len(got) != 1 || got["notes"] != notes {
		t.Fatalf("old backup restore: %+v", got)
	}

	// Bad cards are refused, by Update and in an uploaded backup.
	for _, bad := range []config.CustomCard{
		{Title: "", URL: "https://x.example"},
		{Title: "X", URL: "javascript:alert(1)"},
		{Title: "X", URL: "data:text/html,hi"},
		{Title: "X", URL: "https://x.example", Icon: "../etc"},
	} {
		err := db.Update(context.Background(), "", func(c *config.Config) error {
			c.CustomCards["bad"] = bad
			return nil
		})
		if err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	evil := withSQL(t, backupBytes(t, db), `INSERT INTO custom_cards (id, title, url) VALUES ('evil', 'Evil', 'javascript:alert(1)')`)
	if err := db.Restore(context.Background(), bytes.NewReader(evil)); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("restore with a javascript: card: %v", err)
	}
}

func TestUpgradeFromSchema7(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	setAddons(t, db, config.Addons{LinkdingName: config.DefaultLinkdingName, ClockEnabled: true, ClockFormat: config.Clock24h})
	old := v7(t, backupBytes(t, db))
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if ver != schemaVersion || len(db.Get().CustomCards) != 0 || !db.Get().Addons.ClockEnabled {
		t.Fatalf("after upgrade: v%d %+v", ver, db.Get().CustomCards)
	}
	card := config.CustomCard{Title: "Blog", URL: "https://blog.example"}
	setCards(t, db, map[string]config.CustomCard{"blog": card})
	db.Close()
	db = openTest(t, dir, seedBase())
	if got := db.Get().CustomCards["blog"]; got != card {
		t.Fatalf("save after upgrade: %+v", got)
	}
}

func TestRivePlayback(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	if db.Get().RiveLoop != "" {
		t.Fatal("new database should follow the theme")
	}
	blog := config.CustomCard{Title: "Blog", URL: "https://blog.example", RiveAsset: "custom:blog.riv", RiveLoop: "always", RiveState: "Main"}
	err := db.Update(context.Background(), "", func(c *config.Config) error {
		c.RiveLoop = config.RiveLoopHover
		p := c.Services["plex.home.arpa"]
		p.SetRive(config.CardRive{Asset: "movie-watcher.riv", Loop: "focus", Disabled: true, State: "card 2"})
		c.Services["plex.home.arpa"] = p
		c.CustomCards = map[string]config.CustomCard{"blog": blog}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var enabled int
	var loop, state string
	db.db.QueryRow(`SELECT rive_loop, rive_enabled, rive_state FROM services WHERE host = 'plex.home.arpa'`).Scan(&loop, &enabled, &state)
	if loop != "focus" || enabled != 0 || state != "card 2" {
		t.Fatalf("services row: %q %d %q", loop, enabled, state)
	}
	db.Close()
	db = openTest(t, dir, seedBase())
	cfg := db.Get()
	if r := cfg.Services["plex.home.arpa"].Rive(); cfg.RiveLoop != "hover" || r.Loop != "focus" || !r.Disabled || r.State != "card 2" {
		t.Fatalf("after reopen: %q %+v", cfg.RiveLoop, r)
	}
	if cfg.CustomCards["blog"] != blog {
		t.Fatalf("custom card: %+v", cfg.CustomCards["blog"])
	}

	// A version 8 backup has no playback settings: the theme-level one
	// stays as it is now, and cards take their old trigger.
	old := v8(t, backupBytes(t, db))
	err = db.Update(context.Background(), "", func(c *config.Config) error {
		c.RiveLoop = config.RiveLoopDisabled
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(context.Background(), bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	cfg = db.Get()
	if r := cfg.Services["plex.home.arpa"].Rive(); cfg.RiveLoop != "disabled" || r.Disabled || r.Loop != "hover" || r.State != "" {
		t.Fatalf("v8 restore: %q %+v", cfg.RiveLoop, r)
	}
	if c := cfg.CustomCards["blog"]; c.RiveAsset != "" || c.Title != "Blog" {
		t.Fatalf("v8 restore card: %+v", c)
	}
}

func TestUpgradeFromSchema8(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	err := db.Update(context.Background(), "", func(c *config.Config) error {
		c.Services["a.lan"] = config.Service{RiveAsset: "movie-watcher.riv", RiveTrigger: "always"}
		c.Services["b.lan"] = config.Service{RiveAsset: "movie-watcher.riv", RiveTrigger: "hover"}
		c.Services["c.lan"] = config.Service{RiveTrigger: "focus"} // no animation
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	old := v8(t, backupBytes(t, db))
	// The v8 helper drops rive_loop; put the pre-v9 trigger values back.
	old = withSQL(t, old, `UPDATE services SET rive_trigger = 'always' WHERE host = 'a.lan'`)
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	got := map[string]string{}
	rows, _ := db.db.Query(`SELECT host, rive_loop FROM services WHERE host IN ('a.lan', 'b.lan', 'c.lan')`)
	for rows.Next() {
		var h, l string
		rows.Scan(&h, &l)
		got[h] = l
	}
	rows.Close()
	if ver != schemaVersion || got["a.lan"] != "always" || got["b.lan"] != "hover" || got["c.lan"] != "" || db.Get().RiveLoop != "" {
		t.Fatalf("after upgrade: v%d %v", ver, got)
	}
}

func setTabs(t *testing.T, db *DB, fn func(*config.Config)) {
	t.Helper()
	if err := db.Update(context.Background(), "", func(c *config.Config) error {
		fn(c)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTabs(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if tb := db.Get().Tabs; tb.Enabled || tb.DefaultCaddy != "services" || !slices.Equal(tb.List, config.SystemTabs()) {
		t.Fatalf("defaults: %+v", tb)
	}
	want := config.Tabs{Enabled: true, DefaultCaddy: "media", List: []config.Tab{
		{ID: "media", Name: "Media"},
		{ID: "bookmarks", Name: "Links", System: true},
		{ID: "services", Name: "Services", System: true},
	}}
	setTabs(t, db, func(c *config.Config) {
		c.Tabs = want
		sv := c.Services["plex.home.arpa"]
		sv.Tab = "media"
		c.Services["plex.home.arpa"] = sv
		c.CustomCards = map[string]config.CustomCard{"blog": {Title: "Blog", URL: "https://blog.example", Tab: "bookmarks"}}
	})
	check := func(when string) {
		t.Helper()
		c := db.Get()
		if !reflect.DeepEqual(c.Tabs, want) || c.Services["plex.home.arpa"].Tab != "media" || c.CustomCards["blog"].Tab != "bookmarks" {
			t.Fatalf("%s: %+v plex=%q blog=%q", when, c.Tabs, c.Services["plex.home.arpa"].Tab, c.CustomCards["blog"].Tab)
		}
	}
	check("after save")
	db.Close()
	db = openTest(t, dir, seedBase())
	check("after restart")

	// Backups keep the tabs and every card's tab.
	snap := backupBytes(t, db)
	setTabs(t, db, func(c *config.Config) {
		c.Tabs = config.DefaultTabs()
		sv := c.Services["plex.home.arpa"]
		sv.Tab = ""
		c.Services["plex.home.arpa"] = sv
		delete(c.CustomCards, "blog")
	})
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	check("after restore")

	// A version 11 backup has no tabs: the current ones stay, and cards
	// in both keep their current tab.
	old := v11(t, backupBytes(t, db))
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	check("after v11 restore")

	// Upgrading a version 11 file adds the columns and seeds the built-in
	// tabs: off, everything on the default tab.
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	c := db.Get()
	if ver != schemaVersion || c.Tabs.Enabled || c.Tabs.DefaultCaddy != "services" || !slices.Equal(c.Tabs.List, config.SystemTabs()) ||
		c.Services["plex.home.arpa"].Tab != "" || c.CustomCards["blog"].Tab != "" {
		t.Fatalf("after upgrade: v%d %+v", ver, c.Tabs)
	}
	// Opening again is a no-op.
	db.Close()
	db = openTest(t, dir, seedBase())
	if !slices.Equal(db.Get().Tabs.List, config.SystemTabs()) {
		t.Fatalf("after reopen: %+v", db.Get().Tabs)
	}

	// The built-in tabs can't be removed, and names must be usable.
	for name, tabs := range map[string]config.Tabs{
		"no bookmarks": {DefaultCaddy: "services", List: config.SystemTabs()[:1]},
		"blank name":   {DefaultCaddy: "services", List: append(config.SystemTabs(), config.Tab{ID: "x", Name: " "})},
		"bad id":       {DefaultCaddy: "services", List: append(config.SystemTabs(), config.Tab{ID: "X Y", Name: "X"})},
		"same name":    {DefaultCaddy: "services", List: append(config.SystemTabs(), config.Tab{ID: "x", Name: "services"})},
		"no default":   {DefaultCaddy: "gone", List: config.SystemTabs()},
	} {
		err := db.Update(ctx, "", func(c *config.Config) error { c.Tabs = tabs; return nil })
		if err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	if !slices.Equal(db.Get().Tabs.List, config.SystemTabs()) {
		t.Fatalf("a bad save changed the tabs: %+v", db.Get().Tabs)
	}
}

func TestBigScreenSettings(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	if b := db.Get().BigScreen; !b.Equal(config.DefaultBigScreen()) {
		t.Fatalf("defaults: %v", b)
	}
	want := config.BigScreen{
		Enabled: true, Title: "The Burrow",
		DonetickURL: "https://dt.example", DonetickToken: "dt-secret-token",
		Members: []config.Member{{ID: "mum", Name: "Mum", DonetickUserID: 1, Color: "#ff8800", DonetickToken: "mum-own-token", PinHash: "$2a$10$abcdefghijklmnopqrstuuMumPinHashForTheTestOnly0123456"},
			{ID: "sam", Name: "Sam", DonetickUserID: 2}},
		BeaconCalCalendarID: "3,7", BeaconCalWriteCalendarID: 3,
		VoiceWSURL: "ws://127.0.0.1:6055", VoiceWebhookToken: "voice-secret-token-0123", AIEndpointURL: "http://ha.lan:8123/api/ai",
		BeaconCalURL: "http://beaconcal:8081", BeaconCalToken: "bcal-secret", ImmichURL: "http://immich:2283", ImmichToken: "immich-secret",
		ImmichAlbum: "Family", MapMode: config.MapModeFloorplan, MapConfigJSON: `{"svg":"/icons/floor.svg"}`,
		ShowCalendar: true, ShowPhotos: false, ShowMap: true, ShowTimers: true,
		WallNets: "private, 203.0.113.0/24", NewspaperMinutes: 15,
	}
	set := func(b config.BigScreen) {
		t.Helper()
		if err := db.Update(ctx, "", func(c *config.Config) error { c.BigScreen = b; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string) {
		t.Helper()
		if b := db.Get().BigScreen; !b.Equal(want) {
			t.Fatalf("%s: %v %+v", when, b, b.Members)
		}
	}
	set(want)
	check("after save")
	db.Close()
	db = openTest(t, dir, seedBase())
	check("after restart")
	for _, secret := range []string{"dt-secret-token", "voice-secret-token-0123", "bcal-secret", "immich-secret", "mum-own-token", "MumPinHash"} {
		if s := fmt.Sprintf("%v %+v %#v", want, want, db.Get()); strings.Contains(s, secret) {
			t.Fatalf("%s printed: %s", secret, s)
		}
	}

	snap := backupBytes(t, db)
	set(config.DefaultBigScreen())
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	check("after restore")

	// A version 12 backup has no Big Screen settings: the current ones stay.
	old := v12(t, backupBytes(t, db))
	if err := db.Restore(ctx, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	check("after v12 restore")

	// Upgrading a version 12 file adds the table: off, with the defaults.
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, FileName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	db = openTest(t, dir, seedBase())
	var ver int
	db.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if b := db.Get().BigScreen; ver != schemaVersion || !b.Equal(config.DefaultBigScreen()) {
		t.Fatalf("after upgrade: v%d %v", ver, b)
	}

	for name, b := range map[string]config.BigScreen{
		"bad url":        {DonetickURL: "ftp://x"},
		"ws as http":     {VoiceWSURL: "http://x"},
		"short webhook":  {VoiceWebhookToken: "short"},
		"bad map mode":   {MapMode: "globe"},
		"bad map json":   {MapConfigJSON: "[1,2]"},
		"duplicate name": {Members: []config.Member{{ID: "a", Name: "A"}, {ID: "b", Name: "a"}}},
		"bad colour":     {Members: []config.Member{{ID: "a", Name: "A", Color: "red"}}},
	} {
		if err := db.Update(ctx, "", func(c *config.Config) error { c.BigScreen = b; return nil }); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
}

func TestWallEventsSurviveRestore(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db := openTest(t, dir, seedBase())
	loc := time.FixedZone("test", 3600)
	start := time.Date(2026, 12, 17, 18, 30, 0, 0, loc)
	snap := backupBytes(t, db)
	e := calendar.Event{ID: "wall-1", Title: "Movie night", Start: start, End: start.Add(time.Hour), Who: []string{"sam"}, AddedBy: "mum", Created: start}
	if err := db.AddWallEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := db.AddWallEvent(ctx, calendar.Event{ID: "wall-2", Title: "Camping", AllDay: true, Start: start, End: start.AddDate(0, 0, 2),
		StartDate: "2026-12-17", EndDate: "2026-12-19", Created: start}); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	got, err := db.WallEvents(ctx, start.Add(-time.Hour), start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(got, func(i, j int) bool { return got[i].ID > got[j].ID })
	if len(got) != 2 || got[1].Title != "Movie night" || !got[1].Start.Equal(start) || got[1].Who[0] != "sam" || got[1].AddedBy != "mum" || !got[0].AllDay || got[0].EndDate != "2026-12-19" {
		t.Fatalf("after restore: %+v", got)
	}
	if ok, err := db.DeleteWallEvent(ctx, "wall-1"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := db.DeleteWallEvent(ctx, "wall-1"); ok {
		t.Fatal("deleted twice")
	}
	if got, _ := db.WallEvents(ctx, start.AddDate(0, 0, 3), start.AddDate(0, 0, 4)); len(got) != 0 {
		t.Fatalf("out of range: %+v", got)
	}
}
