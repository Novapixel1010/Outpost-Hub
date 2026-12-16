package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/novapixel1010/outpost-hub/internal/service"
)

func putTabs(h http.Handler, body string, signedIn bool, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/api/tabs", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if signedIn {
		signIn(req)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func tabsOf(t *testing.T, rec *httptest.ResponseRecorder) service.TabsView {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var v service.TabsView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTabsNeedSignIn(t *testing.T) {
	s, db := newTestServerStore(t)
	before := db.Version()
	if rec := getAnon(s, "/api/tabs"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET: %d", rec.Code)
	}
	if rec := putTabs(s, `{"enabled":true}`, false, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT: %d", rec.Code)
	}
	if rec := putTabs(s, `{"enabled":true}`, true, map[string]string{"Sec-Fetch-Site": "cross-site"}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site PUT: %d", rec.Code)
	}
	if db.Version() != before || db.Get().Tabs.Enabled {
		t.Fatal("tabs changed")
	}
}

func TestTabsFlow(t *testing.T) {
	s, db := newTestServerStore(t)

	// Off by default: no tab bar, every card shown as before.
	page := get(t, s, "/").Body.String()
	if strings.Contains(page, "dash-tabs") || !strings.Contains(page, `href="https://plex.home.arpa"`) || !strings.Contains(page, `href="https://nas.lan"`) {
		t.Fatal("off: page has tabs or lost cards")
	}
	v := tabsOf(t, get(t, s, "/api/tabs"))
	if v.Enabled || v.DefaultTab != "services" || len(v.Tabs) != 2 || v.Tabs[0].Cards != 2 || v.Version == "" {
		t.Fatalf("defaults: %+v", v)
	}

	// Turn it on and add a tab.
	v = tabsOf(t, putTabs(s, `{"enabled":true,"tabs":[{"id":"services","name":"Services"},{"id":"bookmarks","name":"Bookmarks"},{"name":"<Kids>"}]}`, true, nil))
	if !v.Enabled || len(v.Tabs) != 3 || v.Tabs[2].ID != "kids" || v.Tabs[2].Name != "<Kids>" {
		t.Fatalf("after add: %+v", v)
	}

	// Move Plex to Kids from Edit mode.
	ed := editorOf(t, s)
	if ed.Tabs == nil || len(ed.Tabs.Tabs) != 3 {
		t.Fatalf("editor tabs %+v", ed.Tabs)
	}
	rec := putLayout(s, `{"version":"`+ed.Version+`","groups":[{"name":"Media","services":["plex.home.arpa"]},{"name":"Services","services":["nas.lan"]}],
	  "hidden":[],"tabs":{"plex.home.arpa":"kids"}}`, nil)
	if rec.Code != 200 {
		t.Fatalf("layout: %d %s", rec.Code, rec.Body)
	}
	if db.Get().Services["plex.home.arpa"].Tab != "kids" {
		t.Fatal("tab not saved")
	}

	page = get(t, s, "/").Body.String()
	for _, want := range []string{
		`class="dash-tabs"`,
		`id="dtab-kids" href="?tab=kids"`,
		`&lt;Kids&gt;`, // escaped
		`id="dpanel-services" role="tabpanel" aria-labelledby="dtab-services" data-tab-panel="services">`,
		`data-tab-panel="kids" hidden>`,
		`Nothing on this tab yet`, // Bookmarks is empty
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	if strings.Contains(page, "<Kids>") {
		t.Error("tab name not escaped")
	}
	// Both cards are still in the page, each in its tab's panel.
	kids := page[strings.Index(page, `data-tab-panel="kids"`):]
	if !strings.Contains(kids, `href="https://plex.home.arpa"`) || strings.Contains(kids, `href="https://nas.lan"`) {
		t.Error("Plex isn't on the Kids tab")
	}
	// ?tab= picks the open tab.
	page = getAnon(s, "/?tab=kids").Body.String()
	if !strings.Contains(page, `data-tab-panel="services" hidden>`) || !strings.Contains(page, `data-tab-panel="kids">`) {
		t.Error("?tab=kids didn't open Kids")
	}
	if strings.Contains(page, "Click <strong>Edit</strong>, open this tab") {
		t.Error("visitors get the signed-in hint")
	}
	if page := getAnon(s, "/?tab=nope").Body.String(); !strings.Contains(page, `data-tab-panel="services">`) {
		t.Error("unknown ?tab= didn't fall back to the first tab")
	}

	// The default tab for new cards; removing Kids sends Plex back.
	v = tabsOf(t, putTabs(s, `{"default_tab":"bookmarks"}`, true, nil))
	if v.DefaultTab != "bookmarks" || v.Tabs[0].Cards != 1 || v.Tabs[2].Cards != 1 {
		t.Fatalf("default: %+v", v)
	}
	v = tabsOf(t, putTabs(s, `{"tabs":[{"id":"bookmarks","name":"Links"},{"id":"services","name":"Services"}]}`, true, nil))
	if len(v.Tabs) != 2 || v.Tabs[0].Name != "Links" || db.Get().Services["plex.home.arpa"].Tab != "bookmarks" || v.Tabs[0].Cards != 1 || v.Tabs[1].Cards != 1 {
		t.Fatalf("after remove: %+v plex=%q", v, db.Get().Services["plex.home.arpa"].Tab)
	}

	// Off again: one dashboard with everything, tabs kept for later.
	tabsOf(t, putTabs(s, `{"enabled":false}`, true, nil))
	page = getAnon(s, "/").Body.String()
	if strings.Contains(page, "dash-tabs") || strings.Contains(page, "dash-panel") ||
		!strings.Contains(page, `href="https://plex.home.arpa"`) || !strings.Contains(page, `href="https://nas.lan"`) {
		t.Fatal("off again: page has tabs or lost cards")
	}
	if tb := db.Get().Tabs; len(tb.List) != 2 || tb.List[0].Name != "Links" {
		t.Fatalf("tabs lost: %+v", tb)
	}
}

func TestTabsRejects(t *testing.T) {
	s, db := newTestServerStore(t)
	before := db.Version()
	for name, body := range map[string]string{
		"system tab removed": `{"tabs":[{"id":"services","name":"Services"}]}`,
		"blank name":         `{"tabs":[{"id":"services","name":"Services"},{"id":"bookmarks","name":"Bookmarks"},{"name":" "}]}`,
		"unknown default":    `{"default_tab":"nope"}`,
		"unknown field":      `{"enabled":true,"secret":1}`,
		"not json":           `enabled`,
	} {
		if rec := putTabs(s, body, true, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := putTabs(s, `{"version":"old.1","enabled":true}`, true, nil); rec.Code != http.StatusConflict {
		t.Errorf("stale version: %d", rec.Code)
	}
	if db.Version() != before {
		t.Fatal("a rejected request changed the dashboard")
	}
	// A card can't be added to a tab that doesn't exist.
	req := httptest.NewRequest(http.MethodPost, "/api/cards", strings.NewReader(`{"title":"A","url":"https://a.example","tab":"nope"}`))
	req.Header.Set("Content-Type", "application/json")
	signIn(req)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("card on a missing tab: %d %s", rec.Code, rec.Body)
	}
}
