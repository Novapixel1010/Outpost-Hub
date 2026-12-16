package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/floorplan"
)

func plan(t *testing.T, w string) floorplan.Plan {
	t.Helper()
	p, err := floorplan.Clean([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ` + w + ` 100"><path d="M0 0 H10"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMapFloorsAndPins(t *testing.T) {
	db := openTest(t, t.TempDir(), seedBase())
	ctx := context.Background()
	ground, err := db.AddMapFloor(ctx, "  Ground   floor ", plan(t, "200"))
	if err != nil || ground.ID != "ground-floor" || ground.Name != "Ground floor" || ground.Width != 200 {
		t.Fatalf("add: %+v %v", ground, err)
	}
	up, err := db.AddMapFloor(ctx, "Upstairs", plan(t, "150"))
	if err != nil || up.Sort != ground.Sort+1 {
		t.Fatalf("second floor: %+v %v", up, err)
	}
	var bad *MapInputError
	if _, err := db.AddMapFloor(ctx, "ground FLOOR", plan(t, "1")); !errors.As(err, &bad) {
		t.Errorf("same name: %v", err)
	}
	if _, err := db.AddMapFloor(ctx, "", plan(t, "1")); !errors.As(err, &bad) {
		t.Errorf("no name: %v", err)
	}

	p, err := db.AddMapPin(ctx, MapPin{FloorID: ground.ID, Label: " Kitchen  lamp ", Kind: PinCandle, EntityID: "Light.Kitchen", X: 120.5, Y: -3, Lit: true})
	if err != nil || p.ID == 0 || p.Label != "Kitchen lamp" || p.EntityID != "light.kitchen" || p.X != 100 || p.Y != 0 || !p.Lit {
		t.Fatalf("pin: %+v %v", p, err)
	}
	for name, in := range map[string]MapPin{
		"kind":   {FloorID: ground.ID, Kind: "lamp", X: 1, Y: 1},
		"entity": {FloorID: ground.ID, Kind: PinMedia, EntityID: "not an entity", X: 1, Y: 1},
		"floor":  {FloorID: "attic", Kind: PinMedia, X: 1, Y: 1},
		"label":  {FloorID: ground.ID, Kind: PinMedia, Label: strings.Repeat("x", MaxPinLabel+1)},
	} {
		if _, err := db.AddMapPin(ctx, in); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dog, err := db.AddMapPin(ctx, MapPin{FloorID: up.ID, Label: "Dog bed", Kind: PinPresence, X: 40, Y: 60, Lit: true})
	if err != nil || dog.Lit {
		t.Fatalf("presence pin: %+v %v", dog, err)
	}
	// Moving and relabelling keeps the floor and whether it's lit.
	moved, err := db.UpdateMapPin(ctx, MapPin{ID: p.ID, FloorID: up.ID, Label: "Lamp", Kind: PinCandle, X: 33.333, Y: 66.666})
	if err != nil || moved.FloorID != ground.ID || !moved.Lit || moved.X != 33.33 || moved.Y != 66.67 || moved.Label != "Lamp" {
		t.Fatalf("update: %+v %v", moved, err)
	}
	if _, err := db.UpdateMapPin(ctx, MapPin{ID: 999, Kind: PinCandle}); !errors.Is(err, ErrMapNotFound) {
		t.Errorf("update missing: %v", err)
	}
	if c, err := db.SetCandle(ctx, p.ID, false); err != nil || c.Lit {
		t.Fatalf("snuff: %+v %v", c, err)
	}
	if _, err := db.SetCandle(ctx, dog.ID, true); !errors.Is(err, ErrMapNotFound) {
		t.Errorf("light a presence pin: %v", err)
	}

	// Replacing the drawing keeps the pins.
	wider := plan(t, "400")
	f, err := db.UpdateMapFloor(ctx, ground.ID, nil, &wider, nil)
	if err != nil || f.Width != 400 || f.Name != "Ground floor" {
		t.Fatalf("replace: %+v %v", f, err)
	}
	svg, _, err := db.MapFloorSVG(ctx, ground.ID)
	if err != nil || !strings.Contains(string(svg), `viewBox="0 0 400 100"`) {
		t.Fatalf("svg: %s %v", svg, err)
	}
	if pins, _ := db.MapPins(ctx); len(pins) != 2 {
		t.Fatalf("pins after replace: %+v", pins)
	}
	name := "Main floor"
	if f, err := db.UpdateMapFloor(ctx, ground.ID, &name, nil, nil); err != nil || f.Name != name {
		t.Fatalf("rename: %+v %v", f, err)
	}
	up2 := "upstairs"
	if _, err := db.UpdateMapFloor(ctx, ground.ID, &up2, nil, nil); !errors.As(err, &bad) {
		t.Errorf("rename onto another: %v", err)
	}

	// Backup and restore bring the map back; deleting a floor takes its pins.
	snap := backupBytes(t, db)
	if err := db.DeleteMapFloor(ctx, up.ID); err != nil {
		t.Fatal(err)
	}
	if pins, _ := db.MapPins(ctx); len(pins) != 1 {
		t.Fatalf("pins after delete: %+v", pins)
	}
	if err := db.DeleteMapFloor(ctx, up.ID); !errors.Is(err, ErrMapNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	if err := db.Restore(ctx, bytes.NewReader(snap)); err != nil {
		t.Fatal(err)
	}
	floors, _ := db.MapFloors(ctx)
	pins, _ := db.MapPins(ctx)
	if len(floors) != 2 || floors[0].Name != "Main floor" || floors[1].ID != "upstairs" || len(pins) != 2 || pins[0].Label != "Lamp" {
		t.Fatalf("restored: %+v %+v", floors, pins)
	}
}

// A backup from before the map keeps the current floors, and a backup's
// drawings are cleaned again on the way in.
func TestRestoreMapFromOldAndTamperedBackups(t *testing.T) {
	db := openTest(t, t.TempDir(), seedBase())
	ctx := context.Background()
	if _, err := db.AddMapFloor(ctx, "Ground", plan(t, "100")); err != nil {
		t.Fatal(err)
	}
	snap := backupBytes(t, db)

	// Tamper: a script in the stored SVG, and a pin on a floor that isn't there.
	dir := t.TempDir()
	tampered := filepath.Join(dir, "b.db")
	writeFile(t, tampered, snap)
	raw, err := sql.Open("sqlite", tampered)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE big_screen_floors SET svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 5 5"><script>alert(1)</script><rect width="1" height="1" onclick="x()"/></svg>'`,
		`INSERT INTO big_screen_map_pins (floor_id, label, kind, x_pct, y_pct, updated_at) VALUES ('nowhere', 'x', 'candle', 1, 1, '')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	if err := db.Restore(ctx, bytes.NewReader(readFile(t, tampered))); err != nil {
		t.Fatal(err)
	}
	svg, _, err := db.MapFloorSVG(ctx, "ground")
	if err != nil || strings.Contains(string(svg), "script") || strings.Contains(string(svg), "onclick") || !strings.Contains(string(svg), "<rect") {
		t.Fatalf("tampered svg: %s %v", svg, err)
	}
	if pins, _ := db.MapPins(ctx); len(pins) != 0 {
		t.Fatalf("orphan pin restored: %+v", pins)
	}

	// A backup without the map tables (before version 14) keeps the current map.
	old := filepath.Join(dir, "old.db")
	writeFile(t, old, snap)
	raw, _ = sql.Open("sqlite", old)
	for _, q := range []string{`DROP TABLE big_screen_map_pins`, `DROP TABLE big_screen_floors`, `PRAGMA user_version = 13`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	if _, err := db.AddMapFloor(ctx, "Attic", plan(t, "100")); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(ctx, bytes.NewReader(readFile(t, old))); err != nil {
		t.Fatal(err)
	}
	if floors, _ := db.MapFloors(ctx); len(floors) != 2 {
		t.Fatalf("old backup changed the map: %+v", floors)
	}
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
