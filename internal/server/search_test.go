package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

const ldToken = "ld-SECRET-token-789"

// fakeLinkdingAPI answers /api/bookmarks/ for ldToken; status overrides it.
func fakeLinkdingAPI(t *testing.T, status, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/bookmarks/" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Token "+ldToken {
			http.Error(w, `{"detail":"Invalid token."}`, 401)
			return
		}
		if code := status.Load(); code != 0 {
			http.Error(w, "nope", int(code))
			return
		}
		q := r.URL.Query().Get("q")
		w.Header().Set("Content-Type", "application/json")
		if q == "" { // the check on save
			w.Write([]byte(`{"count": 7, "results": [{"id": 9, "url": "https://x.example", "title": "x", "tag_names": []}]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"count": 2, "results": []map[string]any{
			{"id": 1, "url": "https://wiki.example/" + url.PathEscape(q), "title": "Wiki: " + q, "notes": "<script>alert(1)</script>", "tag_names": []string{"home", "docs"}},
			{"id": 2, "url": "https://plain.example", "title": "", "website_title": "Plain", "notes": "", "tag_names": []string{}},
		}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestLinkdingSettingsAuthAndValidation(t *testing.T) {
	s, db := newTestServerStore(t)
	body := `{"linkding_enabled":true,"linkding_url":"http://x","linkding_token":"t"}`
	for _, m := range []string{"PUT", "POST"} {
		if rec := send(s, m, "/api/addons", "application/json", body); rec.Code != 401 {
			t.Errorf("anonymous %s: %d", m, rec.Code)
		}
	}
	if a := db.Get().Addons; a.LinkdingEnabled || a.LinkdingURL != "" || a.LinkdingToken != "" {
		t.Fatalf("anonymous request saved %v", a)
	}
	for body, want := range map[string]string{
		`{"linkding_enabled":true}`:                                    "enter its URL and an API token",
		`{"linkding_enabled":true,"linkding_url":"https://l.example"}`: "enter its URL and an API token",
		`{"linkding_url":"ftp://l.example"}`:                           "http:// or https://",
		`{"linkding_url":"https://u:p@l.example"}`:                     "API token field",
		`{"linkding_token":"a b"}`:                                     "look like a Linkding API token",
		`{"linkding_name":"` + strings.Repeat("n", 41) + `"}`:          "longer than 40",
	} {
		if rec := putAddons(s, body); rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%.60s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := getAnon(s, "/api/search?q=wiki"); rec.Code != 404 {
		t.Fatalf("search while off: %d", rec.Code)
	}
	if page := getAnon(s, "/").Body.String(); strings.Contains(page, "data-bookmarks") || strings.Contains(page, "bookmark-results") {
		t.Fatal("bookmark search on the page while off")
	}
}

func TestLinkdingSearch(t *testing.T) {
	var status, calls atomic.Int32
	ld := fakeLinkdingAPI(t, &status, &calls)
	s, db := newTestServerStore(t)
	var logs bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))

	rec := putAddons(s, `{"linkding_enabled":true,"linkding_url":" `+ld.URL+`/api/bookmarks/ ","linkding_token":" `+ldToken+` ","linkding_name":"  Family <b>Links</b> "}`)
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var res map[string]any
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res["linkding_url"] != ld.URL || res["linkding_token_set"] != true || res["linkding_name"] != "Family <b>Links</b>" {
		t.Fatalf("answer: %s", rec.Body)
	}
	if c, _ := res["linkding_check"].(map[string]any); c["ok"] != true || c["bookmarks"] != float64(7) {
		t.Fatalf("check: %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), ldToken) {
		t.Fatal("the token came back")
	}
	if a := db.Get().Addons; a.LinkdingToken != ldToken || a.LinkdingName != "Family <b>Links</b>" {
		t.Fatalf("saved %v", a)
	}

	// The page gets the switch and the (escaped) name, never the token or address.
	page := getAnon(s, "/").Body.String()
	if !strings.Contains(page, `data-bookmarks="on"`) || !strings.Contains(page, `id="bookmark-results"`) {
		t.Fatal("bookmark search missing from the page")
	}
	if strings.Contains(page, "<b>Links</b>") || !strings.Contains(page, "Family &lt;b&gt;Links&lt;/b&gt;") {
		t.Fatal("name not escaped")
	}
	if strings.Contains(page, ldToken) || strings.Contains(page, ld.URL) {
		t.Fatal("page leaks the Linkding settings")
	}
	if strings.Contains(send(s, "GET", "/api/addons", "", "", signedIn()).Body.String(), ldToken) {
		t.Fatal("GET /api/addons leaks the token")
	}

	// Anyone who can see the dashboard can search.
	calls.Store(0)
	rec = getAnon(s, "/api/search?q=%20home%20%20lab%20")
	var got searchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != 200 || err != nil {
		t.Fatalf("search: %d %s", rec.Code, rec.Body)
	}
	if got.Query != "home lab" || got.Source != "Family <b>Links</b>" || got.Count != 2 || len(got.Results) != 2 || got.Status != "ok" {
		t.Fatalf("search: %s", rec.Body)
	}
	if r := got.Results[0]; r.Title != "Wiki: home lab" || r.Notes != "<script>alert(1)</script>" || strings.Join(r.Tags, ",") != "home,docs" {
		t.Fatalf("first: %+v", r)
	}
	if r := got.Results[1]; r.Title != "Plain" || r.Notes != "" || len(r.Tags) != 0 {
		t.Fatalf("second: %+v", r)
	}
	if strings.Contains(rec.Body.String(), ldToken) || strings.Contains(rec.Body.String(), ld.URL) {
		t.Fatal("search answer leaks the settings")
	}
	getAnon(s, "/api/search?q=HOME+lab")
	if n := calls.Load(); n != 1 {
		t.Fatalf("not cached: %d calls", n)
	}
	// An empty search doesn't ask Linkding; an overlong one is refused.
	if rec := getAnon(s, "/api/search?q=+"); rec.Code != 200 || calls.Load() != 1 || !strings.Contains(rec.Body.String(), `"results": []`) {
		t.Fatalf("empty: %d %s", rec.Code, rec.Body)
	}
	if rec := getAnon(s, "/api/search?q="+strings.Repeat("a", 201)); rec.Code != 400 {
		t.Fatalf("long: %d", rec.Code)
	}

	// Linkding failing: no results and a note, plain for visitors.
	status.Store(503)
	rec = getAnon(s, "/api/search?q=outage")
	got = searchResponse{}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != 200 || got.Status != "error" || len(got.Results) != 0 || strings.Contains(got.Error, "503") {
		t.Fatalf("failing (visitor): %s", rec.Body)
	}
	rec = send(s, "GET", "/api/search?q=outage2", "", "", signedIn())
	got = searchResponse{}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Status != "error" || !strings.Contains(got.Error, "503") {
		t.Fatalf("failing (admin): %s", rec.Body)
	}
	if strings.Contains(logs.String(), ldToken) || !strings.Contains(logs.String(), "linkding") {
		t.Fatalf("logs: %s", logs.String())
	}

	// Turning it off: the endpoint and the page markup go away; the token stays.
	if rec := putAddons(s, `{"linkding_enabled":false}`); rec.Code != 200 || db.Get().Addons.LinkdingToken != ldToken {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if rec := getAnon(s, "/api/search?q=wiki"); rec.Code != 404 {
		t.Fatalf("search after turning off: %d", rec.Code)
	}
	// "" restores the default name; "" token removes it.
	if rec := putAddons(s, `{"linkding_name":"","linkding_token":""}`); rec.Code != 200 || db.Get().Addons.LinkdingName != "Linkding" || db.Get().Addons.LinkdingToken != "" {
		t.Fatalf("reset: %d %v", rec.Code, db.Get().Addons)
	}
}
