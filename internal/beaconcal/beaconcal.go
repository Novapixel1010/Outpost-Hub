// Package beaconcal reads events from a BeaconCal server's read-only
// external API, GET <base>/api/v1/events?start=…&end=… with the API key in
// an "Authorization: Bearer" header, and sorts them into the local dates
// of a month for the Time & Date add-on's calendar.
//
// BeaconCal sends start and end as RFC 3339 timestamps. All-day events
// also carry start_date and end_date (end exclusive), which are calendar
// dates independent of any time zone, so they are used as they are; timed
// events are placed on the days they cover in the viewer's time zone.
package beaconcal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	_ "time/tzdata" // time zone names work even without system zoneinfo
)

const (
	// EventsPath is the external API's event list, under the base URL.
	EventsPath = "/api/v1/events"
	// Timeout bounds one request to BeaconCal.
	Timeout = 4 * time.Second
	// MaxBody caps how much of a response is read.
	MaxBody = 4 << 20
	// Limit is the most events asked for in one month (BeaconCal's maximum).
	Limit = 5000
	// MaxTitleLen caps an event title as shown.
	MaxTitleLen = 120
	// MaxPerDay caps how many events one day lists.
	MaxPerDay = 20
	// MaxKeyLen bounds an API key's length.
	MaxKeyLen = 512
)

// requestTimeout is Timeout, shortened in tests.
var requestTimeout = Timeout

// Error kinds, for messages in the Admin panel and the calendar. Fetch's
// *FetchError matches them with errors.Is.
var (
	ErrUnauthorized = errors.New("BeaconCal refused the API key")
	ErrForbidden    = errors.New("the BeaconCal API key can't read those calendars")
	ErrNotFound     = errors.New("no BeaconCal API at that address (check the URL)")
	ErrTooLarge     = errors.New("BeaconCal's answer was too large")
	ErrBadResponse  = errors.New("BeaconCal's answer wasn't an event list")
)

// NormalizeURL checks a base URL and trims it: http or https, a host, no
// user name or password, query or fragment, and no trailing slash.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("enter BeaconCal's address, like https://cal.example.com")
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", errors.New("the address can't contain spaces")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%q isn't a valid URL", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("the address must start with http:// or https://")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", errors.New("the address needs a host name, like https://cal.example.com")
	}
	if u.User != nil {
		return "", errors.New("leave the user name and password out of the address; use the API key field")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", errors.New("the address can't have a ? query or # fragment")
	}
	u.Path = TrimAPIPath(strings.TrimRight(u.Path, "/"))
	u.RawPath = ""
	return u.String(), nil
}

// TrimAPIPath drops a pasted API path ("/api/v1/events", "/api/v1" or
// "/api") from the end of a base address: Fetch adds /api/v1/events
// itself.
func TrimAPIPath(base string) string {
	base = strings.TrimRight(base, "/")
	for _, suffix := range []string{EventsPath, "/api/v1", "/api"} {
		if strings.HasSuffix(strings.ToLower(base), suffix) {
			return strings.TrimRight(base[:len(base)-len(suffix)], "/")
		}
	}
	return base
}

// CleanKey trims an API key and checks it can go in a header.
func CleanKey(raw string) (string, error) {
	k := strings.TrimSpace(raw)
	if len(k) > MaxKeyLen || strings.ContainsFunc(k, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", errors.New("that doesn't look like a BeaconCal API key")
	}
	return k, nil
}

// Event is one event as BeaconCal's API returns it (the fields used).
type Event struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	AllDay    bool      `json:"all_day"`
	StartDate string    `json:"start_date"`
	EndDate   string    `json:"end_date"`
	// Description is the event's notes (BeaconCal with write access sends it).
	Description string `json:"description"`
}

type eventsResponse struct {
	Events    *[]Event `json:"events"`
	Truncated bool     `json:"truncated"`
}

// Fetch reads the events between start and end from base (as NormalizeURL
// returns it). The key is only ever sent in the Authorization header,
// never logged or put in an error. truncated is true when BeaconCal had
// more events than it sent. Errors are *FetchError, saying which step
// failed and what to check.
func Fetch(ctx context.Context, client *http.Client, base, key string, start, end time.Time) (events []Event, truncated bool, err error) {
	return FetchCalendars(ctx, client, base, key, start, end, "")
}

// FetchCalendars is Fetch limited to calendarIDs ("3" or "3,7"; "" for
// every calendar the key can read).
func FetchCalendars(ctx context.Context, client *http.Client, base, key string, start, end time.Time, calendarIDs string) (events []Event, truncated bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	base = TrimAPIPath(base)
	q := url.Values{}
	q.Set("start", start.UTC().Format(time.RFC3339))
	q.Set("end", end.UTC().Format(time.RFC3339))
	q.Set("limit", fmt.Sprint(Limit))
	if calendarIDs != "" {
		q.Set("calendar_id", calendarIDs)
	}
	target := base + EventsPath
	tr := &trace{began: time.Now()}
	fail := func(stage, msg string, cause error) error {
		return tr.fail(target, stage, msg, cause)
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, tr.clientTrace()), http.MethodGet, target+"?"+q.Encode(), nil)
	if err != nil {
		return nil, false, fail(StageRequest, "the BeaconCal address isn't usable", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, tr.transportError(target, req.URL, err)
	}
	defer resp.Body.Close()
	tr.status = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		detail := apiMessage(body)
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return nil, false, tr.wrap(fail(StageStatus, withDetail("BeaconCal refused the API key", detail)+
				" (create a key in BeaconCal under Admin → API Keys and paste it again)", nil), ErrUnauthorized)
		case http.StatusForbidden:
			return nil, false, tr.wrap(fail(StageStatus, withDetail("the BeaconCal API key can't read those calendars", detail), nil), ErrForbidden)
		case http.StatusNotFound:
			return nil, false, tr.wrap(fail(StageStatus, fmt.Sprintf("%s answered 404 Not Found for %s: the API URL should be BeaconCal's base address, like https://cal.example.com",
				req.URL.Host, EventsPath), nil), ErrNotFound)
		}
		if resp.StatusCode == http.StatusBadRequest && strings.Contains(string(body), "HTTP request to an HTTPS server") {
			return nil, false, fail(StageStatus, fmt.Sprintf("%s expects HTTPS: change the API URL to start with https://", req.URL.Host), nil)
		}
		return nil, false, fail(StageStatus, withDetail(fmt.Sprintf("BeaconCal answered %s", resp.Status), detail)+proxyHint(resp), nil)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, false, fail(StageRead, "the connection broke while reading BeaconCal's answer", err)
	}
	if len(body) > MaxBody {
		return nil, false, tr.wrap(fail(StageRead, fmt.Sprintf("BeaconCal's answer was larger than %d MB", MaxBody>>20), nil), ErrTooLarge)
	}
	var r eventsResponse
	if err := json.Unmarshal(body, &r); err != nil || r.Events == nil {
		ct := resp.Header.Get("Content-Type")
		msg := "BeaconCal's answer wasn't an event list"
		if !strings.Contains(ct, "json") {
			msg += fmt.Sprintf(" (it sent %s, not JSON: is the API URL BeaconCal itself, not a login page or another app?)", orDash(ct))
		}
		return nil, false, tr.wrap(fail(StageParse, msg, nil), ErrBadResponse)
	}
	tr.events = len(*r.Events)
	return *r.Events, r.Truncated, nil
}

// DayEvent is an event as one day of the calendar lists it.
type DayEvent struct {
	Title string `json:"title"`
	// Time describes when it happens that day: "All day", "15:00",
	// "15:00–16:30", "From 22:00" or "Until 02:00" (24-hour clock; the
	// browser reformats Start and End to the viewer's clock).
	Time   string `json:"time"`
	AllDay bool   `json:"all_day"`
	// Start and End are RFC 3339 in the viewer's time zone; empty for
	// all-day events.
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
	// Part is "single", "first", "middle" or "last": where this day falls
	// in an event that spans days.
	Part string `json:"part"`
}

// Month is the time range of month (first day 00:00 to the next month's
// first day 00:00) in loc.
func Month(year int, month time.Month, loc *time.Location) (start, end time.Time) {
	start = time.Date(year, month, 1, 0, 0, 0, 0, loc)
	return start, start.AddDate(0, 1, 0)
}

// Days sorts events into the dates ("2006-01-02") of the month starting
// at monthStart (as Month returns it), in monthStart's location. Days
// with no events are left out.
func Days(events []Event, monthStart time.Time) map[string][]DayEvent {
	loc := monthStart.Location()
	first := dateOf(monthStart)
	last := first.AddDate(0, 1, -1)
	type entry struct {
		DayEvent
		sortKey string
	}
	days := map[string][]entry{}
	add := func(d time.Time, e DayEvent, sortKey string) {
		k := d.Format(time.DateOnly)
		days[k] = append(days[k], entry{e, sortKey})
	}
	for _, ev := range events {
		title := cleanTitle(ev.Title)
		if ev.AllDay {
			from, to, ok := allDayRange(ev)
			if !ok {
				continue
			}
			d := from
			if d.Before(first) {
				d = first
			}
			for ; !d.After(to) && !d.After(last); d = d.AddDate(0, 0, 1) {
				add(d, DayEvent{Title: title, Time: "All day", AllDay: true, Part: part(d, from, to)}, "0")
			}
			continue
		}
		if ev.Start.IsZero() {
			continue
		}
		s := ev.Start.In(loc)
		e := ev.End.In(loc)
		if !e.After(s) {
			e = s
		}
		from := dateOf(s)
		// An event ending exactly at midnight doesn't reach into that day.
		lastInstant := e
		if e.After(s) {
			lastInstant = e.Add(-time.Nanosecond)
		}
		to := dateOf(lastInstant)
		d := from
		if d.Before(first) {
			d = first
		}
		for ; !d.After(to) && !d.After(last); d = d.AddDate(0, 0, 1) {
			de := DayEvent{Title: title, Start: s.Format(time.RFC3339), End: e.Format(time.RFC3339)}
			sortKey := "1"
			switch {
			case from.Equal(to):
				de.Part, de.Time = "single", s.Format("15:04")
				if e.After(s) {
					de.Time += "–" + e.Format("15:04")
				}
				sortKey += s.Format("15:04")
			case d.Equal(from):
				de.Part, de.Time = "first", "From "+s.Format("15:04")
				sortKey += s.Format("15:04")
			case d.Equal(to):
				de.Part, de.Time = "last", "Until "+e.Format("15:04")
				sortKey = "0" // runs from midnight: list it with the all-day ones
			default:
				de.Part, de.Time, de.AllDay = "middle", "All day", true
				sortKey = "0"
			}
			add(d, de, sortKey)
		}
	}
	out := make(map[string][]DayEvent, len(days))
	for k, list := range days {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].sortKey != list[j].sortKey {
				return list[i].sortKey < list[j].sortKey
			}
			return strings.ToLower(list[i].Title) < strings.ToLower(list[j].Title)
		})
		if len(list) > MaxPerDay {
			list = list[:MaxPerDay]
		}
		evs := make([]DayEvent, len(list))
		for i, e := range list {
			evs[i] = e.DayEvent
		}
		out[k] = evs
	}
	return out
}

// allDayRange returns the first and last date (inclusive) of an all-day
// event, as dates at UTC midnight.
func allDayRange(ev Event) (from, to time.Time, ok bool) {
	var err error
	if ev.StartDate != "" {
		if from, err = time.Parse(time.DateOnly, ev.StartDate); err != nil {
			return from, to, false
		}
	} else if !ev.Start.IsZero() {
		from = dateOf(ev.Start.UTC())
	} else {
		return from, to, false
	}
	var endEx time.Time
	switch {
	case ev.EndDate != "":
		if endEx, err = time.Parse(time.DateOnly, ev.EndDate); err != nil {
			return from, to, false
		}
	case !ev.End.IsZero():
		endEx = dateOf(ev.End.UTC())
	}
	to = endEx.AddDate(0, 0, -1) // end is exclusive
	if to.Before(from) {
		to = from
	}
	if to.Sub(from) > 400*24*time.Hour { // nonsense: show the first day only
		to = from
	}
	return from, to, true
}

// part says where d falls in an all-day event from..to.
func part(d, from, to time.Time) string {
	switch {
	case from.Equal(to):
		return "single"
	case d.Equal(from):
		return "first"
	case d.Equal(to):
		return "last"
	}
	return "middle"
}

// dateOf is t's calendar date as UTC midnight, so dates from any location
// compare and format alike.
func dateOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func cleanTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "(No title)"
	}
	if utf8.RuneCountInString(s) > MaxTitleLen {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:MaxTitleLen-1])) + "…"
	}
	return s
}
