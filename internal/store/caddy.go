package store

import (
	"context"
	"fmt"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

// The Caddy admin address is set in the Admin panel and kept in settings.
// It can also come from outside: the --caddy-api flag, OUTPOST_CADDY_API
// or caddy_admin_url in config.toml (the "seed"). A seed is applied when
// the database is new and whenever it differs from the last seed applied,
// so changing the env var or config.toml still takes effect, while a
// value saved in the Admin panel survives restarts with an unchanged seed
// (such as the default in compose.yaml).

func loadCaddySeed(ctx context.Context, q querier) (string, error) {
	var seed string
	err := q.QueryRowContext(ctx, `SELECT caddy_admin_url_seed FROM settings WHERE id = 1`).Scan(&seed)
	if err != nil {
		return "", fmt.Errorf("read settings: %w", err)
	}
	return seed, nil
}

// SeedCaddyAdminURL applies seed as the Caddy admin address if it is new
// or changed since the last seed, and reports whether it did. An empty
// seed changes nothing.
func (s *DB) SeedCaddyAdminURL(ctx context.Context, seed string) (bool, error) {
	if seed == "" {
		return false, nil
	}
	t, err := caddy.ParseTarget(seed)
	if err != nil {
		return false, err
	}
	seed = t.Raw
	s.mu.Lock()
	defer s.mu.Unlock()
	if seed == s.caddySeed && s.state.CaddyAdminURL != "" {
		return false, nil
	}
	next := s.state
	next.CaddyAdminURL = seed
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	rev := s.rev + 1
	if err := writeState(ctx, tx, next, &s.state, rev); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE settings SET caddy_admin_url_seed = ? WHERE id = 1`, seed); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	s.state, s.rev, s.caddySeed = next, rev, seed
	return true, nil
}

// SetCaddyAdminURL saves the Caddy admin address chosen in the Admin
// panel, normalized, and returns it.
func (s *DB) SetCaddyAdminURL(ctx context.Context, addr string) (string, error) {
	t, err := caddy.ParseTarget(addr)
	if err != nil {
		return "", err
	}
	err = s.Update(ctx, "", func(c *config.Config) error {
		c.CaddyAdminURL = t.Raw
		return nil
	})
	return t.Raw, err
}
