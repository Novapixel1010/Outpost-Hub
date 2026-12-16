package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/calendar"
)

// fakeWritableBeaconCal is a BeaconCal with API writes: events live in
// memory; mode is "write", "read" (a read-only key) or "old" (a BeaconCal
// without write support). Calendars 3 and 7 are granted.
type fakeWritableBeaconCal struct {
	mu     sync.Mutex
	mode   string
	events map[int64]map[string]any
	next   int64
	writes []string
	srv    *httptest.Server
}

func newFakeWritableBeaconCal(t *testing.T) *fakeWritableBeaconCal {
	t.Helper()
	f := &fakeWritableBeaconCal{mode: "write", events: map[int64]map[string]any{}, next: 100}
	fail := func(w http.ResponseWriter, status int, code, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+bcalKey {
			fail(w, 401, "unauthorized", "bad key")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/calendars":
			json.NewEncoder(w).Encode(map[string]any{"calendars": []map[string]any{{"id": 3, "name": "Family", "color": "#f0a43a"}, {"id": 7, "name": "School", "color": "#4c6ef5"}}})
		case r.Method == "GET" && r.URL.Path == "/api/v1/events":
			list := []map[string]any{}
			for _, e := range f.events {
				list = append(list, e)
			}
			json.NewEncoder(w).Encode(map[string]any{"events": list})
		case f.mode == "old":
			fail(w, 405, "method_not_allowed", "method not allowed")
		case f.mode == "read":
			fail(w, 403, "read_only_key", "this API key is read-only; an administrator can grant it write access")
		case r.Method == "POST" && r.URL.Path == "/api/v1/events":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if c, _ := in["calendar_id"].(float64); c != 3 && c != 7 {
				fail(w, 403, "forbidden", "this API key is not allowed to write to the requested calendar")
				return
			}
			if in["title"] == "Outside the window" {
				fail(w, 400, "invalid_argument", "the event is outside the sync window")
				return
			}
			f.next++
			ev := map[string]any{"id": f.next, "calendar_id": in["calendar_id"], "title": in["title"], "description": in["description"], "all_day": in["all_day"]}
			if in["all_day"] == true {
				ev["start_date"], ev["end_date"] = in["start"], in["end"]
				d, _ := time.Parse(time.DateOnly, in["start"].(string))
				e, _ := time.Parse(time.DateOnly, in["end"].(string))
				ev["start"], ev["end"] = d.Format(time.RFC3339), e.Format(time.RFC3339)
			} else {
				s, _ := time.Parse(time.RFC3339, in["start"].(string))
				e, _ := time.Parse(time.RFC3339, in["end"].(string))
				ev["start"], ev["end"] = s.UTC().Format(time.RFC3339), e.UTC().Format(time.RFC3339)
			}
			f.events[f.next] = ev
			f.writes = append(f.writes, "POST "+in["title"].(string))
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(map[string]any{"event": ev})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/v1/events/"):
			id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/v1/events/"), 10, 64)
			if err != nil || id <= 0 {
				fail(w, 400, "invalid_argument", "invalid event id")
				return
			}
			if _, ok := f.events[id]; !ok {
				fail(w, 404, "not_found", "event not found")
				return
			}
			delete(f.events, id)
			f.writes = append(f.writes, "DELETE "+strconv.FormatInt(id, 10))
			w.WriteHeader(204)
		default:
			fail(w, 405, "method_not_allowed", "method not allowed")
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeWritableBeaconCal) set(mode string) { f.mu.Lock(); f.mode = mode; f.mu.Unlock() }
func (f *fakeWritableBeaconCal) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.writes, "; ")
}

func TestBigScreenCalendarWritesToBeaconCal(t *testing.T) {
	s, db := newTestServerStore(t)
	bc := newFakeWritableBeaconCal(t)
	if rec := putBigScreen(s, `{"enabled":true,"members":[{"id":"sam","name":"Sam","pin":"2468"},{"id":"maya","name":"Maya","pin":"1357"}],
		"beaconcal_url":"`+bc.srv.URL+`","beaconcal_token":"`+bcalKey+`"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}

	// The Admin picker: admin only, lists the key's calendars and access.
	if c := send(s, "POST", "/api/big-screen/beaconcal/calendars", "application/json", `{}`).Code; c != 401 {
		t.Errorf("anonymous calendar list: %d", c)
	}
	rec := send(s, "POST", "/api/big-screen/beaconcal/calendars", "application/json", `{}`, signedIn())
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name": "Family"`) || !strings.Contains(rec.Body.String(), `"access": "write"`) || strings.Contains(rec.Body.String(), bcalKey) {
		t.Fatalf("calendar list: %d %s", rec.Code, rec.Body)
	}
	if bc.log() != "" {
		t.Fatalf("listing calendars wrote something: %s", bc.log())
	}

	// Choosing a calendar: the save checks the key can write to it.
	rec = putBigScreen(s, `{"beaconcal_write_calendar_id":3}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"calendar": "Family"`) || !strings.Contains(rec.Body.String(), `"beaconcal_write_calendar_id": 3`) {
		t.Fatalf("save write calendar: %d %s", rec.Code, rec.Body)
	}
	if got := db.Get().BigScreen.BeaconCalWriteCalendarID; got != 3 {
		t.Fatalf("stored: %d", got)
	}
	if rec := putBigScreen(s, `{"beaconcal_write_calendar_id":9}`); !strings.Contains(rec.Body.String(), "wasn't granted calendar 9") {
		t.Fatalf("ungranted calendar: %s", rec.Body)
	}
	if rec := putBigScreen(s, `{"beaconcal_write_calendar_id":-1}`); rec.Code != 400 {
		t.Fatalf("negative calendar: %d", rec.Code)
	}
	putBigScreen(s, `{"beaconcal_write_calendar_id":3}`)

	add := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/big-screen/calendar/events", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		onLAN(s).ServeHTTP(rec, req)
		time.Sleep(addEventGap) // one event a second per display
		return rec
	}
	now := time.Now()
	day := dayStart(now).AddDate(0, 0, 1).Format(time.DateOnly)
	rec = add(`{"member_id":"maya","pin":"1357","title":"Swim lesson","who":["sam"],"date":"` + day + `","start":"16:30","minutes":45}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"saved_to": "beaconcal"`) {
		t.Fatalf("add to BeaconCal: %d %s", rec.Code, rec.Body)
	}
	var added struct {
		Event calEvent `json:"event"`
	}
	json.Unmarshal(rec.Body.Bytes(), &added)
	if added.Event.ID != "bcal-101" || added.Event.Source != "beaconcal" || strings.Join(added.Event.Who, ",") != "sam" || added.Event.AddedBy != "maya" {
		t.Fatalf("added: %+v", added.Event)
	}
	bc.mu.Lock()
	stored := bc.events[101]
	bc.mu.Unlock()
	start, _ := time.Parse(time.RFC3339, stored["start"].(string))
	if stored["calendar_id"] != float64(3) || stored["description"] != "For: Sam\nAdded on the Outpost Hub wall by Maya" ||
		start.In(now.Location()).Format("2006-01-02 15:04") != day+" 16:30" {
		t.Fatalf("sent to BeaconCal: %+v", stored)
	}
	if n := len(mustWallEvents(t, db)); n != 0 {
		t.Fatalf("kept a local copy too: %d", n)
	}
	// Read back from BeaconCal: the description gives the badges back.
	today := dayStart(now)
	listRec := send(onLAN(s), "GET", "/api/big-screen/calendar?start="+today.Format(time.DateOnly)+"&end="+today.AddDate(0, 0, 7).Format(time.DateOnly), "", "")
	var l struct {
		Events []calEvent `json:"events"`
	}
	json.Unmarshal(listRec.Body.Bytes(), &l)
	if len(l.Events) != 1 || l.Events[0].ID != "bcal-101" || strings.Join(l.Events[0].Who, ",") != "sam" || l.Events[0].AddedBy != "maya" {
		t.Fatalf("listed: %s", listRec.Body)
	}

	// Undo deletes it from BeaconCal.
	undo := func(id string) int {
		req := httptest.NewRequest("POST", "/api/big-screen/calendar/events/"+id+"/undo", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		onLAN(s).ServeHTTP(rec, req)
		return rec.Code
	}
	if c := undo("bcal-101"); c != 200 {
		t.Fatalf("undo: %d", c)
	}
	if got := bc.log(); got != "POST Swim lesson; DELETE 101" {
		t.Fatalf("writes: %s", got)
	}
	if c := undo("bcal-101"); c != 410 {
		t.Fatalf("second undo: %d", c)
	}

	// An all-day event goes over as dates.
	if rec := add(`{"member_id":"sam","pin":"2468","title":"Grandma visits","date":"` + day + `","all_day":true}`); rec.Code != 201 {
		t.Fatalf("all day: %d %s", rec.Code, rec.Body)
	}
	bc.mu.Lock()
	ad := bc.events[102]
	bc.mu.Unlock()
	if ad["start"] == nil || ad["all_day"] != true || ad["description"] != "Added on the Outpost Hub wall by Sam" {
		t.Fatalf("all-day event: %+v", ad)
	}

	// BeaconCal's own explanation reaches the wall for bad input.
	if rec := add(`{"member_id":"sam","pin":"2468","title":"Outside the window","date":"` + day + `","all_day":true}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "outside the sync window") {
		t.Fatalf("bad input: %d %s", rec.Code, rec.Body)
	}
	// A read-only key: a clear error, nothing kept elsewhere.
	bc.set("read")
	rec = add(`{"member_id":"sam","pin":"2468","title":"Piano","date":"` + day + `","all_day":true}`)
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), "read-only") || strings.Contains(rec.Body.String(), bcalKey) {
		t.Fatalf("read-only key: %d %s", rec.Code, rec.Body)
	}
	if n := len(mustWallEvents(t, db)); n != 0 {
		t.Fatalf("fell back to a local copy: %d", n)
	}
	if rec := putBigScreen(s, `{"beaconcal_write_calendar_id":3}`); !strings.Contains(rec.Body.String(), `"access": "read"`) || !strings.Contains(rec.Body.String(), "give it Read") {
		t.Fatalf("save check with a read-only key: %s", rec.Body)
	}
	bc.set("old")
	if rec := putBigScreen(s, `{"beaconcal_write_calendar_id":3}`); !strings.Contains(rec.Body.String(), `"access": "unsupported"`) {
		t.Fatalf("save check on an old BeaconCal: %s", rec.Body)
	}

	// No calendar chosen: events stay in Outpost Hub, as before.
	bc.set("write")
	putBigScreen(s, `{"beaconcal_write_calendar_id":0}`)
	rec = add(`{"member_id":"sam","pin":"2468","title":"Local one","date":"` + day + `","all_day":true}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"saved_to": "wall"`) || len(mustWallEvents(t, db)) != 1 {
		t.Fatalf("local: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(bc.log(), "Local one") {
		t.Fatal("a local event went to BeaconCal")
	}
	if rec := putBigScreen(s, `{}`); strings.Contains(rec.Body.String(), "beaconcal_check") {
		t.Fatalf("checked with no calendar chosen: %s", rec.Body)
	}
}

// mustWallEvents is every event kept in Outpost Hub, a year either side.
func mustWallEvents(t *testing.T, db interface {
	WallEvents(ctx context.Context, from, to time.Time) ([]calendar.Event, error)
}) []calendar.Event {
	t.Helper()
	now := time.Now()
	evs, err := db.WallEvents(t.Context(), now.AddDate(-1, 0, 0), now.AddDate(1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	return evs
}
