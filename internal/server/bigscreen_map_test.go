package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const floorSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 200" onload="alert(1)">
  <script>alert(1)</script><g style="stroke:#333;fill:none"><path d="M0 0 H400 V200 H0 Z"/></g><text x="50" y="50">Kitchen</text></svg>`

func floorUpload(t *testing.T, s http.Handler, method, path, name, svg string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if name != "" {
		_ = mw.WriteField("name", name)
	}
	if svg != "" {
		fw, _ := mw.CreateFormFile("svg", "floor.svg")
		fw.Write([]byte(svg))
	}
	mw.Close()
	return send(s, method, path, mw.FormDataContentType(), body.String(), cookies...)
}

func TestBigScreenMap(t *testing.T) {
	s, db := newTestServerStore(t)
	if rec := putBigScreen(s, `{"enabled":true}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	wall := onLAN(s)

	// Changing the map needs a session.
	for _, c := range []struct{ method, path, ctype, body string }{
		{"GET", "/api/big-screen/map/floors", "", ""},
		{"POST", "/api/big-screen/map/floors", "multipart/form-data; boundary=x", "--x--"},
		{"PUT", "/api/big-screen/map/floors/ground", "multipart/form-data; boundary=x", "--x--"},
		{"DELETE", "/api/big-screen/map/floors/ground", "", ""},
		{"POST", "/api/big-screen/map/pins", "application/json", `{"floor_id":"ground","kind":"candle","x_pct":1,"y_pct":1}`},
		{"PUT", "/api/big-screen/map/pins/1", "application/json", `{"kind":"candle","x_pct":1,"y_pct":1}`},
		{"DELETE", "/api/big-screen/map/pins/1", "", ""},
	} {
		if rec := send(wall, c.method, c.path, c.ctype, c.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d", c.method, c.path, rec.Code)
		}
	}

	// A floor upload is cleaned.
	rec := floorUpload(t, s, "POST", "/api/big-screen/map/floors", "Ground floor", floorSVG, signedIn())
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"id": "ground-floor"`) {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	if rec := floorUpload(t, s, "POST", "/api/big-screen/map/floors", "Bad", "<html></html>", signedIn()); rec.Code != 400 {
		t.Errorf("not an svg: %d %s", rec.Code, rec.Body)
	}
	if rec := floorUpload(t, s, "POST", "/api/big-screen/map/floors", "No file", "", signedIn()); rec.Code != 400 {
		t.Errorf("no file: %d", rec.Code)
	}
	rec = send(wall, "GET", "/api/big-screen/map/floors/ground-floor/svg", "", "")
	got := rec.Body.String()
	if rec.Code != 200 || strings.Contains(got, "script") || strings.Contains(got, "onload") || !strings.Contains(got, `stroke="#333"`) ||
		rec.Header().Get("Content-Type") != "image/svg+xml; charset=utf-8" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("svg: %d %v %s", rec.Code, rec.Header(), got)
	}
	// Outside the trusted network the wall's map isn't served.
	if rec := send(s, "GET", "/api/big-screen/map", "", ""); rec.Code != 403 {
		t.Errorf("off the fence: %d", rec.Code)
	}

	// Pins: placed, moved and removed by the admin.
	addPin := func(body string) *httptest.ResponseRecorder {
		return send(s, "POST", "/api/big-screen/map/pins", "application/json", body, signedIn())
	}
	rec = addPin(`{"floor_id":"ground-floor","label":"Lamp","kind":"candle","entity_id":"light.lamp","x_pct":25.5,"y_pct":140}`)
	var made struct {
		Pin mapPinJSON `json:"pin"`
	}
	json.Unmarshal(rec.Body.Bytes(), &made)
	if rec.Code != 201 || made.Pin.Y != 100 || made.Pin.EntityID != "light.lamp" {
		t.Fatalf("add pin: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{`{"floor_id":"ground-floor","kind":"lamp","x_pct":1,"y_pct":1}`, `{"floor_id":"attic","kind":"media","x_pct":1,"y_pct":1}`,
		`{"floor_id":"ground-floor","kind":"media"}`, `{"floor_id":"ground-floor","kind":"media","x_pct":1,"y_pct":1,"lit":true}`} {
		if rec := addPin(bad); rec.Code != 400 {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if rec := send(s, "POST", "/api/big-screen/map/pins", "text/plain", `{}`, signedIn()); rec.Code != 415 {
		t.Errorf("form post: %d", rec.Code)
	}
	path := "/api/big-screen/map/pins/" + strconv.FormatInt(made.Pin.ID, 10)
	if rec := send(s, "PUT", path, "application/json", `{"label":"Reading lamp","kind":"candle","entity_id":"light.lamp","x_pct":30,"y_pct":40}`, signedIn()); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"x_pct": 30`) {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}

	// The wall reads the map (no entity ids without a session) and lights candles.
	rec = send(wall, "GET", "/api/big-screen/map", "", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"label": "Reading lamp"`) || strings.Contains(rec.Body.String(), "light.lamp") ||
		!strings.Contains(rec.Body.String(), `"signed_in": false`) || !strings.Contains(rec.Body.String(), `"pins": 1`) {
		t.Fatalf("map: %d %s", rec.Code, rec.Body)
	}
	if rec := send(s, "GET", "/api/big-screen/map", "", "", signedIn()); !strings.Contains(rec.Body.String(), "light.lamp") {
		t.Errorf("admin sees the entity: %s", rec.Body)
	}
	ch, _, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	light := func(body string, h map[string]string) int {
		req := httptest.NewRequest("POST", path+"/toggle", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range h {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		wall.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := light(`{"lit":true}`, map[string]string{"Origin": "https://evil.example"}); c != 403 {
		t.Errorf("cross-site candle: %d", c)
	}
	if c := light(`{"lit":true}`, nil); c != 200 {
		t.Fatalf("light: %d", c)
	}
	if pins, _ := db.MapPins(t.Context()); !pins[0].Lit {
		t.Fatal("not lit")
	}
	select {
	case msg := <-ch:
		if !strings.Contains(string(msg), `"map"`) {
			t.Fatalf("event: %s", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no refresh")
	}
	if c := light(`{"lit":false}`, nil); c != 429 {
		t.Errorf("straight away again: %d", c)
	}

	// Replacing the SVG keeps the pins.
	if rec := floorUpload(t, s, "PUT", "/api/big-screen/map/floors/ground-floor", "", strings.Replace(floorSVG, "400 200", "800 400", 1), signedIn()); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"width": 800`) {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	if pins, _ := db.MapPins(t.Context()); len(pins) != 1 || pins[0].X != 30 {
		t.Fatalf("pins after replace: %+v", pins)
	}
	if rec := send(s, "DELETE", path, "", "", signedIn()); rec.Code != 204 {
		t.Errorf("delete pin: %d", rec.Code)
	}
	if rec := send(s, "DELETE", "/api/big-screen/map/floors/ground-floor", "", "", signedIn()); rec.Code != 204 {
		t.Errorf("delete floor: %d", rec.Code)
	}
	// Turned off, the map isn't served.
	if rec := putBigScreen(s, `{"show_map":false}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if rec := send(wall, "GET", "/api/big-screen/map", "", ""); rec.Code != 404 {
		t.Errorf("map off: %d", rec.Code)
	}
}
