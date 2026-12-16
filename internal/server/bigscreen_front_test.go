package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/calendar"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

type frontRes struct {
	Date     string `json:"date"`
	Masthead string `json:"masthead"`
	Supper   struct {
		Text     string `json:"text"`
		Planned  bool   `json:"planned"`
		Override bool   `json:"override"`
	} `json:"supper"`
	Countdown *config.Countdown `json:"countdown"`
	Notice    string            `json:"notice"`
	Weather   map[string]any    `json:"weather"`
}

func getFront(t *testing.T, h http.Handler) frontRes {
	t.Helper()
	rec := send(h, "GET", "/api/big-screen/front", "", "")
	if rec.Code != 200 {
		t.Fatalf("front: %d %s", rec.Code, rec.Body)
	}
	var f frontRes
	if err := json.Unmarshal(rec.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestBigScreenFrontPage(t *testing.T) {
	var wxCalls atomic.Int32
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/forecast":
			wxCalls.Add(1)
			_, _ = w.Write([]byte(`{"current":{"temperature_2m":38.2,"weather_code":3,"is_day":1},"daily":{"temperature_2m_max":[44],"temperature_2m_min":[29]}}`))
		case "/search":
			_, _ = w.Write([]byte(`{"results":[{"name":"Albany","admin1":"New York","country":"United States","latitude":42.65,"longitude":-73.75}]}`))
		}
	}))
	defer wx.Close()
	s, db := newTestServerStore(t)
	s.big.weather.client.ForecastURL, s.big.weather.client.GeocodeURL = wx.URL+"/forecast", wx.URL+"/search"
	wall := onLAN(s)
	now := time.Now()
	today := now.Format(config.DateLayout)

	if rec := send(wall, "GET", "/api/big-screen/front", "", ""); rec.Code != 404 {
		t.Fatalf("while off: %d", rec.Code)
	}
	putBigScreen(s, `{"enabled":true}`)
	if rec := send(s, "GET", "/api/big-screen/front", "", ""); rec.Code != 403 {
		t.Fatalf("from outside: %d", rec.Code)
	}

	// Defaults: the default masthead, nothing planned, no countdown.
	f := getFront(t, wall)
	if f.Masthead != config.DefaultMastheadTitle || f.Supper.Text != config.NoSupperText || f.Supper.Planned ||
		f.Countdown != nil || f.Notice != "" || f.Weather["status"] != "unconfigured" || f.Date != today {
		t.Fatalf("defaults: %+v", f)
	}

	// Admin: the weekly plan, a notice, a masthead, the weather spot.
	day := config.Weekdays[now.Weekday()]
	rec := putBigScreen(s, `{"masthead_title":"  The Daily   Burrow ","supper_week":{"`+day+`":"Tacos","SAT":"Pizza"},
		"notice_text":"Bins out\r\nDog to vet","weather_location":"Albany, New York","weather_lat":42.65,"weather_lon":-73.75,"weather_unit":"c"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"masthead_title": "The Daily Burrow"`) || !strings.Contains(rec.Body.String(), `"weather_unit": "celsius"`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	f = getFront(t, wall)
	if f.Masthead != "The Daily Burrow" || f.Notice != "Bins out\nDog to vet" || (day != "sat" && f.Supper.Text != "Tacos") || f.Supper.Override {
		t.Fatalf("weekly: %+v", f)
	}
	if f.Weather["status"] != "ok" || f.Weather["temp"] != float64(38) || f.Weather["condition"] != "Overcast" || f.Weather["location"] != "Albany, New York" {
		t.Fatalf("weather: %+v", f.Weather)
	}
	getFront(t, wall)
	if wxCalls.Load() != 1 {
		t.Errorf("weather wasn't cached: %d calls", wxCalls.Load())
	}

	// Tonight's override wins, for today only.
	putBigScreen(s, `{"supper_override_date":"`+today+`","supper_override_text":"Leftovers"}`)
	if f = getFront(t, wall); f.Supper.Text != "Leftovers" || !f.Supper.Override {
		t.Fatalf("override: %+v", f.Supper)
	}
	putBigScreen(s, `{"supper_override_date":"2000-01-01"}`)
	if f = getFront(t, wall); f.Supper.Override {
		t.Fatalf("stale override: %+v", f.Supper)
	}

	// Auto countdown: the nearest tagged event from the calendar.
	ctx := context.Background()
	add := func(title string, days int) {
		d := now.AddDate(0, 0, days)
		if _, err := (calendar.Local{Store: db}).CreateEvent(ctx, calendar.Event{Title: title, AllDay: true, Start: d, End: d}); err != nil {
			t.Fatal(err)
		}
	}
	add("Dentist", 2)
	add("Ski trip #countdown", 40)
	add("Grandma turns 90 #milestone", 14)
	add("Way out #countdown", 100)
	s.big.cal.forget()
	if f = getFront(t, wall); f.Countdown == nil || f.Countdown.Title != "Grandma turns 90" || f.Countdown.Days != 14 || f.Countdown.Source != "calendar" {
		t.Fatalf("auto: %+v", f.Countdown)
	}

	// Pinned: needs a title and date, wins while it's ahead.
	if rec := putBigScreen(s, `{"countdown_mode":"pinned"}`); rec.Code != 400 {
		t.Fatalf("pinned without a date: %d", rec.Code)
	}
	pinned := now.AddDate(0, 0, 3).Format(config.DateLayout)
	if rec := putBigScreen(s, `{"countdown_mode":"pinned","countdown_title":"Recital","countdown_date":"`+pinned+`"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if f = getFront(t, wall); f.Countdown == nil || f.Countdown.Title != "Recital" || f.Countdown.Days != 3 {
		t.Fatalf("pinned: %+v", f.Countdown)
	}
	putBigScreen(s, `{"countdown_date":"`+today+`"}`)
	if f = getFront(t, wall); f.Countdown.Days != 0 {
		t.Fatalf("today: %+v", f.Countdown)
	}
	putBigScreen(s, `{"countdown_date":"2001-01-01"}`)
	if f = getFront(t, wall); f.Countdown == nil || f.Countdown.Title != "Grandma turns 90" {
		t.Fatalf("passed pin falls back: %+v", f.Countdown)
	}

	// Bad input.
	for body, want := range map[string]string{
		`{"supper_week":{"funday":"x"}}`:                       "day of the week",
		`{"countdown_date":"next week"}`:                       "date like",
		`{"weather_unit":"kelvin"}`:                            "fahrenheit",
		`{"weather_lat":123}`:                                  "latitude",
		`{"countdown_mode":"sometimes"}`:                       "countdown mode",
		`{"masthead_title":"` + strings.Repeat("x", 61) + `"}`: "longer than",
	} {
		if rec := putBigScreen(s, body); rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}

	// Geocoding is the admin's.
	if rec := send(wall, "GET", "/api/big-screen/weather/places?q=Albany", "", ""); rec.Code != 401 {
		t.Errorf("anonymous geocode: %d", rec.Code)
	}
	if rec := send(s, "GET", "/api/big-screen/weather/places?q=Albany", "", "", signedIn()); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Albany, New York, United States") {
		t.Errorf("geocode: %d %s", rec.Code, rec.Body)
	}

	// The voice webhook sets tonight's supper and the notice.
	putBigScreen(s, `{"voice_webhook_token":"the-webhook-token-123"}`)
	ch, _, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	hook := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/big-screen/voice/webhook", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer the-webhook-token-123")
		rec := httptest.NewRecorder()
		wall.ServeHTTP(rec, req)
		return rec
	}
	if rec := hook(`{"action":"tonight_supper","text":"Fish  pie"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Fish pie"`) {
		t.Fatalf("supper hook: %d %s", rec.Code, rec.Body)
	}
	if msg := <-ch; !strings.Contains(string(msg), `"target":"front"`) {
		t.Fatalf("broadcast: %s", msg)
	}
	if f = getFront(t, wall); f.Supper.Text != "Fish pie" || !f.Supper.Override {
		t.Fatalf("after hook: %+v", f.Supper)
	}
	if b := db.Get().BigScreen; b.SupperOverrideDate != today {
		t.Fatalf("override date: %q", b.SupperOverrideDate)
	}
	if rec := hook(`{"action":"notice","text":"Swim club moved to 5pm"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if f = getFront(t, wall); f.Notice != "Swim club moved to 5pm" {
		t.Fatalf("notice hook: %q", f.Notice)
	}
	if rec := hook(`{"action":"notice","text":"` + strings.Repeat("x", 601) + `"}`); rec.Code != 400 {
		t.Errorf("long notice: %d", rec.Code)
	}
	hook(`{"action":"supper","text":""}`)
	if f = getFront(t, wall); f.Supper.Override {
		t.Fatalf("cleared: %+v", f.Supper)
	}

	// The page carries the masthead and the voice label, escaped.
	putBigScreen(s, `{"voice_button_label":"Ask <Hal>"}`)
	page := send(wall, "GET", "/big-screen", "", "").Body.String()
	if !strings.Contains(page, "The Daily Burrow") || !strings.Contains(page, "Ask &lt;Hal&gt;") {
		t.Fatal("page lacks the masthead or the escaped voice label")
	}
}
