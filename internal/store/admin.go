package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The admin password hash lives in its own table, apart from the
// dashboard state: it is never written into a backup, and a restore
// keeps the current one, so restoring an old backup can't bring back an
// old password.

const adminSchema = `CREATE TABLE IF NOT EXISTS admin (
	id            INTEGER PRIMARY KEY CHECK (id = 1),
	password_hash TEXT    NOT NULL,
	updated_at    INTEGER NOT NULL
) STRICT`

// ErrAdminExists means an admin password is already set, so first-run
// setup is over.
var ErrAdminExists = errors.New("an admin password is already set")

func loadAdmin(ctx context.Context, q querier) (string, error) {
	var h string
	err := q.QueryRowContext(ctx, `SELECT password_hash FROM admin WHERE id = 1`).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read admin password: %w", err)
	}
	return h, nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func writeAdmin(ctx context.Context, x execer, hash string) error {
	_, err := x.ExecContext(ctx, `
		INSERT INTO admin (id, password_hash, updated_at) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET password_hash = excluded.password_hash, updated_at = excluded.updated_at`,
		hash, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("save admin password: %w", err)
	}
	return nil
}

func checkBcrypt(hash string) error {
	if !strings.HasPrefix(hash, "$2a$") && !strings.HasPrefix(hash, "$2b$") && !strings.HasPrefix(hash, "$2y$") {
		return errors.New("not a bcrypt hash")
	}
	return nil
}

// AdminHash returns the stored admin password hash, or "" if none is set.
func (s *DB) AdminHash() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.admin
}

// SetupAdmin stores the first admin password hash. It returns
// ErrAdminExists if one is already set; the check and the write happen
// under one lock, so two people racing through setup can't both win.
func (s *DB) SetupAdmin(ctx context.Context, hash string) error {
	if err := checkBcrypt(hash); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.admin != "" {
		return ErrAdminExists
	}
	if err := writeAdmin(ctx, s.db, hash); err != nil {
		return err
	}
	s.admin = hash
	return nil
}

// SetAdminHash replaces the admin password hash.
func (s *DB) SetAdminHash(ctx context.Context, hash string) error {
	if err := checkBcrypt(hash); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeAdmin(ctx, s.db, hash); err != nil {
		return err
	}
	s.admin = hash
	return nil
}
