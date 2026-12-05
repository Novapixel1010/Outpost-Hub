package beaconcal

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		" https://cal.example.com/ ": "https://cal.example.com",
		"http://10.0.0.5:8080/cal//": "http://10.0.0.5:8080/cal",
		// A pasted API path is dropped: Fetch adds it.
		"http://10.17.1.3:8081/api/v1/events": "http://10.17.1.3:8081",
		"https://beaconcal.example/api/v1/":   "https://beaconcal.example",
		"https://example.com/beaconcal/api":   "https://example.com/beaconcal",
		"https://example.com/API/V1/EVENTS":   "https://example.com",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "cal.example.com", "ftp://x", "javascript:alert(1)", "https://u:p@x", "https://x/?a=1", "https://x/#f", "https:///p", "https://x y"} {
		if got, err := NormalizeURL(bad); err == nil {
			t.Errorf("NormalizeURL(%q) = %q, want an error", bad, got)
		}
	}
}

func TestDaysTimezones(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	tokyo := mustLoc(t, "Asia/Tokyo")
	events := []Event{
		// 03:30 UTC on Dec 5 is still Dec 4 in New York, already Dec 5 in Tokyo.
		{Title: "Late call", Start: ts("2026-12-05T03:30:00Z"), End: ts("2026-12-05T04:00:00Z")},
		// All-day events keep their dates whatever the viewer's zone.
		{Title: "Holiday", AllDay: true, Start: ts("2026-12-24T00:00:00Z"), End: ts("2026-12-26T00:00:00Z"), StartDate: "2026-12-24", EndDate: "2026-12-26"},
	}
	nyStart, _ := Month(2026, time.December, ny)
	d := Days(events, nyStart)
	if got := d["2026-12-04"]; len(got) != 1 || got[0].Title != "Late call" || got[0].Time != "22:30–23:00" || got[0].Part != "single" {
		t.Fatalf("New York Dec 4: %+v", got)
	}
	if _, ok := d["2026-12-05"]; ok {
		t.Fatalf("New York: event also on Dec 5: %+v", d)
	}
	if got := d["2026-12-24"]; len(got) != 1 || !got[0].AllDay || got[0].Part != "first" {
		t.Fatalf("Holiday Dec 24: %+v", got)
	}
	if got := d["2026-12-25"]; len(got) != 1 || got[0].Part != "last" {
		t.Fatalf("Holiday Dec 25: %+v", got)
	}
	if _, ok := d["2026-12-26"]; ok {
		t.Fatal("all-day end date is exclusive")
	}

	tkStart, _ := Month(2026, time.December, tokyo)
	d = Days(events, tkStart)
	if got := d["2026-12-05"]; len(got) != 1 || got[0].Time != "12:30–13:00" || !strings.HasSuffix(got[0].Start, "+09:00") {
		t.Fatalf("Tokyo Dec 5: %+v", got)
	}
	if len(d["2026-12-24"]) != 1 || len(d["2026-12-25"]) != 1 {
		t.Fatalf("Tokyo holiday: %+v", d)
	}
}

func TestDaysMultiDay(t *testing.T) {
	utc := time.UTC
	start, _ := Month(2026, time.December, utc)
	events := []Event{
		{Title: "Trip", Start: ts("2026-11-29T18:00:00Z"), End: ts("2026-12-03T10:00:00Z")},
		{Title: "Night shift", Start: ts("2026-12-10T22:00:00Z"), End: ts("2026-12-11T00:00:00Z")}, // ends at midnight
		{Title: "New Year", AllDay: true, StartDate: "2026-12-31", EndDate: "2027-01-02"},
		{Title: "  Spaces\n and\tcontrol  ", Start: ts("2026-12-10T08:00:00Z"), End: ts("2026-12-10T08:00:00Z")},
	}
	d := Days(events, start)
	if _, ok := d["2026-11-30"]; ok {
		t.Fatal("days outside the month are left out")
	}
	for day, want := range map[string]string{"2026-12-01": "middle", "2026-12-02": "middle", "2026-12-03": "last"} {
		if got := d[day]; len(got) != 1 || got[0].Part != want {
			t.Errorf("Trip %s: %+v, want part %s", day, got, want)
		}
	}
	if got := d["2026-12-03"][0].Time; got != "Until 10:00" {
		t.Errorf("Trip last day time %q", got)
	}
	if _, ok := d["2026-12-11"]; ok {
		t.Errorf("event ending at midnight spills into the next day: %+v", d["2026-12-11"])
	}
	ten := d["2026-12-10"]
	if len(ten) != 2 || ten[0].Title != "Spaces and control" || ten[0].Time != "08:00" || ten[1].Time != "22:00–00:00" {
		t.Errorf("Dec 10 order/titles: %+v", ten)
	}
	if got := d["2026-12-31"]; len(got) != 1 || got[0].Part != "first" {
		t.Errorf("New Year: %+v", got)
	}
	if len(d) != 5 {
		t.Errorf("days with events: %d %v", len(d), d)
	}
}

// beacon is a fake BeaconCal /api/v1/events.
func beacon(t *testing.T, key string, calls *int32, body func(r *http.Request) string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			atomic.AddInt32(calls, 1)
		}
		if r.URL.Path != EventsPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"code":"unauthenticated"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body(r)))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetch(t *testing.T) {
	var gotQuery string
	srv := beacon(t, "bcal_ro_k", nil, func(r *http.Request) string {
		gotQuery = r.URL.RawQuery
		return `{"start":"x","events":[{"title":"Dentist","start":"2026-12-07T15:00:00Z","end":"2026-12-07T16:00:00Z","all_day":false}],"truncated":true}`
	})
	start, end := Month(2026, time.December, time.UTC)
	evs, trunc, err := Fetch(context.Background(), srv.Client(), srv.URL, "bcal_ro_k", start, end)
	if err != nil || len(evs) != 1 || evs[0].Title != "Dentist" || !trunc {
		t.Fatalf("Fetch: %+v %v %v", evs, trunc, err)
	}
	if !strings.Contains(gotQuery, "start=2026-12-01T00%3A00%3A00Z") || !strings.Contains(gotQuery, "end=2027-01-01T00%3A00%3A00Z") {
		t.Fatalf("query %q", gotQuery)
	}

	_, _, err = Fetch(context.Background(), srv.Client(), srv.URL, "wrong-key-xyz", start, end)
	if !errors.Is(err, ErrUnauthorized) || strings.Contains(err.Error(), "wrong-key-xyz") {
		t.Fatalf("bad key: %v", err)
	}
	_, _, err = Fetch(context.Background(), srv.Client(), srv.URL+"/nope", "bcal_ro_k", start, end)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong path: %v", err)
	}

	bad := beacon(t, "k", nil, func(*http.Request) string { return `<html>not json</html>` })
	if _, _, err := Fetch(context.Background(), bad.Client(), bad.URL, "k", start, end); !errors.Is(err, ErrBadResponse) {
		t.Fatalf("parse error: %v", err)
	}
	huge := beacon(t, "k", nil, func(*http.Request) string { return `{"events":[` + strings.Repeat(" ", MaxBody) + `]}` })
	if _, _, err := Fetch(context.Background(), huge.Client(), huge.URL, "k", start, end); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("huge: %v", err)
	}

	// Unreachable: a closed server.
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	_, _, err = Fetch(context.Background(), http.DefaultClient, gone.URL, "secret-key-123", start, end)
	if err == nil || !strings.Contains(err.Error(), "refused the connection") || strings.Contains(err.Error(), "secret-key-123") {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestCache(t *testing.T) {
	var calls int32
	fail := atomic.Bool{}
	srv := beacon(t, "k", &calls, func(*http.Request) string {
		if fail.Load() {
			return "oops"
		}
		return `{"events":[{"title":"A","start":"2026-12-07T15:00:00Z","end":"2026-12-07T16:00:00Z"}]}`
	})
	c := NewCache(srv.Client())
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	start, _ := Month(2026, time.December, time.UTC)
	ctx := context.Background()

	r := c.Month(ctx, srv.URL, "k", start)
	if r.Err != nil || len(r.Days["2026-12-07"]) != 1 {
		t.Fatalf("first: %+v", r)
	}
	c.Month(ctx, srv.URL, "k", start)
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("cached: %d calls", calls)
	}

	// After the TTL a failing refresh keeps the last good days and says so.
	now = now.Add(TTL + time.Second)
	fail.Store(true)
	r = c.Month(ctx, srv.URL, "k", start)
	if !errors.Is(r.Err, ErrBadResponse) || len(r.Days["2026-12-07"]) != 1 || atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("hiccup: %+v (%d calls)", r, calls)
	}
	// The failure is remembered for ErrorTTL.
	c.Month(ctx, srv.URL, "k", start)
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("error not cached: %d calls", calls)
	}

	// A different key is a different entry: it fails without days.
	r = c.Month(ctx, srv.URL, "other", start)
	if !errors.Is(r.Err, ErrUnauthorized) || len(r.Days) != 0 {
		t.Fatalf("other key: %+v", r)
	}

	// Many viewers at once: one fetch.
	fail.Store(false)
	c.Forget()
	atomic.StoreInt32(&calls, 0)
	jan, _ := Month(2027, time.January, time.UTC)
	done := make(chan struct{})
	for i := 0; i < 20; i++ {
		go func() { c.Month(ctx, srv.URL, "k", jan); done <- struct{}{} }()
	}
	for i := 0; i < 20; i++ {
		<-done
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("concurrent: %d calls", calls)
	}

	// The cache stays bounded.
	for m := 0; m < MaxEntries+10; m++ {
		s, _ := Month(2000+m/12, time.Month(m%12+1), time.UTC)
		c.Month(ctx, srv.URL, "k", s)
	}
	c.mu.RLock()
	n := len(c.entries)
	c.mu.RUnlock()
	if n > MaxEntries {
		t.Fatalf("%d entries", n)
	}
}
