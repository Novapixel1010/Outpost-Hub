package store

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/config"
)

func setFront(t *testing.T, db *DB, f func(*config.BigScreen)) {
	t.Helper()
	_, v := db.Snapshot()
	if err := db.Update(context.Background(), v, func(c *config.Config) error {
		f(&c.BigScreen)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFrontPageSettingsRoundTripAndRestore(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	ctx := context.Background()

	// A new database has the defaults.
	if b := db.Get().BigScreen; b.Masthead() != config.DefaultMastheadTitle || b.CountdownMode != config.CountdownAuto ||
		b.WeatherUnit != config.WeatherFahrenheit || b.VoiceLabel() != config.DefaultVoiceButtonLabel {
		t.Fatalf("defaults: %+v", b)
	}

	setFront(t, db, func(b *config.BigScreen) {
		b.MastheadTitle, b.VoiceButtonLabel = "THE DAILY BURROW", "Ask the house"
		b.SupperWeek[1], b.SupperWeek[5] = "Soup", "Pizza"
		b.SupperOverrideDate, b.SupperOverrideText = "2026-12-16", "Leftovers"
		b.CountdownMode, b.CountdownTitle, b.CountdownDate = config.CountdownPinned, "Ski trip", "2027-01-20"
		b.WeatherLocation, b.WeatherLat, b.WeatherLon, b.WeatherUnit = "Albany, NY", 42.65, -73.75, config.WeatherCelsius
	})
	want := db.Get().BigScreen
	snap := backupBytes(t, db)

	// Reopening reads them back.
	db.Close()
	db = openTest(t, dir, seedBase())
	if got := db.Get().BigScreen; !got.Equal(want) {
		t.Fatalf("reopened:\n got %+v\nwant %+v", got, want)
	}

	// Restoring the backup brings them back.
	setFront(t, db, func(b *config.BigScreen) { b.MastheadTitle, b.SupperWeek = "CHANGED", [7]string{} })
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().BigScreen; got.MastheadTitle != "THE DAILY BURROW" || got.SupperWeek[5] != "Pizza" || got.WeatherLat != 42.65 {
		t.Fatalf("restored: %+v", got)
	}

	// A backup from before the front page keeps the current settings.
	old := filepath.Join(t.TempDir(), "old.db")
	writeFile(t, old, snap)
	raw, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"masthead_title", "voice_button_label", "supper_weekly_json", "supper_override_date", "supper_override_text",
		"countdown_mode", "countdown_title", "countdown_date", "weather_location", "weather_lat", "weather_lon", "weather_unit"} {
		if _, err := raw.Exec(`ALTER TABLE big_screen_settings DROP COLUMN ` + c); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	setFront(t, db, func(b *config.BigScreen) { b.MastheadTitle, b.CountdownTitle = "KEPT", "Kept trip" })
	if err := db.Restore(ctx, bytes.NewReader(readFile(t, old))); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().BigScreen; got.MastheadTitle != "KEPT" || got.CountdownTitle != "Kept trip" || got.SupperWeek[1] != "Soup" {
		t.Fatalf("old backup changed the front page: %+v", got)
	}
}

func TestTandoorSettingsRoundTripAndRestore(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	ctx := context.Background()
	if b := db.Get().BigScreen; b.TandoorMealType != config.DefaultTandoorMealType || b.TandoorURL != "" || b.TandoorCachedRecipes != "" {
		t.Fatalf("defaults: %+v", b)
	}
	recipes := `[{"recipe_id":7,"name":"Shepherd's pie","ingredients":[{"amount":"1½","unit":"kg","food":"potatoes"}],"steps":[{"text":"Bake."}]}]`
	setFront(t, db, func(b *config.BigScreen) {
		b.TandoorURL, b.TandoorToken, b.TandoorMealType = "https://recipes.example.com", "tda_secret_token", "Supper"
		b.TandoorCachedDate, b.TandoorCachedSupper, b.TandoorCachedRecipes = "2026-12-16", "Shepherd's pie", recipes
	})
	want := db.Get().BigScreen
	snap := backupBytes(t, db)

	db.Close()
	db = openTest(t, dir, seedBase())
	if got := db.Get().BigScreen; !got.Equal(want) || got.TandoorCachedRecipes != recipes {
		t.Fatalf("reopened:\n got %+v\nwant %+v", got, want)
	}

	// A backup brings the settings and the cache back.
	setFront(t, db, func(b *config.BigScreen) { b.TandoorURL, b.TandoorCachedSupper, b.TandoorCachedRecipes = "", "", "" })
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().BigScreen; got.TandoorURL != "https://recipes.example.com" || got.TandoorToken != "tda_secret_token" ||
		got.TandoorCachedSupper != "Shepherd's pie" || got.TandoorCachedRecipes != recipes {
		t.Fatalf("restored: %+v", got)
	}

	// A backup from before Tandoor keeps the current settings.
	old := filepath.Join(t.TempDir(), "old.db")
	writeFile(t, old, snap)
	raw, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"tandoor_url", "tandoor_token", "tandoor_meal_type", "tandoor_cached_date", "tandoor_cached_supper", "tandoor_cached_recipes_json"} {
		if _, err := raw.Exec(`ALTER TABLE big_screen_settings DROP COLUMN ` + c); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	setFront(t, db, func(b *config.BigScreen) { b.TandoorURL, b.TandoorMealType = "https://kept.example.com", "Tea" })
	if err := db.Restore(ctx, bytes.NewReader(readFile(t, old))); err != nil {
		t.Fatal(err)
	}
	if got := db.Get().BigScreen; got.TandoorURL != "https://kept.example.com" || got.TandoorMealType != "Tea" || got.TandoorToken != "tda_secret_token" {
		t.Fatalf("old backup changed Tandoor: %+v", got)
	}
}
