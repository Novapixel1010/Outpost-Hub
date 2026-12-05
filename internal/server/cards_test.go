package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func cardReq(s *Server, method, path, body string) *httptest.ResponseRecorder {
	return send(s, method, path, "application/json", body, signedIn())
}

func decodeCard(t *testing.T, rec *httptest.ResponseRecorder) cardResponse {
	t.Helper()
	var cr cardResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return cr
}

func TestCardsNeedSignIn(t *testing.T) {
	s, db := newTestServerStore(t)
	cardReq(s, "POST", "/api/cards", `{"title":"Blog","url":"https://blog.example"}`)
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/cards"}, {"PUT", "/api/cards/blog"}, {"DELETE", "/api/cards/blog"},
	} {
		if rec := send(s, c.method, c.path, "application/json", `{"title":"Hacked","url":"https://evil.example"}`); rec.Code != 401 {
			t.Errorf("anonymous %s %s: %d", c.method, c.path, rec.Code)
		}
	}
	if rec := getAnon(s, "/api/cards"); rec.Code != 401 {
		t.Errorf("anonymous GET: %d", rec.Code)
	}
	if cards := db.Get().CustomCards; len(cards) != 1 || cards["blog"].Title != "Blog" {
		t.Fatalf("anonymous requests changed cards: %+v", cards)
	}
	// Cross-site requests are refused even when signed in.
	req := httptest.NewRequest("POST", "/api/cards", strings.NewReader(`{"title":"X","url":"https://x.example"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	signIn(req)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 403 || len(db.Get().CustomCards) != 1 {
		t.Fatalf("cross-site: %d", rec.Code)
	}
}

func TestCardsFlow(t *testing.T) {
	s, db := newTestServerStore(t)
	services := db.Get().Services

	rec := cardReq(s, "POST", "/api/cards", `{"title":"  My Blog  ","url":" https://blog.example.com/ ","group":"Reading","icon":"home","description":"Weekly posts"}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	cr := decodeCard(t, rec)
	if cr.Card.Host != "custom/my-blog" || cr.Card.Name != "My Blog" || cr.Card.Icon != "/static/icons/home.svg" || cr.Card.IconRef != "home" || cr.Version != db.Version() {
		t.Fatalf("create response %+v", cr)
	}

	// Shown on the page like any card, with the URL's host name.
	page := get(t, s, "/").Body.String()
	for _, want := range []string{`href="https://blog.example.com/"`, `<span class="name">My Blog</span>`, `<span class="host">blog.example.com</span>`, `Weekly posts`, `id="g-reading"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(page, "custom/my-blog</span>") {
		t.Error("page shows the internal key")
	}

	// Bad input.
	for _, body := range []string{
		`{"title":"","url":"https://x.example"}`,
		`{"title":"X","url":"javascript:alert(1)"}`,
		`{"title":"X","url":"data:text/html;base64,PHNjcmlwdD4="}`,
		`{"title":"X","url":"https://x.example","icon":"/icons/nope-0123456789ab.png"}`,
		`{"title":"X","url":"https://x.example","extra":1}`,
		`not json`,
	} {
		if rec := cardReq(s, "POST", "/api/cards", body); rec.Code != 400 {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := send(s, "POST", "/api/cards", "text/plain", `{"title":"X","url":"https://x.example"}`, signedIn()); rec.Code != 415 {
		t.Errorf("text/plain: %d", rec.Code)
	}

	// Edit: hidden cards leave the page.
	rec = cardReq(s, "PUT", "/api/cards/my-blog", `{"title":"Blog","url":"https://blog.example.com/","group":"Reading","hidden":true}`)
	if rec.Code != 200 || !decodeCard(t, rec).Card.Hidden {
		t.Fatalf("hide: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(get(t, s, "/").Body.String(), "blog.example.com") {
		t.Fatal("hidden card still on the page")
	}
	// Stale version.
	if rec := cardReq(s, "PUT", "/api/cards/my-blog", `{"title":"Blog","url":"https://blog.example.com/","version":"old.1"}`); rec.Code != 409 {
		t.Fatalf("stale: %d", rec.Code)
	}
	if rec := cardReq(s, "PUT", "/api/cards/missing", `{"title":"Blog","url":"https://blog.example.com/"}`); rec.Code != 404 {
		t.Fatalf("missing: %d", rec.Code)
	}
	if rec := cardReq(s, "PUT", "/api/cards/..%2Fx", `{"title":"Blog","url":"https://blog.example.com/"}`); rec.Code != 404 {
		t.Fatalf("bad id: %d", rec.Code)
	}

	// The layout editor sees it, and moves it like other cards.
	ed := editorOf(t, s)
	if len(ed.Hidden) == 0 || ed.Hidden[len(ed.Hidden)-1].Host != "custom/my-blog" {
		t.Fatalf("editor hidden %+v", ed.Hidden)
	}
	body := fmt.Sprintf(`{"version":%q,"groups":[{"name":"Media","services":["custom/my-blog","plex.home.arpa"]},{"name":"Services","services":["nas.lan"]}],"hidden":[]}`, ed.Version)
	if rec := putLayout(s, body, nil); rec.Code != 200 {
		t.Fatalf("layout: %d %s", rec.Code, rec.Body)
	}
	if c := db.Get().CustomCards["my-blog"]; c.Group != "Media" || c.Order != 10 || c.Hidden {
		t.Fatalf("after layout %+v", c)
	}
	if got := db.Get().Services["plex.home.arpa"]; got.Order != 20 || got.Name != services["plex.home.arpa"].Name {
		t.Fatalf("plex %+v", got)
	}
	ed = editorOf(t, s)
	if ed.Groups[0].Services[0].Host != "custom/my-blog" {
		t.Fatalf("editor order %+v", ed.Groups[0].Services)
	}

	// List.
	var list struct {
		Cards []struct {
			Host, Name string
		}
	}
	json.Unmarshal(get(t, s, "/api/cards").Body.Bytes(), &list)
	if len(list.Cards) != 1 || list.Cards[0].Name != "Blog" {
		t.Fatalf("list %s", get(t, s, "/api/cards").Body)
	}

	// Backups carry the card; restoring one brings it back.
	backup := get(t, s, "/api/backup").Body.Bytes()
	if rec := cardReq(s, "DELETE", "/api/cards/my-blog?version="+db.Version(), ""); rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := cardReq(s, "DELETE", "/api/cards/my-blog", ""); rec.Code != 404 {
		t.Fatalf("delete twice: %d", rec.Code)
	}
	if len(db.Get().CustomCards) != 0 || len(db.Get().Services) != len(services) {
		t.Fatalf("after delete: %+v %+v", db.Get().CustomCards, db.Get().Services)
	}
	if err := db.Restore(context.Background(), bytes.NewReader(backup)); err != nil {
		t.Fatal(err)
	}
	if c := db.Get().CustomCards["my-blog"]; c.Title != "Blog" || c.Group != "Media" {
		t.Fatalf("after restore %+v", c)
	}
}
