package store

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/config"
)

func setHA(t *testing.T, db *DB, url, token string) {
	t.Helper()
	_, v := db.Snapshot()
	if err := db.Update(context.Background(), v, func(c *config.Config) error {
		c.BigScreen.HAURL, c.BigScreen.HAToken = url, token
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHomeAssistantSettingsRoundTripAndRestore(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, dir, seedBase())
	ctx := context.Background()
	setHA(t, db, "http://ha.lan:8123", "ha-token-ONE")
	snap := backupBytes(t, db)

	// They are saved, and String hides the token.
	if c, _ := db.Snapshot(); c.BigScreen.HAURL != "http://ha.lan:8123" || c.BigScreen.HAToken != "ha-token-ONE" {
		t.Fatalf("saved: %+v", c.BigScreen)
	}
	if s := db.Get().BigScreen.String(); bytes.Contains([]byte(s), []byte("ha-token-ONE")) {
		t.Fatalf("String prints the token: %s", s)
	}

	// Restoring the backup brings them back.
	setHA(t, db, "http://other:8123", "ha-token-TWO")
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	if c := db.Get().BigScreen; c.HAURL != "http://ha.lan:8123" || c.HAToken != "ha-token-ONE" {
		t.Fatalf("restored: %q %q", c.HAURL, c.HAToken)
	}

	// A backup from before Home Assistant keeps the current settings.
	old := filepath.Join(t.TempDir(), "old.db")
	writeFile(t, old, snap)
	raw, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`ALTER TABLE big_screen_settings DROP COLUMN ha_url`, `ALTER TABLE big_screen_settings DROP COLUMN ha_token`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	setHA(t, db, "http://kept:8123", "ha-token-KEPT")
	if err := db.Restore(ctx, bytes.NewReader(readFile(t, old))); err != nil {
		t.Fatal(err)
	}
	if c := db.Get().BigScreen; c.HAURL != "http://kept:8123" || c.HAToken != "ha-token-KEPT" {
		t.Fatalf("old backup changed Home Assistant: %q %q", c.HAURL, c.HAToken)
	}
}
