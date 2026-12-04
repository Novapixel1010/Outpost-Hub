package server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/service"
)

// fakeAdmin serves a Caddy-like /config/apps/http/servers listing hosts,
// with Caddy's Host check: allowHost "" means a unix socket endpoint.
func fakeAdmin(allowHost func(string) bool, hosts ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowHost(r.Host) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, `{"error":"host not allowed: %s"}`, r.Host)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/config/apps/http/servers" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		quoted, _ := json.Marshal(hosts)
		fmt.Fprintf(w, `{"srv0":{"listen":[":443"],"routes":[{"match":[{"host":%s}]}]}}`, quoted)
	})
}

func anyHost(string) bool { return true }

func caddyServer(t *testing.T) (*Server, *caddy.Client, *httptest.Server) {
	t.Helper()
	s, _ := newTestServerStore(t)
	first := httptest.NewServer(fakeAdmin(anyHost, "plex.home.arpa", "nas.lan"))
	t.Cleanup(first.Close)
	c := caddy.NewClient(first.URL, time.Hour)
	s.SetCaddy(c)
	s.dash.(*service.Aggregator).Discoverer = c
	return s, c, first
}

func decodeStatus(t *testing.T, rec *httptest.ResponseRecorder) caddy.Status {
	t.Helper()
	var st caddy.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return st
}

func TestCaddyEndpointsRequireSignIn(t *testing.T) {
	s, _, _ := caddyServer(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/admin/caddy/status", ""},
		{"POST", "/api/admin/caddy/test", `{"caddy_admin_url":"http://10.0.0.1:2019"}`},
		{"PUT", "/api/settings", `{"caddy_admin_url":"http://evil:2019"}`},
	} {
		if rec := send(s, c.method, c.path, "application/json", c.body); rec.Code != 401 {
			t.Errorf("%s %s: %d", c.method, c.path, rec.Code)
		}
	}
}

func TestCaddyTestAndStatus(t *testing.T) {
	s, _, first := caddyServer(t)
	signed := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		signIn(req)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}

	st := decodeStatus(t, signed("GET", "/api/admin/caddy/status", ""))
	if !st.Connected || st.DiscoveredCount != 2 || st.Endpoint != first.URL || st.CheckedAt.IsZero() {
		t.Fatalf("status %+v", st)
	}

	// Testing an address doesn't save it.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "http://" + ln.Addr().String()
	ln.Close()
	st = decodeStatus(t, signed("POST", "/api/admin/caddy/test", `{"caddy_admin_url":"`+dead+`"}`))
	if st.Connected || !strings.Contains(st.Error, "connection refused") {
		t.Fatalf("dead: %+v", st)
	}
	if got := s.db.Get().CaddyAdminURL; got == dead {
		t.Fatal("test saved the address")
	}
	for _, body := range []string{`{"caddy_admin_url":"ftp://x"}`, `{"caddy_admin_url":""}`, `{"caddy_admin_url":"unix://rel.sock"}`, `{"x":1}`} {
		if rec := signed("POST", "/api/admin/caddy/test", body); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	req := httptest.NewRequest("POST", "/api/admin/caddy/test", strings.NewReader(`{"caddy_admin_url":"`+dead+`"}`))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	signIn(req)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("cross-site test: %d", rec.Code)
	}
}

func TestCaddySaveHotSwaps(t *testing.T) {
	s, c, _ := caddyServer(t)
	cookie := &http.Cookie{Name: "outpost_session", Value: sessionToken}
	// Prime the cache with the first Caddy's hosts (cached for an hour).
	if body := getAnon(s, "/api/services").Body.String(); !strings.Contains(body, "plex.home.arpa") {
		t.Fatalf("first: %s", body)
	}

	// A unix socket Caddy with different hosts.
	dir, _ := os.MkdirTemp("", "ohs")
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "admin.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: fakeAdmin(func(h string) bool { return h == "" }, "photos.lan", "wiki.lan", "git.lan")}
	go srv.Serve(ln)
	defer srv.Close()

	v := editorOf(t, s).Version
	rec := send(s, "PUT", "/api/settings", "application/json", `{"caddy_admin_url":" unix:`+sock+` "}`, cookie)
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var res struct {
		CaddyAdminURL   string       `json:"caddy_admin_url"`
		Caddy           caddy.Status `json:"caddy"`
		PreviousVersion string       `json:"previous_version"`
	}
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res.CaddyAdminURL != "unix://"+sock || !res.Caddy.Connected || res.Caddy.DiscoveredCount != 3 || res.PreviousVersion != v {
		t.Fatalf("response %+v", res)
	}
	if c.Target() != "unix://"+sock {
		t.Fatalf("client target %q", c.Target())
	}
	// The dashboard shows the new Caddy's hosts right away, without a restart.
	body := getAnon(s, "/api/services").Body.String()
	if !strings.Contains(body, "photos.lan") || strings.Contains(body, "plex.home.arpa") {
		t.Fatalf("after swap: %s", body)
	}

	// Saving an unreachable address still saves, and says why it fails.
	rec = send(s, "PUT", "/api/settings", "application/json", `{"caddy_admin_url":"unix://`+filepath.Join(dir, "nope.sock")+`"}`, cookie)
	json.Unmarshal(rec.Body.Bytes(), &res)
	if rec.Code != 200 || res.Caddy.Connected || !strings.Contains(res.Caddy.Error, "socket not found") {
		t.Fatalf("unreachable: %d %s", rec.Code, rec.Body)
	}

	// Invalid addresses are refused and change nothing.
	before := s.db.Get().CaddyAdminURL
	for _, bad := range []string{`""`, `"gopher://x"`, `"http://"`, `5`} {
		rec := send(s, "PUT", "/api/settings", "application/json", `{"caddy_admin_url":`+bad+`}`, cookie)
		if rec.Code != 400 {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if s.db.Get().CaddyAdminURL != before || c.Target() != before {
		t.Fatal("refused address changed something")
	}

	// A title-only save leaves Caddy alone and reports no status.
	rec = send(s, "PUT", "/api/settings", "application/json", `{"title":"Home"}`, cookie)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"caddy":`) || c.Target() != before {
		t.Fatalf("title save: %d %s", rec.Code, rec.Body)
	}
	if rec := send(s, "PUT", "/api/settings", "application/json", `{}`, cookie); rec.Code != 400 {
		t.Fatalf("empty save: %d", rec.Code)
	}
}

func TestRestoreSwitchesCaddy(t *testing.T) {
	s, c, first := caddyServer(t)
	cookie := &http.Cookie{Name: "outpost_session", Value: sessionToken}
	send(s, "PUT", "/api/settings", "application/json", `{"caddy_admin_url":"`+first.URL+`"}`, cookie)
	snap := get(t, s, "/api/backup").Body.Bytes()

	second := httptest.NewServer(fakeAdmin(anyHost, "x.lan"))
	defer second.Close()
	send(s, "PUT", "/api/settings", "application/json", `{"caddy_admin_url":"`+second.URL+`"}`, cookie)
	if c.Target() != second.URL {
		t.Fatal("not switched")
	}
	if rec := restoreReq(s, "file", strings.NewReader(string(snap)), nil); rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if c.Target() != first.URL || c.Status().DiscoveredCount != 2 {
		t.Fatalf("after restore: %q %+v", c.Target(), c.Status())
	}
}
