package beaconcal

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckAccessAndWriteErrors(t *testing.T) {
	answers := map[string]struct {
		status int
		body   string
	}{
		"write": {400, `{"error":{"code":"invalid_argument","message":"invalid event id"}}`},
		"read":  {403, `{"error":{"code":"read_only_key","message":"this API key is read-only"}}`},
		"old":   {405, ``},
		"down":  {502, `{"error":{"code":"upstream","message":"CalDAV said no"}}`},
	}
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/v1/events/0" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("probe: %s %s", r.Method, r.URL.Path)
		}
		a := answers[mode]
		w.WriteHeader(a.status)
		w.Write([]byte(a.body))
	}))
	defer srv.Close()
	for m, want := range map[string]Access{"write": AccessWrite, "read": AccessRead, "old": AccessUnsupported} {
		mode = m
		got, err := CheckAccess(context.Background(), srv.Client(), srv.URL, "k")
		if err != nil || got != want {
			t.Errorf("%s: %q %v", m, got, err)
		}
	}
	mode = "down"
	if _, err := CheckAccess(context.Background(), srv.Client(), srv.URL, "k"); err == nil || !strings.Contains(err.Error(), "CalDAV said no") {
		t.Errorf("down: %v", err)
	}
	mode = "read"
	err := DeleteEvent(context.Background(), srv.Client(), srv.URL, "k", 0)
	if !errors.Is(err, ErrReadOnlyKey) || !strings.Contains(err.Error(), "Read & Write") || strings.Contains(err.Error(), "k\"") {
		t.Errorf("read-only error: %v", err)
	}
}
