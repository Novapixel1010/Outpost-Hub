package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/calendar"
)

// The events added on the wall display (big_screen_events). DB
// implements calendar.Store.

var _ calendar.Store = (*DB)(nil)

// WallEvents returns the wall's events that may touch [from, to). Times
// are stored as UTC RFC 3339, so the range is compared as text with a
// day's margin and the caller trims.
func (s *DB) WallEvents(ctx context.Context, from, to time.Time) ([]calendar.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readWallEvents(ctx, s.db, from.Add(-24*time.Hour), to.Add(24*time.Hour))
}

func readWallEvents(ctx context.Context, q querier, from, to time.Time) ([]calendar.Event, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, title, start_at, end_at, all_day, start_date, end_date, who_json, added_by, created_at
		FROM big_screen_events WHERE start_at < ? AND end_at > ? ORDER BY start_at`,
		to.UTC().Format(time.RFC3339), from.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("read wall events: %w", err)
	}
	defer rows.Close()
	var out []calendar.Event
	for rows.Next() {
		var e calendar.Event
		var start, end, who, created string
		if err := rows.Scan(&e.ID, &e.Title, &start, &end, &e.AllDay, &e.StartDate, &e.EndDate, &who, &e.AddedBy, &created); err != nil {
			return nil, fmt.Errorf("read wall events: %w", err)
		}
		e.Start, _ = time.Parse(time.RFC3339, start)
		e.End, _ = time.Parse(time.RFC3339, end)
		e.Created, _ = time.Parse(time.RFC3339, created)
		_ = json.Unmarshal([]byte(who), &e.Who)
		out = append(out, e)
	}
	return out, rows.Err()
}

// AddWallEvent stores an event added on the wall.
func (s *DB) AddWallEvent(ctx context.Context, e calendar.Event) error {
	who := e.Who
	if who == nil {
		who = []string{}
	}
	whoJSON, err := json.Marshal(who)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return writeWallEvent(ctx, s.db, e, string(whoJSON))
}

func writeWallEvent(ctx context.Context, x execer, e calendar.Event, whoJSON string) error {
	_, err := x.ExecContext(ctx, `INSERT INTO big_screen_events
		(id, title, start_at, end_at, all_day, start_date, end_date, who_json, added_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.Title, e.Start.UTC().Format(time.RFC3339), e.End.UTC().Format(time.RFC3339), e.AllDay,
		e.StartDate, e.EndDate, whoJSON, e.AddedBy, e.Created.UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("save wall event: %w", err)
	}
	return nil
}

// DeleteWallEvent removes an event added on the wall; false when it
// wasn't there.
func (s *DB) DeleteWallEvent(ctx context.Context, id string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM big_screen_events WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete wall event: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// copyWallEvents copies every wall event from src into the database at
// dst (a restore keeps them, like The Note).
func copyWallEvents(ctx context.Context, src querier, dst execer) error {
	evs, err := readWallEvents(ctx, src, time.Unix(0, 0), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return err
	}
	for _, e := range evs {
		who, _ := json.Marshal(append([]string{}, e.Who...))
		if err := writeWallEvent(ctx, dst, e, string(who)); err != nil {
			return err
		}
	}
	return nil
}
