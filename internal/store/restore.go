package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/novapixel1010/outpost-hub/internal/config"
)

// ErrInvalidBackup wraps every reason an uploaded file can't be restored.
// When Restore returns it, the live database has not been touched.
var ErrInvalidBackup = errors.New("not a usable Outpost Hub backup")

func invalidBackup(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidBackup, fmt.Sprintf(format, args...))
}

// sqliteHeader starts every SQLite 3 database file.
const sqliteHeader = "SQLite format 3\x00"

// Restore replaces the dashboard state with the backup read from r.
//
// The upload is written to a staging file in the data directory and
// checked: it must start with the SQLite header, pass PRAGMA
// integrity_check, carry Outpost Hub's application id and a schema
// version this build understands, and hold valid settings and services.
// Anything wrong returns ErrInvalidBackup and leaves the live database
// alone.
//
// The checked state is then written into a fresh database with this
// build's schema (so nothing but rows is taken from the upload: no
// triggers, views or odd pragmas), and that file is swapped in for the
// live one. The previous database is kept as dashboard.db.pre-restore. If
// the swap fails, the previous database is put back.
func (s *DB) Restore(ctx context.Context, r io.Reader) error {
	upload, err := s.stage(r, ".restore-upload-*.db")
	if err != nil {
		return err
	}
	defer os.Remove(upload)

	st, err := readBackup(ctx, upload, s.base.Get())
	if err != nil {
		return err
	}
	// Backups from before the Caddy address was kept in the database
	// don't have one; keep the current address then.
	// The same goes for the animation setting.
	s.mu.RLock()
	if st.CaddyAdminURL == "" {
		st.CaddyAdminURL = s.state.CaddyAdminURL
	}
	if !st.hasRive {
		st.EnableRive, st.hasRive = s.state.EnableRive, true
	}
	if !st.hasTheme {
		st.Theme, st.RiveTheme, st.hasTheme = s.state.Theme, s.state.RiveTheme, true
	}
	if !st.hasSnow {
		st.SnowEnabled, st.hasSnow = s.state.SnowEnabled, true
	}
	if !st.hasAddons {
		st.Addons, st.hasAddons = s.state.Addons, true
	}
	if !st.hasDonetick {
		// Backups from before the Donetick add-on keep the current one.
		st.Addons.DonetickEnabled, st.Addons.DonetickURL, st.Addons.DonetickToken =
			s.state.Addons.DonetickEnabled, s.state.Addons.DonetickURL, s.state.Addons.DonetickToken
		st.hasDonetick = true
	}
	if !st.hasCalendar {
		// Backups from before calendar sync keep the current settings.
		st.Addons.CalendarSyncEnabled, st.Addons.CalendarURL, st.Addons.CalendarAPIKey =
			s.state.Addons.CalendarSyncEnabled, s.state.Addons.CalendarURL, s.state.Addons.CalendarAPIKey
		st.hasCalendar = true
	}
	if !st.hasLinkding {
		// Backups from before Linkding search keep the current settings.
		st.Addons.LinkdingEnabled, st.Addons.LinkdingURL, st.Addons.LinkdingToken, st.Addons.LinkdingName =
			s.state.Addons.LinkdingEnabled, s.state.Addons.LinkdingURL, s.state.Addons.LinkdingToken, s.state.Addons.LinkdingName
		st.hasLinkding = true
	}
	if !st.hasBigScreen {
		// Backups from before the Big Screen keep its current settings.
		st.BigScreen, st.hasBigScreen = s.state.BigScreen.Clone(), true
	}
	if !st.hasHA {
		// Backups from before Home Assistant keep its current settings.
		st.BigScreen.HAURL, st.BigScreen.HAToken = s.state.BigScreen.HAURL, s.state.BigScreen.HAToken
		st.hasHA = true
	}
	if !st.hasFront {
		// Backups from before the front page keep its current settings.
		cur, b := s.state.BigScreen, &st.BigScreen
		b.MastheadTitle, b.VoiceButtonLabel, b.SupperWeek = cur.MastheadTitle, cur.VoiceButtonLabel, cur.SupperWeek
		b.SupperOverrideDate, b.SupperOverrideText = cur.SupperOverrideDate, cur.SupperOverrideText
		b.CountdownMode, b.CountdownTitle, b.CountdownDate = cur.CountdownMode, cur.CountdownTitle, cur.CountdownDate
		b.WeatherLocation, b.WeatherLat, b.WeatherLon, b.WeatherUnit = cur.WeatherLocation, cur.WeatherLat, cur.WeatherLon, cur.WeatherUnit
		st.hasFront = true
	}
	if !st.hasTandoor {
		// Backups from before Tandoor keep its current settings and cache.
		cur, b := s.state.BigScreen, &st.BigScreen
		b.TandoorURL, b.TandoorToken, b.TandoorMealType = cur.TandoorURL, cur.TandoorToken, cur.TandoorMealType
		b.TandoorCachedDate, b.TandoorCachedSupper, b.TandoorCachedRecipes = cur.TandoorCachedDate, cur.TandoorCachedSupper, cur.TandoorCachedRecipes
		st.hasTandoor = true
	}
	if !st.hasTabs {
		// Backups from before the Tabs add-on keep the current tabs, and
		// cards in both keep their current tab.
		st.Tabs = s.state.Tabs.Clone()
		for h, sv := range st.Services {
			if cur, ok := s.state.Services[h]; ok {
				sv.Tab = cur.Tab
				st.Services[h] = sv
			}
		}
		for id, c := range st.CustomCards {
			if cur, ok := s.state.CustomCards[id]; ok {
				c.Tab = cur.Tab
				st.CustomCards[id] = c
			}
		}
		st.hasTabs = true
	}
	if !st.hasRiveLoop {
		st.RiveLoop, st.hasRiveLoop = s.state.RiveLoop, true
	}
	if !st.hasCustomCards {
		// Backups from before custom cards keep the current ones.
		st.CustomCards, st.hasCustomCards = s.state.CustomCards, true
	}
	if !st.hasCardRive {
		// Cards in both keep their current animation.
		for h, sv := range st.Services {
			if cur, ok := s.state.Services[h]; ok {
				sv.RiveAsset, sv.RiveTrigger = cur.RiveAsset, cur.RiveTrigger
				sv.RiveLoop, sv.RiveDisabled, sv.RiveState = cur.RiveLoop, cur.RiveDisabled, cur.RiveState
				st.Services[h] = sv
			}
		}
		st.hasCardRive = true
	}
	s.mu.RUnlock()

	// Build the replacement next to the live file, so the swap is a rename.
	fresh, err := s.stage(bytes.NewReader(nil), ".restore-*.db")
	if err != nil {
		return err
	}
	defer os.Remove(fresh) // no-op once it has been renamed into place
	if err := buildDB(ctx, fresh, st); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	// Keep the live file's permissions (temporary files start as 0600).
	if fi, err := os.Stat(s.path); err == nil {
		_ = os.Chmod(fresh, fi.Mode().Perm())
	}

	// Once the swap starts, a client hanging up must not interrupt it.
	ctx = context.WithoutCancel(ctx)
	// The Note is written on the wall, not a setting: it carries over.
	noteMu.Lock()
	defer noteMu.Unlock()
	s.mu.Lock()
	note, err := readNote(ctx, s.db)
	if err == nil {
		err = keepNote(ctx, fresh, note)
	}
	if err == nil {
		err = keepWallEvents(ctx, s.db, fresh) // and the events added on the wall
	}
	if err == nil {
		// The Home Map's floors and pins come from the backup; one made
		// before the map keeps the current ones.
		err = restoreMap(ctx, upload, s.db, fresh)
	}
	if err != nil {
		s.mu.Unlock()
		return err
	}
	// The current admin password and Caddy seed carry over; a backup
	// never sets them.
	err = keepLocal(ctx, fresh, s.admin, s.caddySeed)
	if err == nil {
		err = s.swapLocked(ctx, fresh)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	// Links listed in config.toml are always present, as after a restart.
	_, err = s.Sync(ctx)
	return err
}

// stage copies r into a new temporary file in the data directory.
func (s *DB) stage(r io.Reader, pattern string) (string, error) {
	f, err := os.CreateTemp(s.Dir(), pattern)
	if err != nil {
		return "", fmt.Errorf("create staging file: %w", err)
	}
	name := f.Name()
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// readBackup validates the database file at path and returns its state.
func readBackup(ctx context.Context, path string, base config.Config) (State, error) {
	f, err := os.Open(path)
	if err != nil {
		return State{}, err
	}
	head := make([]byte, len(sqliteHeader))
	_, err = io.ReadFull(f, head)
	f.Close()
	if err != nil || string(head) != sqliteHeader {
		return State{}, invalidBackup("the file isn't a SQLite database")
	}

	db, err := openSQL(path, true)
	if err != nil {
		return State{}, invalidBackup("the database can't be opened: %v", err)
	}
	defer db.Close()

	// integrity_check returns "ok", or up to 100 rows describing damage.
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return State{}, invalidBackup("the integrity check failed: %v", err)
	}
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			rows.Close()
			return State{}, invalidBackup("the integrity check failed: %v", err)
		}
		if !strings.HasPrefix(line, "*** ") { // "*** in database main ***"
			problems = append(problems, line)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return State{}, invalidBackup("the integrity check failed: %v", err)
	}
	if len(problems) != 1 || problems[0] != "ok" {
		if len(problems) > 3 {
			problems = append(problems[:3], "…")
		}
		return State{}, invalidBackup("the database is damaged (%s)", strings.Join(problems, "; "))
	}

	var appID, ver int64
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return State{}, invalidBackup("%v", err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil {
		return State{}, invalidBackup("%v", err)
	}
	if appID != applicationID {
		return State{}, invalidBackup("it is a SQLite database, but not one made by Outpost Hub")
	}
	if ver > schemaVersion {
		return State{}, invalidBackup("it was made by a newer Outpost Hub (schema version %d)", ver)
	}
	if ver < 1 {
		return State{}, invalidBackup("it has no Outpost Hub schema")
	}

	st, _, err := load(ctx, db)
	if err != nil {
		return State{}, invalidBackup("%v", err)
	}
	if err := validateState(st, base); err != nil {
		return State{}, invalidBackup("%v", err)
	}
	return st, nil
}

// validateState applies the same rules Edit mode and the Admin panel do.
func validateState(st State, base config.Config) error {
	title, err := config.CleanTitle("the title", st.Title)
	if err != nil {
		return err
	}
	if title == "" {
		return errors.New("the title is blank")
	}
	if st.DefaultGroup != "" {
		if _, err := config.CleanGroupName(st.DefaultGroup); err != nil {
			return fmt.Errorf("default group: %w", err)
		}
	}
	for _, g := range st.GroupOrder {
		if _, err := config.CleanGroupName(g); err != nil {
			return fmt.Errorf("group order: %w", err)
		}
	}
	for host, sv := range st.Services {
		if host != strings.ToLower(strings.TrimSpace(host)) || host == "" {
			return fmt.Errorf("service host %q is not a lower-case host name", host)
		}
		if _, err := config.CleanTitle(fmt.Sprintf("the name of %q", host), sv.Name); err != nil {
			return err
		}
		if sv.Group != "" {
			if _, err := config.CleanGroupName(sv.Group); err != nil {
				return fmt.Errorf("service %q: %w", host, err)
			}
		}
	}
	merged := st.apply(base)
	return merged.Validate()
}

// buildDB creates a database at path (an empty file) holding st.
func buildDB(ctx context.Context, path string, st State) error {
	db, err := openSQL(path, false)
	if err != nil {
		return err
	}
	if err := initSchema(ctx, db, st); err != nil {
		db.Close()
		return err
	}
	return db.Close()
}

// swapLocked puts the database file fresh in place of the live one and
// reopens it. s.mu must be held for writing.
func (s *DB) swapLocked(ctx context.Context, fresh string) error {
	prevPath := s.path + ".pre-restore"
	if err := s.db.Close(); err != nil {
		return s.reopenAfter(ctx, fmt.Errorf("close database: %w", err))
	}
	if err := os.Rename(s.path, prevPath); err != nil {
		return s.reopenAfter(ctx, fmt.Errorf("keep previous database: %w", err))
	}
	if err := os.Rename(fresh, s.path); err != nil {
		_ = os.Rename(prevPath, s.path)
		return s.reopenAfter(ctx, fmt.Errorf("move restored database into place: %w", err))
	}
	syncDir(s.Dir())

	db, err := openSQL(s.path, false)
	var st State
	var rev int64
	if err == nil {
		st, rev, err = load(ctx, db)
		if err != nil {
			db.Close()
		}
	}
	if err != nil {
		// Put the previous database back.
		_ = os.Rename(s.path, fresh)
		_ = os.Rename(prevPath, s.path)
		return s.reopenAfter(ctx, fmt.Errorf("open restored database: %w", err))
	}
	s.db, s.state, s.rev, s.nonce = db, st, rev, newNonce()
	return nil
}

// reopenAfter reopens the live database after a failed swap and returns
// cause, joined with any problem reopening. The cache is kept if the
// file can't be read.
func (s *DB) reopenAfter(ctx context.Context, cause error) error {
	// sql.Open only fails for an unknown driver; connecting happens on use,
	// so s.db is always a usable handle afterwards.
	db, err := sql.Open("sqlite", dsn(s.path, false))
	if err != nil {
		return errors.Join(cause, err)
	}
	db.SetMaxOpenConns(1)
	s.db, s.nonce = db, newNonce()
	st, rev, err := load(ctx, db)
	if err != nil {
		return errors.Join(cause, fmt.Errorf("reopen database: %w", err))
	}
	s.state, s.rev = st, rev
	return cause
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// keepLocal writes the admin password hash (if any) and the Caddy seed
// into the database at path.
// keepNote copies The Note into the restored database at path.
func keepNote(ctx context.Context, path string, n NoteRow) error {
	if n.Rev == 0 {
		return nil
	}
	db, err := openSQL(path, false)
	if err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	defer db.Close()
	if err := writeNote(ctx, db, n); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	return db.Close()
}

// keepWallEvents copies the events added on the wall into the restored
// database at path.
func keepWallEvents(ctx context.Context, src querier, path string) error {
	db, err := openSQL(path, false)
	if err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `DELETE FROM big_screen_events`); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	if err := copyWallEvents(ctx, src, db); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	return db.Close()
}

func keepLocal(ctx context.Context, path, hash, caddySeed string) error {
	db, err := openSQL(path, false)
	if err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	defer db.Close()
	if hash != "" {
		if err := writeAdmin(ctx, db, hash); err != nil {
			return fmt.Errorf("prepare restored database: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE settings SET caddy_admin_url_seed = ? WHERE id = 1`, caddySeed); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	return db.Close()
}

// restoreMap fills the restored database at path with the backup's floors
// and pins, or the live ones when the backup has none.
func restoreMap(ctx context.Context, upload string, live querier, path string) error {
	bak, err := openSQL(upload, true)
	if err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	defer bak.Close()
	src := live
	if has, err := hasTable(ctx, bak, "big_screen_floors"); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	} else if has {
		if pins, err := hasTable(ctx, bak, "big_screen_map_pins"); err != nil || !pins {
			return invalidBackup("the backup has floors but no map pins table")
		}
		src = bak
	}
	db, err := openSQL(path, false)
	if err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	defer db.Close()
	if err := copyMap(ctx, src, db); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}
	return db.Close()
}
