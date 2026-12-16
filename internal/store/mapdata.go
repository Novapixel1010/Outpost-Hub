package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/floorplan"
)

// The Big Screen's Home Map: floor plans (big_screen_floors) and the pins
// placed on them (big_screen_map_pins). They're the household's own
// drawing rather than settings, so they live outside State; a restore
// brings them back from the backup when it has them.

const (
	// MaxMapFloors and MaxMapPins bound the map.
	MaxMapFloors = 8
	MaxMapPins   = 200 // per floor
	// MaxFloorName and MaxPinLabel are lengths in characters.
	MaxFloorName = 40
	MaxPinLabel  = 40
)

// The kinds of pin.
const (
	PinCandle   = "candle"   // a light: tapping it on the wall lights or snuffs it
	PinPresence = "presence" // someone (or the dogs) about
	PinMedia    = "media"    // a speaker or TV
)

// MapInputError is a pin or floor the store refuses (the caller's 400).
type MapInputError struct{ msg string }

func (e *MapInputError) Error() string { return e.msg }

func badMap(format string, args ...any) error { return &MapInputError{fmt.Sprintf(format, args...)} }

// ErrMapNotFound is a floor or pin that isn't there.
var ErrMapNotFound = errors.New("not found")

// MapFloor is one floor of the house.
type MapFloor struct {
	ID      string
	Name    string
	Sort    int
	Width   float64
	Height  float64
	Updated time.Time
}

// MapPin is one pin on a floor. X and Y are percentages (0–100) of the
// floor's drawing, from its top left.
type MapPin struct {
	ID       int64
	FloorID  string
	Label    string
	Kind     string
	EntityID string
	X, Y     float64
	Lit      bool
	Updated  time.Time
}

var entityRe = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)

// CleanMapPin checks a pin's fields and tidies them: the label trimmed,
// the position clamped to the drawing.
func CleanMapPin(p MapPin) (MapPin, error) {
	p.Label = strings.Join(strings.Fields(p.Label), " ")
	p.EntityID = strings.ToLower(strings.TrimSpace(p.EntityID))
	switch {
	case utf8.RuneCountInString(p.Label) > MaxPinLabel:
		return p, badMap("a pin's label can be at most %d characters", MaxPinLabel)
	case strings.ContainsFunc(p.Label, unicode.IsControl):
		return p, badMap("a pin's label can't contain control characters")
	case p.Kind != PinCandle && p.Kind != PinPresence && p.Kind != PinMedia:
		return p, badMap("a pin is a candle, presence or media")
	case p.EntityID != "" && (len(p.EntityID) > 255 || !entityRe.MatchString(p.EntityID)):
		return p, badMap("a Home Assistant entity id looks like light.kitchen")
	case math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0):
		return p, badMap("a pin needs a position on the floor")
	}
	p.X = math.Round(math.Min(100, math.Max(0, p.X))*100) / 100
	p.Y = math.Round(math.Min(100, math.Max(0, p.Y))*100) / 100
	if p.Kind != PinCandle {
		p.Lit = false
	}
	return p, nil
}

func cleanFloorName(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	switch {
	case name == "":
		return "", badMap("give the floor a name, like Ground floor")
	case utf8.RuneCountInString(name) > MaxFloorName:
		return "", badMap("a floor's name can be at most %d characters", MaxFloorName)
	case strings.ContainsFunc(name, unicode.IsControl):
		return "", badMap("a floor's name can't contain control characters")
	}
	return name, nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// MapFloors lists the floors in order.
func (s *DB) MapFloors(ctx context.Context) ([]MapFloor, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readFloors(ctx, s.db)
}

func readFloors(ctx context.Context, q querier) ([]MapFloor, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, sort_order, width, height, updated_at FROM big_screen_floors ORDER BY sort_order, id`)
	if err != nil {
		return nil, fmt.Errorf("read floors: %w", err)
	}
	defer rows.Close()
	out := []MapFloor{}
	for rows.Next() {
		var f MapFloor
		var updated string
		if err := rows.Scan(&f.ID, &f.Name, &f.Sort, &f.Width, &f.Height, &updated); err != nil {
			return nil, fmt.Errorf("read floors: %w", err)
		}
		f.Updated, _ = time.Parse(time.RFC3339Nano, updated)
		out = append(out, f)
	}
	return out, rows.Err()
}

// MapFloorSVG returns a floor's cleaned SVG.
func (s *DB) MapFloorSVG(ctx context.Context, id string) ([]byte, time.Time, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var svg, updated string
	err := s.db.QueryRowContext(ctx, `SELECT svg, updated_at FROM big_screen_floors WHERE id = ?`, id).Scan(&svg, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, ErrMapNotFound
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read floor: %w", err)
	}
	t, _ := time.Parse(time.RFC3339Nano, updated)
	return []byte(svg), t, nil
}

// AddMapFloor adds a floor after the others.
func (s *DB) AddMapFloor(ctx context.Context, name string, plan floorplan.Plan) (MapFloor, error) {
	name, err := cleanFloorName(name)
	if err != nil {
		return MapFloor{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MapFloor{}, err
	}
	defer tx.Rollback()
	floors, err := readFloors(ctx, tx)
	if err != nil {
		return MapFloor{}, err
	}
	if len(floors) >= MaxMapFloors {
		return MapFloor{}, badMap("the map can have at most %d floors", MaxMapFloors)
	}
	taken, sort := map[string]bool{}, 0
	for _, f := range floors {
		taken[f.ID] = true
		if strings.EqualFold(f.Name, name) {
			return MapFloor{}, badMap("there's already a floor called %q", f.Name)
		}
		sort = max(sort, f.Sort+1)
	}
	base := config.CardSlug(name)
	if base == "card" {
		base = "floor"
	}
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	f := MapFloor{ID: id, Name: name, Sort: sort, Width: plan.Width, Height: plan.Height}
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO big_screen_floors (id, name, sort_order, svg, width, height, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.Name, f.Sort, string(plan.SVG), f.Width, f.Height, at); err != nil {
		return MapFloor{}, fmt.Errorf("save floor: %w", err)
	}
	f.Updated, _ = time.Parse(time.RFC3339Nano, at)
	return f, tx.Commit()
}

// UpdateMapFloor renames a floor, replaces its drawing (its pins stay),
// or moves it; nil leaves that alone.
func (s *DB) UpdateMapFloor(ctx context.Context, id string, name *string, plan *floorplan.Plan, sort *int) (MapFloor, error) {
	var clean string
	if name != nil {
		n, err := cleanFloorName(*name)
		if err != nil {
			return MapFloor{}, err
		}
		clean = n
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MapFloor{}, err
	}
	defer tx.Rollback()
	floors, err := readFloors(ctx, tx)
	if err != nil {
		return MapFloor{}, err
	}
	var f *MapFloor
	for i := range floors {
		if floors[i].ID == id {
			f = &floors[i]
		} else if name != nil && strings.EqualFold(floors[i].Name, clean) {
			return MapFloor{}, badMap("there's already a floor called %q", floors[i].Name)
		}
	}
	if f == nil {
		return MapFloor{}, ErrMapNotFound
	}
	at := now()
	if name != nil {
		f.Name = clean
	}
	if sort != nil {
		f.Sort = *sort
	}
	if plan != nil {
		f.Width, f.Height = plan.Width, plan.Height
		_, err = tx.ExecContext(ctx, `UPDATE big_screen_floors SET name = ?, sort_order = ?, svg = ?, width = ?, height = ?, updated_at = ? WHERE id = ?`,
			f.Name, f.Sort, string(plan.SVG), f.Width, f.Height, at, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE big_screen_floors SET name = ?, sort_order = ?, updated_at = ? WHERE id = ?`, f.Name, f.Sort, at, id)
	}
	if err != nil {
		return MapFloor{}, fmt.Errorf("save floor: %w", err)
	}
	f.Updated, _ = time.Parse(time.RFC3339Nano, at)
	return *f, tx.Commit()
}

// DeleteMapFloor removes a floor and the pins on it.
func (s *DB) DeleteMapFloor(ctx context.Context, id string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM big_screen_floors WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete floor: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrMapNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM big_screen_map_pins WHERE floor_id = ?`, id); err != nil {
		return fmt.Errorf("delete floor: %w", err)
	}
	return tx.Commit()
}

// MapPins lists every pin, floor by floor.
func (s *DB) MapPins(ctx context.Context) ([]MapPin, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readPins(ctx, s.db, "")
}

func readPins(ctx context.Context, q querier, where string, args ...any) ([]MapPin, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, floor_id, label, kind, entity_id, x_pct, y_pct, lit, updated_at
		FROM big_screen_map_pins `+where+` ORDER BY floor_id, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read pins: %w", err)
	}
	defer rows.Close()
	out := []MapPin{}
	for rows.Next() {
		var p MapPin
		var updated string
		if err := rows.Scan(&p.ID, &p.FloorID, &p.Label, &p.Kind, &p.EntityID, &p.X, &p.Y, &p.Lit, &updated); err != nil {
			return nil, fmt.Errorf("read pins: %w", err)
		}
		p.Updated, _ = time.Parse(time.RFC3339Nano, updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

func readPin(ctx context.Context, q querier, id int64) (MapPin, error) {
	pins, err := readPins(ctx, q, "WHERE id = ?", id)
	if err != nil {
		return MapPin{}, err
	}
	if len(pins) == 0 {
		return MapPin{}, ErrMapNotFound
	}
	return pins[0], nil
}

// AddMapPin places a pin on a floor (its ID is ignored and assigned).
func (s *DB) AddMapPin(ctx context.Context, p MapPin) (MapPin, error) {
	p, err := CleanMapPin(p)
	if err != nil {
		return MapPin{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MapPin{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM big_screen_floors WHERE id = ?`, p.FloorID).Scan(&n); err != nil {
		return MapPin{}, err
	}
	if n == 0 {
		return MapPin{}, badMap("there's no floor with that id")
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM big_screen_map_pins WHERE floor_id = ?`, p.FloorID).Scan(&n); err != nil {
		return MapPin{}, err
	}
	if n >= MaxMapPins {
		return MapPin{}, badMap("a floor can have at most %d pins", MaxMapPins)
	}
	res, err := writePin(ctx, tx, p, false)
	if err != nil {
		return MapPin{}, err
	}
	p.ID, _ = res.LastInsertId()
	p, err = readPin(ctx, tx, p.ID)
	if err != nil {
		return MapPin{}, err
	}
	return p, tx.Commit()
}

func writePin(ctx context.Context, x execer, p MapPin, withID bool) (sql.Result, error) {
	var res sql.Result
	var err error
	if withID {
		res, err = x.ExecContext(ctx, `INSERT INTO big_screen_map_pins (id, floor_id, label, kind, entity_id, x_pct, y_pct, lit, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.FloorID, p.Label, p.Kind, p.EntityID, p.X, p.Y, p.Lit, now())
	} else {
		res, err = x.ExecContext(ctx, `INSERT INTO big_screen_map_pins (floor_id, label, kind, entity_id, x_pct, y_pct, lit, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, p.FloorID, p.Label, p.Kind, p.EntityID, p.X, p.Y, p.Lit, now())
	}
	if err != nil {
		return nil, fmt.Errorf("save pin: %w", err)
	}
	return res, nil
}

// UpdateMapPin changes a pin's label, kind, entity and position (it stays
// on its floor; a candle keeps whether it's lit).
func (s *DB) UpdateMapPin(ctx context.Context, p MapPin) (MapPin, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MapPin{}, err
	}
	defer tx.Rollback()
	cur, err := readPin(ctx, tx, p.ID)
	if err != nil {
		return MapPin{}, err
	}
	p.FloorID, p.Lit = cur.FloorID, cur.Lit
	if p, err = CleanMapPin(p); err != nil {
		return MapPin{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE big_screen_map_pins SET label = ?, kind = ?, entity_id = ?, x_pct = ?, y_pct = ?, lit = ?, updated_at = ? WHERE id = ?`,
		p.Label, p.Kind, p.EntityID, p.X, p.Y, p.Lit, now(), p.ID); err != nil {
		return MapPin{}, fmt.Errorf("save pin: %w", err)
	}
	if p, err = readPin(ctx, tx, p.ID); err != nil {
		return MapPin{}, err
	}
	return p, tx.Commit()
}

// DeleteMapPin removes a pin.
func (s *DB) DeleteMapPin(ctx context.Context, id int64) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM big_screen_map_pins WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete pin: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrMapNotFound
	}
	return nil
}

// SetCandle lights or snuffs a candle pin.
func (s *DB) SetCandle(ctx context.Context, id int64, lit bool) (MapPin, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res, err := s.db.ExecContext(ctx, `UPDATE big_screen_map_pins SET lit = ?, updated_at = ? WHERE id = ? AND kind = 'candle'`, lit, now(), id)
	if err != nil {
		return MapPin{}, fmt.Errorf("save pin: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return MapPin{}, ErrMapNotFound
	}
	return readPin(ctx, s.db, id)
}

// copyMap copies the floors and pins from src into dst, cleaning every
// drawing and pin again (a backup is outside data) and leaving out any
// that no longer pass or whose floor is missing.
func copyMap(ctx context.Context, src querier, dst execer) error {
	if _, err := dst.ExecContext(ctx, `DELETE FROM big_screen_map_pins`); err != nil {
		return err
	}
	if _, err := dst.ExecContext(ctx, `DELETE FROM big_screen_floors`); err != nil {
		return err
	}
	rows, err := src.QueryContext(ctx, `SELECT id, name, sort_order, svg, updated_at FROM big_screen_floors ORDER BY sort_order, id`)
	if err != nil {
		return fmt.Errorf("read floors: %w", err)
	}
	type floor struct {
		id, name, svg, updated string
		sort                   int
	}
	var floors []floor
	for rows.Next() {
		var f floor
		if err := rows.Scan(&f.id, &f.name, &f.sort, &f.svg, &f.updated); err != nil {
			rows.Close()
			return fmt.Errorf("read floors: %w", err)
		}
		floors = append(floors, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, f := range floors {
		name, err := cleanFloorName(f.name)
		if err != nil || !config.ValidCardID(f.id) || len(kept) >= MaxMapFloors {
			continue
		}
		plan, err := floorplan.Clean([]byte(f.svg))
		if err != nil {
			continue
		}
		if _, err := dst.ExecContext(ctx, `INSERT INTO big_screen_floors (id, name, sort_order, svg, width, height, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			f.id, name, f.sort, string(plan.SVG), plan.Width, plan.Height, f.updated); err != nil {
			return fmt.Errorf("save floor: %w", err)
		}
		kept[f.id] = true
	}
	pins, err := readPins(ctx, src, "")
	if err != nil {
		return err
	}
	perFloor := map[string]int{}
	for _, p := range pins {
		lit := p.Lit
		p, err := CleanMapPin(p)
		if err != nil || !kept[p.FloorID] || perFloor[p.FloorID] >= MaxMapPins {
			continue
		}
		p.Lit = lit && p.Kind == PinCandle
		perFloor[p.FloorID]++
		if _, err := writePin(ctx, dst, p, true); err != nil {
			return err
		}
	}
	return nil
}

// hasTable reports whether the database has the table.
func hasTable(ctx context.Context, q querier, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}
