package linkding

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const token = "ld-SECRET-token-123"

// fakeLinkding answers /api/bookmarks/ for token like Linkding does.
func fakeLinkding(t *testing.T, calls *atomic.Int32, status *atomic.Int32) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			calls.Add(1)
		}
		if r.URL.Path != BookmarksPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Token "+token {
			w.WriteHeader(401)
			w.Write([]byte(`{"detail":"Invalid token."}`))
			return
		}
		if status != nil && status.Load() != 0 {
			w.WriteHeader(int(status.Load()))
			return
		}
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"count": 42, "next": null, "previous": null, "results": [
		  {"id": 1, "url": "https://go.dev/doc/", "title": "Go docs", "description": "", "notes": "Read the\n\n  memory model\r\nsection", "website_title": "ignored", "tag_names": ["go", "docs"]},
		  {"id": 2, "url": "https://example.com/page", "title": "", "website_title": "Example <b>page</b>", "description": "", "website_description": "From the site", "notes": "", "tag_names": []},
		  {"id": 3, "url": "javascript:alert(1)", "title": "Bad", "tag_names": []},
		  {"id": 4, "url": "https://blank.example/path/", "title": "", "tag_names": null}
		]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &queries
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		" https://bookmarks.example.com/ ":         "https://bookmarks.example.com",
		"http://10.0.0.5:9090/linkding//":          "http://10.0.0.5:9090/linkding",
		"https://ld.example/api/bookmarks/":        "https://ld.example",
		"https://ld.example/linkding/api":          "https://ld.example/linkding",
		"http://linkding:9090/api/bookmarks/?q=hi": "",
	} {
		got, err := NormalizeURL(in)
		if want == "" {
			if err == nil {
				t.Errorf("NormalizeURL(%q) = %q, want an error", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ld.example", "ftp://x", "javascript:alert(1)", "https://u:p@x", "https://x/#f", "https://x y"} {
		if got, err := NormalizeURL(bad); err == nil {
			t.Errorf("NormalizeURL(%q) = %q, want an error", bad, got)
		}
	}
}

func TestCleanTokenAndName(t *testing.T) {
	if tok, err := CleanToken("  Token abc123 "); err != nil || tok != "abc123" {
		t.Errorf("CleanToken: %q %v", tok, err)
	}
	for _, bad := range []string{"a b", "a\nb", strings.Repeat("a", MaxTokenLen+1)} {
		if _, err := CleanToken(bad); err == nil {
			t.Errorf("CleanToken(%q) accepted", bad)
		}
	}
	if n, _ := CleanName("  My   Bookmarks ", "Linkding"); n != "My Bookmarks" {
		t.Errorf("CleanName: %q", n)
	}
	if n, _ := CleanName(" ", "Linkding"); n != "Linkding" {
		t.Errorf("CleanName empty: %q", n)
	}
	if _, err := CleanName(strings.Repeat("x", MaxNameLen+1), "Linkding"); err == nil {
		t.Error("long name accepted")
	}
}

func TestSearch(t *testing.T) {
	srv, queries := fakeLinkding(t, nil, nil)
	res, err := Search(context.Background(), srv.Client(), srv.URL+"/api/bookmarks", token, "go #docs", Limit)
	if err != nil {
		t.Fatal(err)
	}
	if got := (*queries)[0]; got != "limit=25&q=go+%23docs" {
		t.Fatalf("query %q", got)
	}
	if res.Count != 42 || len(res.Bookmarks) != 3 {
		t.Fatalf("result: %+v", res)
	}
	b := res.Bookmarks
	if b[0].Title != "Go docs" || b[0].Notes != "Read the\nmemory model\nsection" || strings.Join(b[0].Tags, ",") != "go,docs" {
		t.Errorf("first: %+v", b[0])
	}
	// Linkding's fetched title and description fill in empty ones; empty
	// notes and tags stay empty.
	if b[1].Title != "Example <b>page</b>" || b[1].Description != "From the site" || b[1].Notes != "" || len(b[1].Tags) != 0 || b[1].Tags == nil {
		t.Errorf("second: %+v", b[1])
	}
	// javascript: links are dropped; no title falls back to the address.
	if b[2].URL != "https://blank.example/path/" || b[2].Title != "blank.example/path" {
		t.Errorf("third: %+v", b[2])
	}
}

func TestSearchErrors(t *testing.T) {
	var status atomic.Int32
	srv, _ := fakeLinkding(t, nil, &status)
	ctx := context.Background()
	_, err := Search(ctx, srv.Client(), srv.URL, "wrong-token-xyz", "q", Limit)
	if !errors.Is(err, ErrUnauthorized) || strings.Contains(err.Error(), "wrong-token-xyz") || !strings.Contains(err.Error(), "Integrations") {
		t.Errorf("bad token: %v", err)
	}
	if _, err := Search(ctx, srv.Client(), srv.URL+"/nope", token, "q", Limit); !errors.Is(err, ErrNotFound) {
		t.Errorf("wrong path: %v", err)
	}
	status.Store(502)
	if _, err := Search(ctx, srv.Client(), srv.URL, token, "q", Limit); err == nil || !strings.Contains(err.Error(), "reverse proxy") {
		t.Errorf("502: %v", err)
	}
	status.Store(0)

	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html>login</html>"))
	}))
	t.Cleanup(html.Close)
	if _, err := Search(ctx, html.Client(), html.URL, token, "q", Limit); !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "text/html") {
		t.Errorf("html: %v", err)
	}

	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	if _, err := Search(ctx, http.DefaultClient, "http://"+addr, token, "secret query", Limit); err == nil ||
		!strings.Contains(err.Error(), "refused the connection") || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), token) {
		t.Errorf("refused: %v", err)
	}

	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(tlsSrv.Close)
	if _, err := Search(ctx, http.DefaultClient, tlsSrv.URL, token, "q", Limit); err == nil || !strings.Contains(err.Error(), "isn't trusted") {
		t.Errorf("tls: %v", err)
	}

	old := requestTimeout
	requestTimeout = 200 * time.Millisecond
	defer func() { requestTimeout = old }()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(slow.Close)
	if _, err := Search(ctx, slow.Client(), slow.URL, token, "q", Limit); err == nil || !strings.Contains(err.Error(), "didn't answer within") {
		t.Errorf("slow: %v", err)
	}
}

func TestCache(t *testing.T) {
	var calls, status atomic.Int32
	srv, _ := fakeLinkding(t, &calls, &status)
	c := NewCache(srv.Client())
	now := time.Now()
	c.now = func() time.Time { return now }
	ctx := context.Background()

	if res, err := c.Search(ctx, srv.URL, token, "Go"); err != nil || len(res.Bookmarks) != 3 {
		t.Fatalf("first: %+v %v", res, err)
	}
	c.Search(ctx, srv.URL, token, "go") // same search, any case
	if n := calls.Load(); n != 1 {
		t.Fatalf("not cached: %d", n)
	}
	now = now.Add(TTL + time.Second)
	status.Store(500)
	if _, err := c.Search(ctx, srv.URL, token, "go"); err == nil {
		t.Fatal("expected the failure")
	}
	c.Search(ctx, srv.URL, token, "go")
	if n := calls.Load(); n != 2 {
		t.Fatalf("failure not remembered: %d", n)
	}

	// Many viewers at once: one request.
	status.Store(0)
	calls.Store(0)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.Search(ctx, srv.URL, token, "together") }()
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("concurrent: %d", n)
	}
	for i := 0; i < MaxEntries+20; i++ {
		c.Search(ctx, srv.URL, token, "q"+string(rune('a'+i%26))+strings.Repeat("x", i))
	}
	c.mu.RLock()
	n := len(c.entries)
	c.mu.RUnlock()
	if n > MaxEntries {
		t.Fatalf("%d entries", n)
	}
	if total, err := c.Check(ctx, srv.URL, token); err != nil || total != 42 {
		t.Fatalf("check: %d %v", total, err)
	}
}
