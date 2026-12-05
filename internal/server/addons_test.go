package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/addons"
)

func saveAddons(s http.Handler, method, body string) *httptest.ResponseRecorder {
	return send(s, method, "/api/addons", "application/json", body, signedIn())
}

func TestAddonsNeedSignIn(t *testing.T) {
	s, db := newTestServerStore(t)
	for _, m := range []string{"PUT", "POST"} {
		if rec := send(s, m, "/api/addons", "application/json", `{"clock_enabled":true}`); rec.Code != 401 {
			t.Errorf("anonymous %s: %d", m, rec.Code)
		}
	}
	if rec := getAnon(s, "/api/addons"); rec.Code != 401 {
		t.Errorf("anonymous GET: %d", rec.Code)
	}
	if db.Get().Addons.ClockEnabled {
		t.Fatal("anonymous request turned the clock on")
	}
	// A cross-site request is refused even with a session.
	req := httptest.NewRequest("PUT", "/api/addons", strings.NewReader(`{"clock_enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	signIn(req)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 403 || db.Get().Addons.ClockEnabled {
		t.Fatalf("cross-origin: %d", rec.Code)
	}
}

func TestClockAddon(t *testing.T) {
	s, db := newTestServerStore(t)
	page := getAnon(s, "/").Body.String()
	for _, trace := range []string{`id="header-addons"`, `id="addon-clock"`, "addons.js"} {
		if strings.Contains(page, trace) {
			t.Errorf("clock off, but the page has %q", trace)
		}
	}
	rec := get(t, s, "/api/addons")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"clock_enabled": false`) || !strings.Contains(rec.Body.String(), `"clock_format": "auto"`) ||
		!strings.Contains(rec.Body.String(), `"id": "weather"`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}

	for body, want := range map[string]string{
		`{}`:                         "Nothing to save",
		`{"clock_format":"sundial"}`: "auto, 12h, 24h",
		`{"clock_enabled":"yes"}`:    "invalid request",
		`{"weather":true}`:           "unknown field",
	} {
		if rec := saveAddons(s, "PUT", body); rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := send(s, "PUT", "/api/addons", "text/plain", `{"clock_enabled":true}`, signedIn()); rec.Code != 415 {
		t.Errorf("text/plain: %d", rec.Code)
	}

	// POST works too; the clock appears right after the title.
	rec = saveAddons(s, "POST", `{"clock_enabled":true,"clock_format":"24h"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"clock_enabled": true`) || !strings.Contains(rec.Body.String(), `"version"`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if a := db.Get().Addons; !a.ClockEnabled || a.ClockFormat != "24h" {
		t.Fatalf("saved %+v", a)
	}
	page = getAnon(s, "/").Body.String()
	title := strings.Index(page, `<h1 id="site-title">`)
	clock := strings.Index(page, `<time class="addon addon-clock" id="addon-clock" data-format="24h">`)
	brandEnd := strings.Index(page, `<div class="tools">`)
	if title < 0 || clock < title || clock > brandEnd || !strings.Contains(page, "/static/addons.js") {
		t.Fatalf("clock not next to the title (%d %d %d)", title, clock, brandEnd)
	}
	if strings.Contains(page, "addon-weather") {
		t.Fatal("weather slot shown with no provider")
	}

	// Only the format changes; turning it off removes everything.
	saveAddons(s, "PUT", `{"clock_format":"12h"}`)
	if a := db.Get().Addons; !a.ClockEnabled || a.ClockFormat != "12h" {
		t.Fatalf("format only: %+v", a)
	}
	saveAddons(s, "PUT", `{"clock_enabled":false}`)
	page = getAnon(s, "/").Body.String()
	if strings.Contains(page, "header-addons") || strings.Contains(page, "addons.js") {
		t.Fatal("clock off, but still on the page")
	}
	if a := db.Get().Addons; a.ClockEnabled || a.ClockFormat != "12h" {
		t.Fatalf("off: %+v", a)
	}
	// The Admin panel shows the saved choice.
	if page := get(t, s, "/").Body.String(); !strings.Contains(page, `<option value="12h" selected>`) || !strings.Contains(page, `Coming soon`) {
		t.Fatal("Add-ons tab doesn't show the saved format or the weather placeholder")
	}
}

func TestAddonsSurviveBackupRestore(t *testing.T) {
	s, db := newTestServerStore(t)
	saveAddons(s, "PUT", `{"clock_enabled":true,"clock_format":"24h"}`)
	backup := send(s, "GET", "/api/backup", "", "", signedIn())
	if backup.Code != 200 {
		t.Fatalf("backup: %d", backup.Code)
	}
	saveAddons(s, "PUT", `{"clock_enabled":false,"clock_format":"auto"}`)
	if rec := restoreReq(s, "file", bytes.NewReader(backup.Body.Bytes()), nil); rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if a := db.Get().Addons; !a.ClockEnabled || a.ClockFormat != "24h" {
		t.Fatalf("restored %+v", a)
	}
	if !strings.Contains(getAnon(s, "/").Body.String(), `data-format="24h"`) {
		t.Fatal("restored clock not on the page")
	}
}

type fakeWeather struct {
	st    addons.WeatherStatus
	err   error
	delay time.Duration
}

func (f fakeWeather) Weather(ctx context.Context) (addons.WeatherStatus, error) {
	select {
	case <-time.After(f.delay):
		return f.st, f.err
	case <-ctx.Done():
		return addons.WeatherStatus{}, ctx.Err()
	}
}

func TestWeatherSlot(t *testing.T) {
	s := newTestServer(t)
	s.SetWeather(fakeWeather{st: addons.WeatherStatus{Icon: "snow", Condition: "Light snow <b>", Temperature: -2.4, Unit: "C"}})
	page := getAnon(s, "/").Body.String()
	if !strings.Contains(page, `<span class="addon addon-weather" data-icon="snow" title="Light snow &lt;b&gt;">`) || !strings.Contains(page, "-2°C") {
		t.Fatal("weather slot not rendered (escaped)")
	}
	if strings.Contains(page, `id="addon-clock"`) {
		t.Fatal("clock shown while off")
	}
	// Errors and slow providers leave the slot (and the area) out.
	for _, w := range []fakeWeather{{err: errors.New("offline")}, {delay: 2 * time.Second}} {
		s.SetWeather(w)
		start := time.Now()
		page := getAnon(s, "/").Body.String()
		if strings.Contains(page, "header-addons") {
			t.Errorf("%+v: weather area shown", w)
		}
		if time.Since(start) > time.Second {
			t.Errorf("%+v: page waited %v", w, time.Since(start))
		}
	}
}
