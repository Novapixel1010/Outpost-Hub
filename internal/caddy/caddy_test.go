package caddy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const sample = `{
  "srv0": {
    "listen": [":443"],
    "routes": [
      {"match": [{"host": ["plex.home.arpa"]}], "handle": [{"handler": "subroute", "routes": [
        {"handle": [{"handler": "reverse_proxy"}]}
      ]}]},
      {"match": [{"host": ["Photos.home.arpa", "*.wild.arpa", "{env.HOST}"]}], "handle": [{"handler": "reverse_proxy"}]},
      {"handle": [{"handler": "subroute", "routes": [
        {"match": [{"host": ["nested.home.arpa"]}]}
      ]}]}
    ]
  },
  "srv1": {
    "listen": [":8081"],
    "automatic_https": {"disable": true},
    "routes": [{"match": [{"host": ["wiki.lan"]}]}]
  },
  "srv2": {
    "listen": [":80"],
    "routes": [{"match": [{"host": ["plex.home.arpa", "printer.lan"]}]}]
  }
}`

func TestParseServers(t *testing.T) {
	hosts, err := ParseServers([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"nested.home.arpa": "https://nested.home.arpa",
		"photos.home.arpa": "https://photos.home.arpa",
		"plex.home.arpa":   "https://plex.home.arpa",
		"printer.lan":      "http://printer.lan",
		"wiki.lan":         "http://wiki.lan:8081",
	}
	if len(hosts) != len(want) {
		t.Fatalf("got %d hosts: %+v", len(hosts), hosts)
	}
	for _, h := range hosts {
		if want[h.Name] != h.URL {
			t.Errorf("%s: got %q want %q", h.Name, h.URL, want[h.Name])
		}
	}
}

func TestParseServersNull(t *testing.T) {
	hosts, err := ParseServers([]byte("null"))
	if err != nil || len(hosts) != 0 {
		t.Fatalf("hosts=%v err=%v", hosts, err)
	}
}

func TestClientCachesAndKeepsLastGood(t *testing.T) {
	var calls, fail atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/config/apps/http/servers" {
			http.NotFound(w, r)
			return
		}
		if fail.Load() == 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Write([]byte(sample))
	}))
	defer ts.Close()

	c := NewClient(ts.URL, time.Hour)
	ctx := context.Background()
	if h, err := c.Hosts(ctx); err != nil || len(h) != 5 {
		t.Fatalf("h=%v err=%v", h, err)
	}
	c.Hosts(ctx)
	if calls.Load() != 1 {
		t.Fatalf("expected cached result, got %d calls", calls.Load())
	}

	fail.Store(1)
	c.Configure(ts.URL, 0) // expire cache, same URL keeps last good hosts
	h, err := c.Hosts(ctx)
	if err == nil || len(h) != 5 {
		t.Fatalf("expected stale hosts with error, h=%d err=%v", len(h), err)
	}
}
