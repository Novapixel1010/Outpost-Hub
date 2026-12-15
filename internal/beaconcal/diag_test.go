package beaconcal

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const diagKey = "bcal_ro_DIAG-secret"

// fetchErr runs Fetch and returns its FetchError, failing the test if
// there's none or it leaks the key.
func fetchErr(t *testing.T, client *http.Client, base string) *FetchError {
	t.Helper()
	start, end := Month(2026, time.December, time.UTC)
	_, _, err := Fetch(context.Background(), client, base, diagKey, start, end)
	var fe *FetchError
	if !errors.As(err, &fe) {
		t.Fatalf("%s: want a FetchError, got %v", base, err)
	}
	all := fe.Msg + " " + strings.Join(fe.Steps, " ")
	for _, a := range LogAttrs(err) {
		if s, ok := a.(string); ok {
			all += " " + s
		}
	}
	if strings.Contains(all, diagKey) || strings.Contains(all, "start=") {
		t.Fatalf("%s: the error leaks the key or query: %s", base, all)
	}
	return fe
}

func shortTimeout(t *testing.T) {
	old := requestTimeout
	requestTimeout = 300 * time.Millisecond
	t.Cleanup(func() { requestTimeout = old })
}

func TestDiagnoseRefused(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	fe := fetchErr(t, http.DefaultClient, "http://"+addr)
	if fe.Stage != StageConnect || !strings.Contains(fe.Msg, "refused the connection") || !strings.Contains(fe.Msg, addr) {
		t.Fatalf("%+v", fe)
	}
}

func TestDiagnoseConnectTimeout(t *testing.T) {
	shortTimeout(t)
	// A dialer that never gets through, like a dropped SYN.
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}}
	fe := fetchErr(t, client, "http://10.17.1.3:8081")
	if fe.Stage != StageConnect || !strings.Contains(fe.Msg, "couldn't open a connection to 10.17.1.3:8081 within 300ms") {
		t.Fatalf("%+v", fe)
	}
}

func TestDiagnoseNoAnswer(t *testing.T) {
	shortTimeout(t)
	// Accepts the connection, never answers.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	fe := fetchErr(t, http.DefaultClient, "http://"+l.Addr().String())
	if fe.Stage != StageWait || !strings.Contains(fe.Msg, "connected to") || fe.Addr == "" {
		t.Fatalf("%+v", fe)
	}
	if !strings.Contains(strings.Join(fe.Steps, ";"), "request sent") {
		t.Fatalf("steps: %v", fe.Steps)
	}
}

func TestDiagnoseUntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	// http.DefaultClient doesn't trust the test server's own CA.
	fe := fetchErr(t, http.DefaultClient, srv.URL+"/api/v1/events")
	if fe.Stage != StageTLS || !strings.Contains(fe.Msg, "isn't trusted") || !strings.Contains(fe.Msg, "/etc/ssl/certs") {
		t.Fatalf("%+v", fe)
	}
	if fe.URL != srv.URL+EventsPath {
		t.Fatalf("pasted API path not dropped: %s", fe.URL)
	}
}

func TestDiagnoseSchemeMixups(t *testing.T) {
	plain := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(plain.Close)
	fe := fetchErr(t, http.DefaultClient, strings.Replace(plain.URL, "http://", "https://", 1))
	if fe.Stage != StageTLS || !strings.Contains(fe.Msg, "http://") {
		t.Fatalf("https to an http port: %+v", fe)
	}
	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(tlsSrv.Close)
	fe = fetchErr(t, http.DefaultClient, strings.Replace(tlsSrv.URL, "https://", "http://", 1))
	if !strings.Contains(fe.Msg, "https://") {
		t.Fatalf("http to an https port: %+v", fe)
	}
}

func TestDiagnoseStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a" + EventsPath:
			w.WriteHeader(401)
			w.Write([]byte(`{"error":{"code":"unauthenticated","message":"invalid or revoked API key"}}`))
		case "/b" + EventsPath:
			w.WriteHeader(502)
		case "/c" + EventsPath:
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html>login</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	if fe := fetchErr(t, srv.Client(), srv.URL+"/a"); !errors.Is(fe, ErrUnauthorized) || !strings.Contains(fe.Msg, "invalid or revoked") || fe.Status != 401 {
		t.Errorf("401: %+v", fe)
	}
	if fe := fetchErr(t, srv.Client(), srv.URL+"/b"); !strings.Contains(fe.Msg, "reverse proxy") {
		t.Errorf("502: %+v", fe)
	}
	if fe := fetchErr(t, srv.Client(), srv.URL+"/c"); fe.Stage != StageParse || !strings.Contains(fe.Msg, "text/html") {
		t.Errorf("html: %+v", fe)
	}
	if fe := fetchErr(t, srv.Client(), srv.URL+"/nope"); !errors.Is(fe, ErrNotFound) || !strings.Contains(fe.Msg, "base address") {
		t.Errorf("404: %+v", fe)
	}
}

func TestDiagnoseDNS(t *testing.T) {
	fe := fetchErr(t, http.DefaultClient, "http://no-such-host.invalid:8081")
	if fe.Stage != StageDNS || !strings.Contains(fe.Msg, "no-such-host.invalid") {
		t.Fatalf("%+v", fe)
	}
}
