package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const haToken = "ha-long-lived-SECRET-123"

// fakeHA answers like Home Assistant's REST API: /api/states and
// /api/services/light/{turn_on,turn_off,toggle}.
type fakeHA struct {
	mu    sync.Mutex
	on    map[string]bool
	calls []string
	down  bool
}

func (f *fakeHA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		http.Error(w, "boom", http.StatusInternalServerError)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+haToken {
		http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
		return
	}
	state := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/states":
		out := []map[string]any{
			{"entity_id": "switch.kettle", "state": "on", "attributes": map[string]any{"friendly_name": "Kettle"}},
			{"entity_id": "light.porch", "state": state(f.on["light.porch"]), "attributes": map[string]any{"friendly_name": "Porch"}},
			{"entity_id": "light.kitchen", "state": state(f.on["light.kitchen"]), "attributes": map[string]any{"friendly_name": "Kitchen  lamp"}},
			{"entity_id": "light.attic", "state": "unavailable", "attributes": map[string]any{}},
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/api/services/light/"):
		var in struct {
			EntityID string `json:"entity_id"`
		}
		if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		svc := strings.TrimPrefix(r.URL.Path, "/api/services/light/")
		f.calls = append(f.calls, svc+" "+in.EntityID)
		switch svc {
		case "turn_on":
			f.on[in.EntityID] = true
		case "turn_off":
			f.on[in.EntityID] = false
		case "toggle":
			f.on[in.EntityID] = !f.on[in.EntityID]
		}
		_, _ = w.Write([]byte("[]"))
	default:
		http.NotFound(w, r)
	}
}

func TestBigScreenHomeAssistant(t *testing.T) {
	ha := &fakeHA{on: map[string]bool{}}
	srv := httptest.NewServer(ha)
	defer srv.Close()
	s, db := newTestServerStore(t)
	if rec := putBigScreen(s, `{"enabled":true}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	wall := onLAN(s)

	// The light list is the admin's; unconfigured, it says what to do.
	if rec := send(wall, "GET", "/api/big-screen/ha/lights", "", ""); rec.Code != 401 {
		t.Errorf("anonymous lights: %d", rec.Code)
	}
	rec := send(s, "GET", "/api/big-screen/ha/lights", "", "", signedIn())
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"configured": false`) || !strings.Contains(rec.Body.String(), "Configure Home Assistant URL and token") || !strings.Contains(rec.Body.String(), `"lights": []`) {
		t.Fatalf("unconfigured: %d %s", rec.Code, rec.Body)
	}

	// Saving: the token is masked, the address normalised, and checked.
	rec = putBigScreen(s, `{"ha_url":"`+srv.URL+`/api/","ha_token":"`+haToken+`"}`)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), haToken) || !strings.Contains(rec.Body.String(), `"ha_token_set": true`) ||
		!strings.Contains(rec.Body.String(), `"ha_url": "`+srv.URL+`"`) || !strings.Contains(rec.Body.String(), `"lights": 3`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if rec := send(s, "GET", "/api/big-screen/settings", "", "", signedIn()); strings.Contains(rec.Body.String(), haToken) {
		t.Fatal("settings GET shows the token")
	}
	if rec := putBigScreen(s, `{"ha_url":"ftp://x"}`); rec.Code != 400 {
		t.Errorf("bad address: %d", rec.Code)
	}

	// Lights only, by friendly name.
	rec = send(s, "GET", "/api/big-screen/ha/lights?fresh=1", "", "", signedIn())
	var got struct {
		Lights []struct {
			EntityID string `json:"entity_id"`
			Name     string `json:"name"`
			State    string `json:"state"`
		} `json:"lights"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	names := []string{}
	for _, l := range got.Lights {
		names = append(names, l.EntityID+"="+l.Name+"/"+l.State)
	}
	if strings.Join(names, ",") != "light.kitchen=Kitchen lamp/off,light.attic=/unavailable,light.porch=Porch/off" {
		t.Fatalf("lights: %v", names)
	}

	// A candle linked to a light switches it.
	floorUpload(t, s, "POST", "/api/big-screen/map/floors", "Ground", floorSVG, signedIn())
	add := func(entity string) int64 {
		rec := send(s, "POST", "/api/big-screen/map/pins", "application/json", `{"floor_id":"ground","kind":"candle","entity_id":"`+entity+`","x_pct":10,"y_pct":10}`, signedIn())
		var p struct{ Pin struct{ ID int64 } }
		if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &p) != nil {
			t.Fatalf("add pin: %d %s", rec.Code, rec.Body)
		}
		return p.Pin.ID
	}
	linked, plain := add("light.kitchen"), add("")
	toggle := func(id int64, body string) (int, string) {
		s.big.limit = limiter{} // one tap per 300 ms per display
		rec := send(wall, "POST", "/api/big-screen/map/pins/"+itoa64(id)+"/toggle", "application/json", body)
		return rec.Code, rec.Body.String()
	}
	if c, body := toggle(linked, `{"lit":true}`); c != 200 || !strings.Contains(body, `"ok": true`) || !strings.Contains(body, `"lit": true`) || strings.Contains(body, haToken) {
		t.Fatalf("toggle linked: %d %s", c, body)
	}
	if c, body := toggle(linked, `{}`); c != 200 || !strings.Contains(body, `"lit": false`) {
		t.Fatalf("flip linked: %d %s", c, body)
	}
	if c, body := toggle(plain, `{}`); c != 200 || strings.Contains(body, `"ha"`) || !strings.Contains(body, `"lit": true`) {
		t.Fatalf("toggle plain: %d %s", c, body)
	}
	ha.mu.Lock()
	calls := strings.Join(ha.calls, ",")
	ha.mu.Unlock()
	if calls != "turn_on light.kitchen,turn_off light.kitchen" {
		t.Fatalf("Home Assistant calls: %s", calls)
	}

	// Switched in Home Assistant, the wall's map follows.
	ha.mu.Lock()
	ha.on["light.kitchen"] = true
	ha.mu.Unlock()
	s.big.ha.forget()
	rec = send(wall, "GET", "/api/big-screen/map", "", "")
	var m struct {
		Pins []struct {
			ID     int64
			Lit    bool
			Linked bool
		} `json:"pins"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	if len(m.Pins) != 2 || !m.Pins[0].Lit || !m.Pins[0].Linked || m.Pins[1].Linked || strings.Contains(rec.Body.String(), "light.kitchen") {
		t.Fatalf("synced map: %s", rec.Body)
	}

	// Home Assistant down: the candle still changes, and the answer says why.
	ha.mu.Lock()
	ha.down = true
	ha.mu.Unlock()
	s.big.ha.forget()
	c, body := toggle(linked, `{"lit":false}`)
	if c != 200 || !strings.Contains(body, `"ok": false`) || !strings.Contains(body, "Home Assistant didn't switch the light") {
		t.Fatalf("down: %d %s", c, body)
	}
	if pins, _ := db.MapPins(t.Context()); pins[0].Lit {
		t.Fatal("the map didn't change while Home Assistant was down")
	}
	if rec := send(wall, "GET", "/api/big-screen/map", "", ""); rec.Code != 200 {
		t.Fatalf("map while down: %d", rec.Code)
	}
	if rec := send(s, "GET", "/api/big-screen/ha/lights?fresh=1", "", "", signedIn()); rec.Code != 502 || !strings.Contains(rec.Body.String(), `"lights": []`) {
		t.Fatalf("lights while down: %d %s", rec.Code, rec.Body)
	}

	// Cross-site taps are refused; non-candles can't be toggled.
	req := httptest.NewRequest("POST", "/api/big-screen/map/pins/"+itoa64(linked)+"/toggle", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	rw := httptest.NewRecorder()
	wall.ServeHTTP(rw, req)
	if rw.Code != 403 {
		t.Errorf("cross-site toggle: %d", rw.Code)
	}
	rec = send(s, "POST", "/api/big-screen/map/pins", "application/json", `{"floor_id":"ground","kind":"media","x_pct":1,"y_pct":1}`, signedIn())
	var mp struct{ Pin struct{ ID int64 } }
	_ = json.Unmarshal(rec.Body.Bytes(), &mp)
	if c, _ := toggle(mp.Pin.ID, `{}`); c != 404 {
		t.Errorf("toggle media: %d", c)
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }
