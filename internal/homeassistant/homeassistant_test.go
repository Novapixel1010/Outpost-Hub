package homeassistant

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://ha.lan:8123":        "http://ha.lan:8123",
		" https://ha.example/api/ ": "https://ha.example",
		"http://h/sub/api":          "http://h/sub",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "ha.lan", "ftp://ha", "http://u:p@ha", "http://ha?x=1"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSwitchRefusesOtherEntitiesAndServices(t *testing.T) {
	c := Client{HTTP: http.DefaultClient, Base: "http://127.0.0.1:1", Token: "x"}
	if err := c.Switch(context.Background(), TurnOn, "switch.kettle"); err == nil {
		t.Error("switch.* accepted")
	}
	if err := c.Switch(context.Background(), "restart", "light.a"); err == nil {
		t.Error("unknown service accepted")
	}
	if IsLight("light.Kitchen") || IsLight("light.") || !IsLight("light.kitchen_2") {
		t.Error("IsLight")
	}
}

func TestErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/states":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	c := Client{HTTP: srv.Client(), Base: srv.URL, Token: "bad"}
	if _, err := c.Lights(context.Background()); err != ErrUnauthorized {
		t.Errorf("401: %v", err)
	}
	if err := c.Switch(context.Background(), Toggle, "light.a"); err != nil && !strings.Contains(err.Error(), "Home Assistant") {
		t.Errorf("switch: %v", err)
	}
}
