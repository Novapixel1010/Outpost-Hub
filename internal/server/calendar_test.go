package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const calKey = "bcal_ro_SECRET-key-456"

// fakeBeaconCal answers /api/v1/events for calKey; status overrides it.
func fakeBeaconCal(t *testing.T, status *atomic.Int32, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/v1/events" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+calKey {
			http.Error(w, `{"error":{"code":"unauthenticated"}}`, 401)
			return
		}
		if code := status.Load(); code != 0 {
			http.Error(w, "nope", int(code))
			return
		}
		start, _ := time.Parse(time.RFC3339, r.URL.Query().Get("start"))
		// Events relative to the month asked for: the 5th at 03:30 UTC (the
		// 4th in New York), and an all-day event on the 24th and 25th.
		y, m, _ := start.UTC().AddDate(0, 0, 10).Date()
		day := func(d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
		json.NewEncoder(w).Encode(map[string]any{
			"events": []map[string]any{
				{"title": "Late call <b>", "start": day(5).Add(210 * time.Minute), "end": day(5).Add(240 * time.Minute), "all_day": false},
				{"title": "Holiday", "start": day(24), "end": day(26), "all_day": true,
					"start_date": day(24).Format(time.DateOnly), "end_date": day(26).Format(time.DateOnly)},
			},
			"truncated": false,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCalendarSettingsAuthAndValidation(t *testing.T) {
	s, db := newTestServerStore(t)
	body := `{"calendar_sync_enabled":true,"calendar_url":"http://x","calendar_api_key":"k"}`
	for _, m := range []string{"PUT", "POST"} {
		if rec := send(s, m, "/api/addons", "application/json", body); rec.Code != 401 {
			t.Errorf("anonymous %s: %d", m, rec.Code)
		}
	}
	if a := db.Get().Addons; a.CalendarSyncEnabled || a.CalendarURL != "" || a.CalendarAPIKey != "" {
		t.Fatalf("anonymous request saved %v", a)
	}
	for body, want := range map[string]string{
		`{"calendar_sync_enabled":true}`:                                                             "address and an API key",
		`{"calendar_sync_enabled":true,"calendar_url":"https://c.example"}`:                          "address and an API key",
		`{"calendar_url":"ftp://c.example"}`:                                                         "http:// or https://",
		`{"calendar_url":"https://u:p@c.example"}`:                                                   "API key field",
		`{"calendar_url":"https://c.example/#x"}`:                                                    "fragment",
		`{"calendar_api_key":"a b"}`:                                                                 "look like a BeaconCal API key",
		`{"calendar_api_key":"` + strings.Repeat("a", 600) + `"}`:                                    "look like a BeaconCal API key",
		`{"calendar_sync_enabled":true,"calendar_url":"javascript:alert(1)","calendar_api_key":"k"}`: "http:// or https://",
	} {
		if rec := putAddons(s, body); rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%.60s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if a := db.Get().Addons; a.CalendarSyncEnabled || a.CalendarURL != "" || a.CalendarAPIKey != "" {
		t.Fatalf("a rejected save changed %v", a)
	}
	// Off: the endpoint and the button aren't there.
	if rec := getAnon(s, "/api/addons/calendar"); rec.Code != 404 {
		t.Fatalf("calendar while off: %d", rec.Code)
	}
}

func TestCalendarSync(t *testing.T) {
	var status, calls atomic.Int32
	cal := fakeBeaconCal(t, &status, &calls)
	s, db := newTestServerStore(t)
	var logs bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))

	// Saving turns it on, trims the address and checks BeaconCal.
	rec := putAddons(s, `{"clock_enabled":true,"calendar_sync_enabled":true,"calendar_url":" `+cal.URL+`/ ","calendar_api_key":" `+calKey+` "}`)
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var res map[string]any
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res["calendar_url"] != cal.URL || res["calendar_api_key_set"] != true || res["calendar_sync_enabled"] != true {
		t.Fatalf("answer: %s", rec.Body)
	}
	if c, _ := res["calendar_check"].(map[string]any); c["ok"] != true {
		t.Fatalf("check: %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), calKey) {
		t.Fatal("the key came back")
	}
	if a := db.Get().Addons; a.CalendarAPIKey != calKey || a.CalendarURL != cal.URL {
		t.Fatalf("saved %v", a)
	}

	// The page gets the button, never the key or the address.
	page := getAnon(s, "/").Body.String()
	if !strings.Contains(page, `aria-controls="addon-calendar"`) || !strings.Contains(page, `data-calendar="on"`) {
		t.Fatal("no calendar button on the page")
	}
	if strings.Contains(page, calKey) || strings.Contains(page, cal.URL) {
		t.Fatal("the page leaks the BeaconCal settings")
	}
	get := send(s, "GET", "/api/addons", "", "", signedIn()).Body.String()
	if strings.Contains(get, calKey) {
		t.Fatal("GET /api/addons leaks the key")
	}

	// Anyone who can see the dashboard can read the month, by local date.
	calls.Store(0)
	rec = getAnon(s, "/api/addons/calendar?month=2026-12&tz=America/New_York")
	var got calendarResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != 200 || err != nil {
		t.Fatalf("calendar: %d %s", rec.Code, rec.Body)
	}
	if got.Month != "2026-12" || got.TimeZone != "America/New_York" || got.Status != "ok" {
		t.Fatalf("calendar: %s", rec.Body)
	}
	if d := got.Days["2026-12-04"]; len(d) != 1 || d[0].Title != "Late call <b>" || d[0].Time != "22:30–23:00" {
		t.Fatalf("New York Dec 4: %+v", got.Days)
	}
	if len(got.Days["2026-12-24"]) != 1 || len(got.Days["2026-12-25"]) != 1 || len(got.Days) != 3 {
		t.Fatalf("days: %+v", got.Days)
	}
	if strings.Contains(rec.Body.String(), calKey) || strings.Contains(rec.Body.String(), cal.URL) {
		t.Fatal("calendar answer leaks the settings")
	}
	// The same month again comes from the cache; an offset works too.
	getAnon(s, "/api/addons/calendar?month=2026-12&tz=America/New_York")
	if n := calls.Load(); n != 1 {
		t.Fatalf("not cached: %d calls", n)
	}
	rec = getAnon(s, "/api/addons/calendar?month=2026-12&offset=540")
	got = calendarResponse{}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.TimeZone != "UTC+09:00" || len(got.Days["2026-12-05"]) != 1 {
		t.Fatalf("offset: %s", rec.Body)
	}
	// Default: the current month.
	rec = getAnon(s, "/api/addons/calendar")
	got = calendarResponse{}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Month != time.Now().In(time.Local).Format("2006-01") {
		t.Fatalf("default month %q", got.Month)
	}
	for _, bad := range []string{"?month=2026-13", "?month=26-12", "?month=1900-01", "?month=2026-12-01"} {
		if rec := getAnon(s, "/api/addons/calendar"+bad); rec.Code != 400 {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	// A bad tz falls back instead of failing.
	if rec := getAnon(s, "/api/addons/calendar?month=2026-12&tz=../../etc/passwd"); rec.Code != 200 {
		t.Errorf("bad tz: %d", rec.Code)
	}

	// BeaconCal failing: an empty month with a note, plain for visitors.
	status.Store(401)
	rec = getAnon(s, "/api/addons/calendar?month=2027-03&tz=UTC")
	got = calendarResponse{}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != 200 || got.Status != "error" || len(got.Days) != 0 || strings.Contains(got.Error, "BeaconCal refused") {
		t.Fatalf("failing (visitor): %s", rec.Body)
	}
	rec = send(s, "GET", "/api/addons/calendar?month=2027-04&tz=UTC", "", "", signedIn())
	got = calendarResponse{}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Status != "error" || !strings.Contains(got.Error, "refused the API key") {
		t.Fatalf("failing (admin): %s", rec.Body)
	}
	if strings.Contains(logs.String(), calKey) || !strings.Contains(logs.String(), "beaconcal") {
		t.Fatalf("logs: %s", logs.String())
	}

	// Leaving the key out keeps it; "" with sync off removes it.
	if rec := putAddons(s, `{"calendar_url":"`+cal.URL+`"}`); rec.Code != 200 || db.Get().Addons.CalendarAPIKey != calKey {
		t.Fatalf("keep key: %d %s", rec.Code, rec.Body)
	}
	if rec := putAddons(s, `{"calendar_sync_enabled":false,"calendar_api_key":""}`); rec.Code != 200 || db.Get().Addons.CalendarAPIKey != "" {
		t.Fatalf("remove key: %d %s", rec.Code, rec.Body)
	}
	if rec := getAnon(s, "/api/addons/calendar"); rec.Code != 404 {
		t.Fatalf("after turning it off: %d", rec.Code)
	}
	if strings.Contains(getAnon(s, "/").Body.String(), `aria-controls="addon-calendar"`) {
		t.Fatal("button still on the page")
	}
}

func TestCalendarNeedsClock(t *testing.T) {
	var status, calls atomic.Int32
	cal := fakeBeaconCal(t, &status, &calls)
	s, _ := newTestServerStore(t)
	if rec := putAddons(s, `{"clock_enabled":false,"calendar_sync_enabled":true,"calendar_url":"`+cal.URL+`","calendar_api_key":"`+calKey+`"}`); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	// Saved, but without the Time & Date pill there's nothing to open it.
	if rec := getAnon(s, "/api/addons/calendar"); rec.Code != 404 {
		t.Fatalf("calendar without the clock: %d", rec.Code)
	}
}
