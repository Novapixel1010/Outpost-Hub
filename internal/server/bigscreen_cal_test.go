package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const bcalKey = "bcal_ro_test-KEY-for-the-wall"

// fakeWallBeaconCal serves two events in any range: Sam's dentist (timed,
// tomorrow 10:30 local) and a camping weekend (all day). It records the
// calendar_id it was asked for.
func fakeWallBeaconCal(t *testing.T, asked *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bcalKey {
			http.Error(w, `{"error":{"code":"unauthorized","message":"bad key"}}`, 401)
			return
		}
		if r.Method != "GET" || r.URL.Path != "/api/v1/events" {
			http.NotFound(w, r)
			return
		}
		asked.Store(r.URL.Query().Get("calendar_id"))
		now := time.Now()
		y, m, d := now.Date()
		dentist := time.Date(y, m, d+1, 10, 30, 0, 0, now.Location())
		sat := time.Date(y, m, d+2, 0, 0, 0, 0, time.UTC)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"events": []map[string]any{
			{"id": 7, "title": "Sam's Dentist", "start": dentist.UTC().Format(time.RFC3339), "end": dentist.Add(time.Hour).UTC().Format(time.RFC3339)},
			{"id": 8, "title": "Weekend camping", "all_day": true, "start": sat.Format(time.RFC3339), "end": sat.AddDate(0, 0, 2).Format(time.RFC3339),
				"start_date": sat.Format(time.DateOnly), "end_date": sat.AddDate(0, 0, 2).Format(time.DateOnly)},
		}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestBigScreenCalendar(t *testing.T) {
	s, db := newTestServerStore(t)
	var asked atomic.Value
	bc := fakeWallBeaconCal(t, &asked)
	if rec := putBigScreen(s, `{"enabled":true,"members":[{"id":"sam","name":"Sam","pin":"2468"},{"id":"maya","name":"Maya","pin":"1357"},{"id":"leo","name":"Leo"}]}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	type listing struct {
		Status string     `json:"status"`
		Error  string     `json:"error"`
		Events []calEvent `json:"events"`
	}
	now := time.Now()
	today := dayStart(now)
	rng := "?start=" + today.Format(time.DateOnly) + "&end=" + today.AddDate(0, 0, 7).Format(time.DateOnly)
	list := func(cookies ...*http.Cookie) (listing, *httptest.ResponseRecorder) {
		rec := send(onLAN(s), "GET", "/api/big-screen/calendar"+rng, "", "", cookies...)
		var l listing
		json.Unmarshal(rec.Body.Bytes(), &l)
		return l, rec
	}
	if l, rec := list(); rec.Code != 200 || l.Status != "unconfigured" || len(l.Events) != 0 {
		t.Fatalf("unconfigured: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"?start=nope", "?start=2026-01-01&end=2025-12-01", "?start=2026-01-01&end=2026-06-01"} {
		if rec := send(onLAN(s), "GET", "/api/big-screen/calendar"+bad, "", ""); rec.Code != 400 {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}

	// Adding an event: same-origin JSON, a sound event, then the PIN.
	add := func(body string, h ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/big-screen/calendar/events", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(h); i += 2 {
			req.Header.Set(h[i], h[i+1])
		}
		rec := httptest.NewRecorder()
		onLAN(s).ServeHTTP(rec, req)
		return rec
	}
	day := today.AddDate(0, 0, 1).Format(time.DateOnly)
	movie := `{"member_id":"maya","pin":"1357","title":"  Movie night   Sam and Alex ","who":["sam","maya","sam"],"date":"` + day + `","start":"18:30","minutes":60}`
	if c := add(movie, "Origin", "https://evil.example").Code; c != 403 {
		t.Errorf("cross-origin: %d", c)
	}
	for name, body := range map[string]string{
		"no title":      `{"member_id":"maya","pin":"1357","title":" ","date":"` + day + `","start":"18:30","minutes":60}`,
		"bad time":      `{"member_id":"maya","pin":"1357","title":"x","date":"` + day + `","start":"25:00","minutes":60}`,
		"too long":      `{"member_id":"maya","pin":"1357","title":"x","date":"` + day + `","start":"18:30","minutes":2000}`,
		"long ago":      `{"member_id":"maya","pin":"1357","title":"x","date":"2001-01-01","all_day":true}`,
		"unknown who":   `{"member_id":"maya","pin":"1357","title":"x","who":["zed"],"date":"` + day + `","all_day":true}`,
		"unknown field": `{"member_id":"maya","pin":"1357","title":"x","date":"` + day + `","all_day":true,"color":"red"}`,
	} {
		if c := add(body).Code; c != 400 {
			t.Errorf("%s: %d", name, c)
		}
	}
	if c := add(strings.Replace(movie, `"1357"`, `"0000"`, 1)); c.Code != 403 || !strings.Contains(c.Body.String(), `"attempts_left": 2`) {
		t.Fatalf("wrong PIN: %d %s", c.Code, c.Body)
	}
	if c := add(strings.Replace(movie, `"maya"`, `"leo"`, 1)); c.Code != 409 || !strings.Contains(c.Body.String(), "no_pin") {
		t.Fatalf("no PIN set: %d %s", c.Code, c.Body)
	}
	// The PIN check on its own (the flow's first step) counts tries too.
	pin := func(body string) int {
		req := httptest.NewRequest("POST", "/api/big-screen/pin", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		onLAN(s).ServeHTTP(rec, req)
		return rec.Code
	}
	if c := pin(`{"member_id":"maya","pin":"1357"}`); c != 200 {
		t.Fatalf("pin check: %d", c)
	}
	if c := pin(`{"member_id":"maya","pin":"1358"}`); c != 403 {
		t.Fatalf("wrong pin check: %d", c)
	}
	ch, _, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	rec := add(movie)
	if rec.Code != 201 {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	var added struct {
		Event calEvent `json:"event"`
	}
	json.Unmarshal(rec.Body.Bytes(), &added)
	ev := added.Event
	start, _ := time.Parse(time.RFC3339, ev.Start)
	end, _ := time.Parse(time.RFC3339, ev.End)
	if ev.Title != "Movie night Sam and Alex" || ev.Source != "wall" || ev.AddedBy != "maya" || strings.Join(ev.Who, ",") != "sam,maya" ||
		start.In(now.Location()).Format("2006-01-02 15:04") != day+" 18:30" || end.Sub(start) != time.Hour || !strings.HasPrefix(ev.ID, "wall-") {
		t.Fatalf("added: %+v", ev)
	}
	select {
	case msg := <-ch:
		if !strings.Contains(string(msg), `"calendar"`) {
			t.Fatalf("event: %s", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no calendar refresh broadcast")
	}
	if l, _ := list(); l.Status != "unconfigured" || len(l.Events) != 1 || l.Events[0].ID != ev.ID {
		t.Fatalf("wall event listed: %+v", l)
	}

	// BeaconCal's events join the wall's; a name in a title gets a badge.
	if rec := putBigScreen(s, `{"beaconcal_url":"`+bc.URL+`/api/v1/","beaconcal_token":"`+bcalKey+`","beaconcal_calendar_id":" 3, 7 ,3"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	} else if strings.Contains(rec.Body.String(), bcalKey) {
		t.Fatal("key in the settings")
	}
	if b := db.Get().BigScreen; b.BeaconCalURL != bc.URL || b.BeaconCalCalendarID != "3,7" {
		t.Fatalf("saved: %q %q", b.BeaconCalURL, b.BeaconCalCalendarID)
	}
	l, rec := list()
	if l.Status != "ok" || len(l.Events) != 3 || strings.Contains(rec.Body.String(), bcalKey) || strings.Contains(rec.Body.String(), bc.URL) {
		t.Fatalf("merged: %s", rec.Body)
	}
	if got, _ := asked.Load().(string); got != "3,7" {
		t.Errorf("calendar_id %q", got)
	}
	var dentist, camping *calEvent
	for i := range l.Events {
		switch l.Events[i].Title {
		case "Sam's Dentist":
			dentist = &l.Events[i]
		case "Weekend camping":
			camping = &l.Events[i]
		}
	}
	if dentist == nil || strings.Join(dentist.Who, ",") != "sam" || !dentist.ReadOnly || dentist.Source != "beaconcal" {
		t.Fatalf("dentist: %+v", dentist)
	}
	if camping == nil || !camping.AllDay || camping.StartDate != today.AddDate(0, 0, 2).Format(time.DateOnly) || len(camping.Who) != 0 {
		t.Fatalf("camping: %+v", camping)
	}
	// BeaconCal failing: the wall's own events still show.
	putBigScreen(s, `{"beaconcal_token":"bcal_ro_wrong"}`)
	if l, _ := list(); l.Status != "error" || l.Error != "" || len(l.Events) != 1 {
		t.Fatalf("beaconcal down, anonymous: %+v", l)
	}
	if l, _ := list(signedIn()); l.Error == "" || strings.Contains(l.Error, "bcal_ro_wrong") {
		t.Fatalf("beaconcal down, admin: %+v", l)
	}

	// Undo: only the display that added it, only for a while.
	undo := func(id, addr string) int {
		req := httptest.NewRequest("POST", "/api/big-screen/calendar/events/"+id+"/undo", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := undo(ev.ID, "192.168.1.99:1000"); c != 410 {
		t.Errorf("undo from another display: %d", c)
	}
	if c := undo("bcal-7", "192.168.1.20:1000"); c != 410 {
		t.Errorf("undo BeaconCal's: %d", c)
	}
	if c := undo(ev.ID, "192.168.1.20:1000"); c != 200 {
		t.Fatalf("undo: %d", c)
	}
	if c := undo(ev.ID, "192.168.1.20:1000"); c != 410 {
		t.Errorf("undo twice: %d", c)
	}
	if evs, _ := db.WallEvents(t.Context(), today, today.AddDate(0, 0, 7)); len(evs) != 0 {
		t.Fatalf("still stored: %+v", evs)
	}

	// The calendar card turned off: the API goes too.
	putBigScreen(s, `{"show_calendar":false}`)
	if rec := send(onLAN(s), "GET", "/api/big-screen/calendar", "", ""); rec.Code != 404 {
		t.Errorf("calendar off: %d", rec.Code)
	}
	if c := add(movie).Code; c != 404 {
		t.Errorf("add while off: %d", c)
	}
}
