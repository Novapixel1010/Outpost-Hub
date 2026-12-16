// Package homeassistant talks to Home Assistant's REST API
// (<base>/api/..., with a long-lived access token as a Bearer token) for
// the Big Screen's Home Map: it lists the lights and switches one on or
// off. The token never leaves this server.
package homeassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// Timeout bounds one request to Home Assistant.
	Timeout = 5 * time.Second
	// MaxJSON caps /api/states (every entity in the house).
	MaxJSON = 16 << 20
)

// Error kinds, for messages on the wall and in Admin.
var (
	ErrUnauthorized = errors.New("Home Assistant refused the access token (make a long-lived access token on your Home Assistant profile page)")
	ErrNotFound     = errors.New("Home Assistant doesn't know that light (or the address isn't Home Assistant)")
)

// Services that switch a light.
const (
	TurnOn  = "turn_on"
	TurnOff = "turn_off"
	Toggle  = "toggle"
)

var lightID = regexp.MustCompile(`^light\.[a-z0-9_]+$`)

// IsLight reports whether id is a light's entity id ("light.kitchen").
func IsLight(id string) bool { return lightID.MatchString(id) }

// Light is one of Home Assistant's lights.
type Light struct {
	EntityID string `json:"entity_id"`
	Name     string `json:"name"`
	State    string `json:"state"` // "on", "off", "unavailable", ...
}

// On reports whether the light is on.
func (l Light) On() bool { return l.State == "on" }

// NormalizeURL checks Home Assistant's address and returns its base,
// without a trailing slash or /api.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if raw == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter Home Assistant's address, like http://homeassistant.local:8123")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the Home Assistant address can't have a user name, ? query or # fragment")
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// Client talks to one Home Assistant.
type Client struct {
	HTTP  *http.Client
	Base  string // as NormalizeURL returns it
	Token string
}

func (c Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+"/api"+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("Home Assistant didn't answer within %s", Timeout)
		}
		return nil, fmt.Errorf("couldn't reach Home Assistant: %v", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest:
		return nil, ErrNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, fmt.Errorf("Home Assistant answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxJSON+1))
	if err != nil {
		return nil, fmt.Errorf("couldn't read Home Assistant's answer: %v", err)
	}
	if len(b) > MaxJSON {
		return nil, errors.New("Home Assistant's answer was too large")
	}
	return b, nil
}

// Lights lists the light.* entities, by friendly name then entity id.
func (c Client) Lights(ctx context.Context) ([]Light, error) {
	b, err := c.do(ctx, http.MethodGet, "/states", nil)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		EntityID   string `json:"entity_id"`
		State      string `json:"state"`
		Attributes struct {
			FriendlyName string `json:"friendly_name"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, errors.New("Home Assistant's answer wasn't a list of states (is the address right?)")
	}
	out := make([]Light, 0, 16)
	for _, e := range raw {
		if !IsLight(e.EntityID) {
			continue
		}
		name := strings.Join(strings.Fields(e.Attributes.FriendlyName), " ")
		if len([]rune(name)) > 80 {
			name = string([]rune(name)[:80])
		}
		out = append(out, Light{EntityID: e.EntityID, Name: name, State: e.State})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(firstOf(out[i].Name, out[i].EntityID)), strings.ToLower(firstOf(out[j].Name, out[j].EntityID))
		if a != b {
			return a < b
		}
		return out[i].EntityID < out[j].EntityID
	})
	return out, nil
}

// Switch calls light.<service> (TurnOn, TurnOff or Toggle) for one light.
func (c Client) Switch(ctx context.Context, service, entityID string) error {
	if service != TurnOn && service != TurnOff && service != Toggle {
		return fmt.Errorf("unknown light service %q", service)
	}
	if !IsLight(entityID) {
		return fmt.Errorf("%q isn't a light's entity id", entityID)
	}
	_, err := c.do(ctx, http.MethodPost, "/services/light/"+service, map[string]string{"entity_id": entityID})
	return err
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
