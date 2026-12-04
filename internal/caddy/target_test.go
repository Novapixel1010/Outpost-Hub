package caddy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestParseTarget(t *testing.T) {
	good := map[string]string{
		"http://caddy:2019":             "http://caddy:2019",
		"  HTTP://Caddy:2019/  ":        "http://caddy:2019",
		"https://admin.lan/caddy/":      "https://admin.lan/caddy",
		"http://[::1]:2019":             "http://[::1]:2019",
		"unix:///run/caddy/admin.sock":  "unix:///run/caddy/admin.sock",
		"unix:/run/caddy/admin.sock":    "unix:///run/caddy/admin.sock",
		"UNIX:///run//caddy/./a.sock":   "unix:///run/caddy/a.sock",
		"unix:///run/caddy/../admin.so": "unix:///run/admin.so",
	}
	for in, want := range good {
		got, err := ParseTarget(in)
		if err != nil || got.Raw != want {
			t.Errorf("%q: got %q, %v; want %q", in, got.Raw, err, want)
		}
	}
	bad := map[string]string{
		"":                            "enter the Caddy admin API address",
		"   ":                         "enter the Caddy admin API address",
		"caddy:2019":                  "isn't supported",
		"localhost":                   "no scheme",
		"ftp://caddy":                 "isn't supported",
		"tcp://caddy:2019":            "isn't supported",
		"http://":                     "no host",
		"http://:2019":                "no host",
		"http://user:pw@caddy:2019":   "user name",
		"http://caddy:2019/?x=1":      "query",
		"http://caddy:99999":          "invalid port",
		"unix://run/caddy/admin.sock": "three slashes",
		"unix:relative.sock":          "absolute path",
		"unix:///":                    "file path",
		"unix:///run/a.sock?x":        "can't contain",
		"http://caddy:2019\n":         "", // trailing whitespace is trimmed: valid
	}
	for in, want := range bad {
		_, err := ParseTarget(in)
		if want == "" {
			if err != nil {
				t.Errorf("%q: unexpected error %v", in, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want error containing %q", in, err, want)
		}
	}
	if _, err := ParseTarget("http://ca\x00ddy"); err == nil {
		t.Error("control characters accepted")
	}
}

// fakeCaddy answers like Caddy's admin API, including its Host check:
// on a unix socket only an empty Host is allowed, on TCP only the hosts
// in allowed.
func fakeCaddy(allowed ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := false
		for _, h := range allowed {
			if r.Host == h {
				ok = true
			}
		}
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, `{"error":"host not allowed: %s"}`, r.Host)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != "/config/apps/http/servers" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(sample))
	})
}

func serveUnix(t *testing.T, h http.Handler) string {
	t.Helper()
	// Socket paths are limited to ~100 bytes; t.TempDir() can be longer.
	dir, err := os.MkdirTemp("", "ohs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "admin.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func TestUnixSocket(t *testing.T) {
	sock := serveUnix(t, fakeCaddy("")) // Caddy: empty Host on sockets
	st := Probe(context.Background(), "unix://"+sock)
	if !st.Connected || st.DiscoveredCount != 5 || st.Endpoint != "unix://"+sock || st.Error != "" {
		t.Fatalf("probe: %+v", st)
	}
	c := NewClient("unix:"+sock, time.Minute)
	if h, err := c.Hosts(context.Background()); err != nil || len(h) != 5 {
		t.Fatalf("hosts %v %v", h, err)
	}
}

func TestDiagnostics(t *testing.T) {
	ctx := context.Background()
	tcp := httptest.NewServer(fakeCaddy("localhost:2019")) // origins not including our address
	defer tcp.Close()
	notCaddy := httptest.NewServer(http.NotFoundHandler())
	defer notCaddy.Close()
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) }))
	defer garbage.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer slow.Close()

	// A port with nothing listening.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := "http://" + ln.Addr().String()
	ln.Close()

	// A socket file nobody listens on.
	dir, _ := os.MkdirTemp("", "ohs")
	defer os.RemoveAll(dir)
	dead := filepath.Join(dir, "dead.sock")
	l2, _ := net.Listen("unix", dead)
	l2.(*net.UnixListener).SetUnlinkOnClose(false)
	l2.Close()

	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()

	cases := []struct {
		name, addr string
		ctx        context.Context
		want       string
	}{
		{"host not allowed", tcp.URL, ctx, "403 host not allowed"},
		{"not caddy", notCaddy.URL, ctx, "404"},
		{"garbage", garbage.URL, ctx, "not with Caddy's config"},
		{"refused", closed, ctx, "connection refused"},
		{"no socket", "unix://" + filepath.Join(dir, "missing.sock"), ctx, "socket not found"},
		{"dead socket", "unix://" + dead, ctx, "connection refused"},
		{"timeout", slow.URL, short, "timeout"},
		{"https to http", strings.Replace(garbage.URL, "http:", "https:", 1), ctx, "use http://"},
		{"bad address", "ftp://x", ctx, "isn't supported"},
	}
	for _, c := range cases {
		st := Probe(c.ctx, c.addr)
		if st.Connected || !strings.Contains(st.Error, c.want) || st.CheckedAt.IsZero() {
			t.Errorf("%s: %+v", c.name, st)
		}
	}

	// Permission errors can't be produced as root; check the wording directly.
	tg, _ := ParseTarget("unix:///run/caddy/admin.sock")
	msg := Explain(tg, &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.EACCES)})
	if !strings.Contains(msg, "permission denied") || !strings.Contains(msg, "65532") {
		t.Errorf("permission message: %q", msg)
	}
	if msg := Explain(tg, errors.New("caddy admin API: odd")); msg != "odd" {
		t.Errorf("fallback message: %q", msg)
	}
}

func TestSetTargetHotSwap(t *testing.T) {
	a := httptest.NewServer(fakeCaddy())
	a.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"s":{"listen":[":443"],"routes":[{"match":[{"host":["a.lan"]}]}]}}`))
	})
	defer a.Close()
	sock := serveUnix(t, fakeCaddy(""))

	c := NewClient(a.URL, time.Hour)
	ctx := context.Background()
	if h, _ := c.Hosts(ctx); len(h) != 1 || h[0].Name != "a.lan" {
		t.Fatalf("first target: %v", h)
	}
	if err := c.SetTarget("gopher://nope"); err == nil || c.Target() != a.URL {
		t.Fatal("invalid target accepted or current one lost")
	}
	if err := c.SetTarget("unix://" + sock); err != nil {
		t.Fatal(err)
	}
	// The cache is dropped: the next call reads the new target at once.
	if h, _ := c.Hosts(ctx); len(h) != 5 {
		t.Fatalf("after swap: %v", h)
	}
	if st := c.Status(); !st.Connected || st.DiscoveredCount != 5 || st.Endpoint != "unix://"+sock {
		t.Fatalf("status %+v", st)
	}

	// Swapping while others read and refresh is race-free.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				c.SetTarget(a.URL)
			} else {
				c.SetTarget("unix://" + sock)
			}
		}(i)
		go func() {
			defer wg.Done()
			c.Refresh(ctx)
			c.Hosts(ctx)
		}()
	}
	wg.Wait()
	c.SetTarget(a.URL)
	if st := c.Refresh(ctx); !st.Connected || st.DiscoveredCount != 1 || st.Endpoint != a.URL {
		t.Fatalf("final status %+v", st)
	}

	// An empty target turns discovery off.
	c.SetTarget("")
	if h, err := c.Hosts(ctx); h != nil || err != nil {
		t.Fatalf("disabled: %v %v", h, err)
	}
}

// Without the empty-Host trick, the socket endpoint refuses the request.
func TestUnixSocketNeedsEmptyHost(t *testing.T) {
	sock := serveUnix(t, fakeCaddy(""))
	tg, _ := ParseTarget("unix://" + sock)
	req, _ := http.NewRequest(http.MethodGet, tg.base+"/config/apps/http/servers", nil)
	resp, err := tg.client().Do(req) // Host left as the placeholder
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("placeholder Host got %d; the fake isn't checking Host", resp.StatusCode)
	}
}
