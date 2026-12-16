// Package calendar is the Big Screen's calendar: a Provider lists, adds
// and removes events. BeaconCal (a read-only calendar API) supplies the
// family's events; events added on the wall display are kept in Outpost
// Hub's own database, since BeaconCal can't be written to. Combined puts
// the two together.
package calendar

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/beaconcal"
)

// Limits on events added from the wall.
const (
	MaxTitleLen = 80
	MaxWho      = 12
	// MaxRange is the longest span one ListEvents call may cover.
	MaxRange = 62 * 24 * time.Hour
	// WallPrefix starts the id of every event added on the wall.
	WallPrefix = "wall-"
)

// Errors.
var (
	// ErrReadOnly is DeleteEvent on an event the provider can't change.
	ErrReadOnly = errors.New("that event comes from BeaconCal, which is read only: change it in your calendar")
	// ErrNotFound is DeleteEvent on an event that isn't there.
	ErrNotFound = errors.New("that event isn't on the calendar any more")
	// ErrUnconfigured is a provider with nothing to read.
	ErrUnconfigured = errors.New("the calendar isn't set up")
)

// Event is one event. Timed events have Start and End; all-day events
// have StartDate and EndDate (calendar dates, EndDate exclusive) and
// Start/End at local midnight.
type Event struct {
	ID        string
	Title     string
	Start     time.Time
	End       time.Time
	AllDay    bool
	StartDate string // "2006-01-02", all-day events only
	EndDate   string // exclusive
	// Who lists the roster ids of the people it's for (empty: the family).
	Who []string
	// AddedBy is the roster id of whoever added it on the wall.
	AddedBy string
	// Source is "beaconcal" or "wall"; ReadOnly is true for BeaconCal's.
	Source   string
	ReadOnly bool
	// Created is when it was added on the wall (zero for BeaconCal's).
	Created time.Time
}

// Provider is a calendar.
type Provider interface {
	// ListEvents returns the events overlapping [from, to), sorted.
	ListEvents(ctx context.Context, from, to time.Time) ([]Event, error)
	// CreateEvent adds an event and returns it with its id.
	CreateEvent(ctx context.Context, e Event) (Event, error)
	// DeleteEvent removes an event by id.
	DeleteEvent(ctx context.Context, id string) error
}

// Sort orders events: by day, all-day ones first, then by start time and
// title.
func Sort(events []Event) {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if !a.Start.Equal(b.Start) {
			ad, bd := a.Start.Format(time.DateOnly), b.Start.Format(time.DateOnly)
			if ad != bd {
				return ad < bd
			}
			if a.AllDay != b.AllDay {
				return a.AllDay
			}
			return a.Start.Before(b.Start)
		}
		if a.AllDay != b.AllDay {
			return a.AllDay
		}
		return a.Title < b.Title
	})
}

// overlaps reports whether e touches [from, to).
func overlaps(e Event, from, to time.Time) bool {
	end := e.End
	if !end.After(e.Start) {
		end = e.Start.Add(time.Minute)
	}
	return e.Start.Before(to) && end.After(from)
}

// CleanTitle checks an event title typed on the wall.
func CleanTitle(raw string) (string, error) {
	t := strings.Join(strings.Fields(raw), " ")
	switch {
	case t == "":
		return "", errors.New("give the event a name")
	case utf8.RuneCountInString(t) > MaxTitleLen:
		return "", fmt.Errorf("the name can be at most %d letters", MaxTitleLen)
	case strings.ContainsFunc(t, unicode.IsControl):
		return "", errors.New("the name has characters that can't be shown")
	}
	return t, nil
}

// ---- BeaconCal ----------------------------------------------------------

// BeaconCal reads events from BeaconCal's read-only API.
type BeaconCal struct {
	Client      *http.Client
	Base, Key   string
	CalendarIDs string // "" for every calendar the key can read
}

// Configured reports whether there's an address and key.
func (b BeaconCal) Configured() bool { return b.Base != "" && b.Key != "" }

// ListEvents implements Provider.
func (b BeaconCal) ListEvents(ctx context.Context, from, to time.Time) ([]Event, error) {
	if !b.Configured() {
		return nil, ErrUnconfigured
	}
	raw, _, err := beaconcal.FetchCalendars(ctx, b.Client, b.Base, b.Key, from, to, b.CalendarIDs)
	if err != nil {
		return nil, err
	}
	loc := from.Location()
	out := make([]Event, 0, len(raw))
	for _, r := range raw {
		e := Event{ID: fmt.Sprintf("bcal-%d", r.ID), Title: strings.Join(strings.Fields(r.Title), " "), Source: "beaconcal", ReadOnly: true}
		if e.Title == "" {
			e.Title = "(no title)"
		}
		if r.AllDay {
			s, err1 := time.ParseInLocation(time.DateOnly, r.StartDate, loc)
			en, err2 := time.ParseInLocation(time.DateOnly, r.EndDate, loc)
			if err1 != nil {
				if r.Start.IsZero() {
					continue
				}
				s = dayOf(r.Start.In(loc))
			}
			if err2 != nil || !en.After(s) {
				en = s.AddDate(0, 0, 1)
			}
			e.AllDay, e.Start, e.End = true, s, en
			e.StartDate, e.EndDate = s.Format(time.DateOnly), en.Format(time.DateOnly)
		} else {
			if r.Start.IsZero() {
				continue
			}
			e.Start, e.End = r.Start.In(loc), r.End.In(loc)
			if e.End.Before(e.Start) {
				e.End = e.Start
			}
		}
		if overlaps(e, from, to) {
			out = append(out, e)
		}
	}
	Sort(out)
	return out, nil
}

// CreateEvent implements Provider: BeaconCal is read only.
func (BeaconCal) CreateEvent(context.Context, Event) (Event, error) { return Event{}, ErrReadOnly }

// DeleteEvent implements Provider: BeaconCal is read only.
func (BeaconCal) DeleteEvent(context.Context, string) error { return ErrReadOnly }

func dayOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// ---- Events added on the wall ------------------------------------------

// Store keeps the events added on the wall (internal/store implements it).
type Store interface {
	WallEvents(ctx context.Context, from, to time.Time) ([]Event, error)
	AddWallEvent(ctx context.Context, e Event) error
	DeleteWallEvent(ctx context.Context, id string) (bool, error)
}

// Local is a Provider over a Store.
type Local struct {
	Store Store
	Now   func() time.Time
}

// ListEvents implements Provider.
func (l Local) ListEvents(ctx context.Context, from, to time.Time) ([]Event, error) {
	evs, err := l.Store.WallEvents(ctx, from, to)
	if err != nil {
		return nil, err
	}
	out := evs[:0]
	for _, e := range evs {
		e.Start, e.End = e.Start.In(from.Location()), e.End.In(from.Location())
		if e.AllDay {
			// All-day events are calendar dates, the same in any zone.
			if s, err := time.ParseInLocation(time.DateOnly, e.StartDate, from.Location()); err == nil {
				e.Start = s
			}
			if en, err := time.ParseInLocation(time.DateOnly, e.EndDate, from.Location()); err == nil {
				e.End = en
			}
		}
		e.Source = "wall"
		if overlaps(e, from, to) {
			out = append(out, e)
		}
	}
	Sort(out)
	return out, nil
}

// CreateEvent implements Provider.
func (l Local) CreateEvent(ctx context.Context, e Event) (Event, error) {
	t, err := CleanTitle(e.Title)
	if err != nil {
		return Event{}, err
	}
	e.Title = t
	if len(e.Who) > MaxWho {
		return Event{}, fmt.Errorf("an event can be for at most %d people", MaxWho)
	}
	if e.AllDay {
		s := dayOf(e.Start)
		en := dayOf(e.End)
		if !en.After(s) {
			en = s.AddDate(0, 0, 1)
		}
		e.Start, e.End = s, en
		e.StartDate, e.EndDate = s.Format(time.DateOnly), en.Format(time.DateOnly)
	} else {
		if !e.End.After(e.Start) {
			return Event{}, errors.New("the event has to end after it starts")
		}
		e.StartDate, e.EndDate = "", ""
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Event{}, err
	}
	now := time.Now
	if l.Now != nil {
		now = l.Now
	}
	e.ID, e.Source, e.ReadOnly, e.Created = WallPrefix+hex.EncodeToString(b[:]), "wall", false, now()
	if err := l.Store.AddWallEvent(ctx, e); err != nil {
		return Event{}, err
	}
	return e, nil
}

// DeleteEvent implements Provider.
func (l Local) DeleteEvent(ctx context.Context, id string) error {
	if !strings.HasPrefix(id, WallPrefix) {
		return ErrReadOnly
	}
	ok, err := l.Store.DeleteWallEvent(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// ---- Both together -----------------------------------------------------

// Combined lists BeaconCal's events and the wall's together, and adds and
// removes events on the wall. When BeaconCal fails, ListEvents still
// returns the wall's events, with the error.
type Combined struct {
	Read  Provider // BeaconCal (read only); nil for none
	Write Local
}

// ListEvents implements Provider. err is BeaconCal's error (or
// ErrUnconfigured) when the wall's own events are all there is.
func (c Combined) ListEvents(ctx context.Context, from, to time.Time) ([]Event, error) {
	local, err := c.Write.ListEvents(ctx, from, to)
	if err != nil {
		return nil, err
	}
	var remote []Event
	rerr := ErrUnconfigured
	if c.Read != nil {
		remote, rerr = c.Read.ListEvents(ctx, from, to)
	}
	all := make([]Event, 0, len(remote)+len(local)) // never nil: the wall's events were read
	all = append(append(all, remote...), local...)
	Sort(all)
	return all, rerr
}

// CreateEvent implements Provider.
func (c Combined) CreateEvent(ctx context.Context, e Event) (Event, error) {
	return c.Write.CreateEvent(ctx, e)
}

// DeleteEvent implements Provider.
func (c Combined) DeleteEvent(ctx context.Context, id string) error {
	return c.Write.DeleteEvent(ctx, id)
}
