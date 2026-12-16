package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var cardRiveAttr = regexp.MustCompile(`data-search="([^"]*)"\s*data-rive="[^"]*" data-rive-loop="([a-z]*)" data-rive-state="([^"]*)"`)

// animated maps the first word of each animated card's search text to
// "loop/state".
func animated(page string) map[string]string {
	out := map[string]string{}
	for _, m := range cardRiveAttr.FindAllStringSubmatch(page, -1) {
		out[strings.Fields(m[1])[0]] = m[2] + "/" + m[3]
	}
	return out
}

func TestRiveLoopPrecedence(t *testing.T) {
	s, db := newTestServerStore(t)
	putSettings(s, `{"enable_rive":true,"rive_theme":"none"}`)
	if rec := cardReq(s, "POST", "/api/cards", `{"title":"Blog","url":"https://blog.example","group":"Media"}`); rec.Code != 201 {
		t.Fatalf("card: %d", rec.Code)
	}
	ed := editorOf(t, s)
	body := fmt.Sprintf(`{"version":%q,"groups":[{"name":"Media","services":["plex.home.arpa","custom/blog"]},{"name":"Services","services":["nas.lan"]}],"hidden":[],
	  "rive":{"plex.home.arpa":{"asset":"movie-watcher.riv","loop":""},
	          "custom/blog":{"asset":"robot2.riv","loop":"always","state":"Main"},
	          "nas.lan":{"asset":"ghost.riv","loop":"hover","enabled":false}}}`, ed.Version)
	if rec := putLayout(s, body, nil); rec.Code != 200 {
		t.Fatalf("layout: %d %s", rec.Code, rec.Body)
	}

	// Default: the mobile-friendly "visible"; the custom card forces
	// always; the NAS card's animation is off.
	got := animated(getAnon(s, "/").Body.String())
	if want := map[string]string{"Plex": "visible/card", "Blog": "always/Main"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("default: %v", got)
	}

	// Theme-level hover: inheriting cards follow.
	if rec := putSettings(s, `{"rive_loop":"hover"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"rive_loop_in_effect": "hover"`) {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
	if got := animated(getAnon(s, "/").Body.String()); got["Plex"] != "hover/card" || got["Blog"] != "always/Main" {
		t.Fatalf("hover: %v", got)
	}

	// Theme-level disabled: only cards that choose their own still play.
	putSettings(s, `{"rive_loop":"disabled"}`)
	if got := animated(getAnon(s, "/").Body.String()); fmt.Sprint(got) != "map[Blog:always/Main]" {
		t.Fatalf("disabled: %v", got)
	}
	if db.Get().RiveLoop != "disabled" {
		t.Fatal("not saved")
	}

	// "" follows the theme's theme.json, else visible.
	putSettings(s, `{"rive_loop":""}`)
	themeJSON := filepath.Join(db.Dir(), "themes", "default", "theme.json")
	orig, _ := os.ReadFile(themeJSON)
	var meta map[string]any
	json.Unmarshal(orig, &meta)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["rive_loop"] = "hover"
	b, _ := json.Marshal(meta)
	os.WriteFile(themeJSON, b, 0o644)
	if got := animated(getAnon(s, "/").Body.String()); got["Plex"] != "hover/card" {
		t.Fatalf("theme.json default: %v", got)
	}
	page := get(t, s, "/").Body.String()
	if !strings.Contains(page, `Theme default (On hover or focus)`) || !strings.Contains(page, `data-theme-loop="hover"`) {
		t.Fatal("admin panel doesn't show the theme's default")
	}

	// Bad values and anonymous writes are refused.
	for _, bad := range []string{`{"rive_loop":"sometimes"}`, `{"rive_loop":"focus"}`, `{"rive_loop":5}`} {
		if rec := putSettings(s, bad); rec.Code != 400 {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	if rec := send(s, "PUT", "/api/settings", "application/json", `{"rive_loop":"always"}`); rec.Code != 401 || db.Get().RiveLoop != "" {
		t.Fatalf("anonymous: %d %q", rec.Code, db.Get().RiveLoop)
	}
	ed = editorOf(t, s)
	for _, bad := range []string{
		`{"custom/blog":{"asset":"robot2.riv","loop":"disabled"}}`,
		`{"custom/blog":{"asset":"robot2.riv","state":"../../x"}}`,
		`{"custom/blog":{"asset":"../robot2.riv"}}`,
		`{"custom/ghost":{"asset":"robot2.riv"}}`,
	} {
		body := fmt.Sprintf(`{"version":%q,"groups":[{"name":"Media","services":["plex.home.arpa","custom/blog"]},{"name":"Services","services":["nas.lan"]}],"hidden":[],"rive":%s}`, ed.Version, bad)
		if rec := putLayout(s, body, nil); rec.Code != 400 {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
}
