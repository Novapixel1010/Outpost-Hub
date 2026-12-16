package calendar

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type memStore struct{ evs []Event }

func (m *memStore) WallEvents(_ context.Context, from, to time.Time) ([]Event, error) {
	return append([]Event(nil), m.evs...), nil
}
func (m *memStore) AddWallEvent(_ context.Context, e Event) error {
	m.evs = append(m.evs, e)
	return nil
}
func (m *memStore) DeleteWallEvent(_ context.Context, id string) (bool, error) {
	for i, e := range m.evs {
		if e.ID == id {
			m.evs = append(m.evs[:i], m.evs[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func TestCombined(t *testing.T) {
	ctx := context.Background()
	loc := time.FixedZone("here", -5*3600)
	day := time.Date(2026, 12, 17, 0, 0, 0, 0, loc)
	bc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			http.Error(w, "no", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"events":[{"id":3,"title":" Library   story time ","start":"2026-12-17T15:00:00Z","end":"2026-12-17T16:00:00Z"},
			{"id":4,"title":"Far away","start":"2027-03-01T15:00:00Z","end":"2027-03-01T16:00:00Z"}]}`))
	}))
	defer bc.Close()
	store := &memStore{}
	c := Combined{Read: BeaconCal{Client: bc.Client(), Base: bc.URL, Key: "good"}, Write: Local{Store: store}}

	if _, err := c.CreateEvent(ctx, Event{Title: "   "}); err == nil {
		t.Fatal("blank title accepted")
	}
	if _, err := c.CreateEvent(ctx, Event{Title: "x", Start: day.Add(time.Hour), End: day}); err == nil {
		t.Fatal("ends before it starts")
	}
	timed, err := c.CreateEvent(ctx, Event{Title: "Movie night", Start: day.Add(18*time.Hour + 30*time.Minute), End: day.Add(19*time.Hour + 30*time.Minute), Who: []string{"sam"}})
	if err != nil || !strings.HasPrefix(timed.ID, WallPrefix) || timed.Source != "wall" {
		t.Fatal(timed, err)
	}
	allDay, err := c.CreateEvent(ctx, Event{Title: "Camping", AllDay: true, Start: day.Add(5 * time.Hour)})
	if err != nil || allDay.StartDate != "2026-12-17" || allDay.EndDate != "2026-12-18" {
		t.Fatal(allDay, err)
	}
	evs, err := c.ListEvents(ctx, day, day.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range evs {
		got = append(got, e.Title+"/"+e.Source)
	}
	if strings.Join(got, ", ") != "Camping/wall, Library story time/beaconcal, Movie night/wall" {
		t.Fatalf("order: %v", got)
	}
	if err := c.DeleteEvent(ctx, "bcal-3"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("delete BeaconCal's: %v", err)
	}
	if err := c.DeleteEvent(ctx, timed.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteEvent(ctx, timed.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	// BeaconCal refusing the key: the wall's events still come back.
	c.Read = BeaconCal{Client: bc.Client(), Base: bc.URL, Key: "bad"}
	if evs, err := c.ListEvents(ctx, day, day.AddDate(0, 0, 1)); err == nil || len(evs) != 1 || evs[0].Title != "Camping" {
		t.Fatalf("beaconcal down: %v %v", evs, err)
	}
	c.Read = nil
	if evs, err := c.ListEvents(ctx, day, day.AddDate(0, 0, 1)); !errors.Is(err, ErrUnconfigured) || len(evs) != 1 {
		t.Fatalf("no beaconcal: %v %v", evs, err)
	}
}

func TestDescriptionRoundTrip(t *testing.T) {
	b := BeaconCal{Names: map[string]string{"sam": "Sam", "maya": "Maya Lee"}}
	d := b.describe([]string{"maya", "sam", "zed"}, "sam")
	if d != "For: Maya Lee, Sam\nAdded on the Outpost Hub wall by Sam" {
		t.Fatalf("describe: %q", d)
	}
	who, by := b.readDescription("Bring snacks\nfor: maya lee, SAM, Someone else\nAdded on the Outpost Hub wall by Sam")
	if strings.Join(who, ",") != "maya,sam" || by != "sam" {
		t.Fatalf("read back: %v %q", who, by)
	}
	if who, by := b.readDescription("Just notes"); who != nil || by != "" {
		t.Fatalf("plain notes: %v %q", who, by)
	}
	// Without a calendar to write to, BeaconCal stays read only.
	c := Combined{Read: BeaconCal{Base: "http://x", Key: "k"}}
	if err := c.DeleteEvent(t.Context(), "bcal-5"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("delete read-only: %v", err)
	}
	if _, err := (BeaconCal{Base: "http://x", Key: "k"}).CreateEvent(t.Context(), Event{Title: "x"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("create read-only: %v", err)
	}
}
