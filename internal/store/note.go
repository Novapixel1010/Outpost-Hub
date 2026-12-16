package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// NoteRow is The Note, the wall display's handwritten note, as stored:
// its lines and the last cleared note as JSON (internal/bigscreen reads
// and checks them), a revision that goes up with every change, and when
// it last changed. The store doesn't look inside the JSON.
type NoteRow struct {
	Strokes   string // a JSON list of lines; "[]" when blank
	Cleared   string // the last cleared note (JSON), "" when none
	Rev       int64
	UpdatedAt time.Time // zero when never written
}

// noteMu makes note edits one at a time (read, change, write).
var noteMu sync.Mutex

// Note returns The Note.
func (s *DB) Note(ctx context.Context) (NoteRow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readNote(ctx, s.db)
}

func readNote(ctx context.Context, q querier) (NoteRow, error) {
	var n NoteRow
	var at string
	err := q.QueryRowContext(ctx, `SELECT strokes_json, cleared_json, rev, updated_at FROM big_screen_note WHERE id = 1`).
		Scan(&n.Strokes, &n.Cleared, &n.Rev, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return NoteRow{Strokes: "[]"}, nil
	}
	if err != nil {
		return n, fmt.Errorf("read the note: %w", err)
	}
	if at != "" {
		n.UpdatedAt, _ = time.Parse(time.RFC3339Nano, at)
	}
	return n, nil
}

// UpdateNote changes The Note: fn gets the current row and reports whether
// it changed it. A change is saved with the revision one higher and the
// time now. The new row is returned either way.
func (s *DB) UpdateNote(ctx context.Context, fn func(*NoteRow) (bool, error)) (NoteRow, error) {
	noteMu.Lock()
	defer noteMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return NoteRow{}, err
	}
	defer tx.Rollback()
	n, err := readNote(ctx, tx)
	if err != nil {
		return n, err
	}
	changed, err := fn(&n)
	if err != nil || !changed {
		return n, err
	}
	n.Rev++
	n.UpdatedAt = time.Now().UTC()
	if err := writeNote(ctx, tx, n); err != nil {
		return n, err
	}
	if err := tx.Commit(); err != nil {
		return n, fmt.Errorf("save the note: %w", err)
	}
	return n, nil
}

func writeNote(ctx context.Context, q execer, n NoteRow) error {
	at := ""
	if !n.UpdatedAt.IsZero() {
		at = n.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	if n.Strokes == "" {
		n.Strokes = "[]"
	}
	_, err := q.ExecContext(ctx, `INSERT INTO big_screen_note (id, strokes_json, cleared_json, rev, updated_at)
		VALUES (1, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET strokes_json = excluded.strokes_json, cleared_json = excluded.cleared_json,
			rev = excluded.rev, updated_at = excluded.updated_at`, n.Strokes, n.Cleared, n.Rev, at)
	if err != nil {
		return fmt.Errorf("save the note: %w", err)
	}
	return nil
}
