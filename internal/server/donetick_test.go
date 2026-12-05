package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const dtToken = "dt-SECRET-token-123"

// fakeDonetickAPI answers /eapi/v1/chore for dtToken; status overrides it.
func fakeDonetickAPI(t *testing.T, status *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/eapi/v1/chore" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("secretkey") != dtToken {
			http.Error(w, "unauthorized", 401)
			return
		}
		if code := status.Load(); code != 0 {
			http.Error(w, "nope", int(code))
			return
		}
		w.Write([]byte(`[
		  {"id": 1, "name": "Water plants", "nextDueDate": "2099-12-09T08:00:00Z", "priority": 0, "isActive": true},
		  {"id": 2, "name": "Pay rent <now>", "nextDueDate": "2020-12-01T00:00:00Z", "priority": 1, "isActive": true},
		  {"id": 3, "name": "Take out trash", "nextDueDate": "2099-12-04T19:00:00Z", "priority": 2, "isActive": true},
		  {"id": 4, "name": "Fix the fence", "priority": 3, "isActive": true},
		  {"id": 5, "name": "Retired", "priority": 1, "isActive": false}
		]`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func putAddons(s http.Handler, body string) *httptest.ResponseRecorder {
	return send(s, "PUT", "/api/addons", "application/json", body, signedIn())
}

func TestDonetickSettingsAuthAndValidation(t *testing.T) {
	s, db := newTestServerStore(t)
	body := `{"donetick_enabled":true,"donetick_url":"http://x","donetick_token":"t"}`
	for _, m := range []string{"PUT", "POST"} {
		if rec := send(s, m, "/api/addons", "application/json", body); rec.Code != 401 {
			t.Errorf("anonymous %s: %d", m, rec.Code)
		}
	}
	if a := db.Get().Addons; a.DonetickEnabled || a.DonetickURL != "" || a.DonetickToken != "" {
		t.Fatalf("anonymous request saved %v", a)
	}
	for body, want := range map[string]string{
		`{"donetick_enabled":true}`:                                                           "enter its address and an API token",
		`{"donetick_enabled":true,"donetick_url":"https://d.example"}`:                        "enter its address and an API token",
		`{"donetick_enabled":true,"donetick_token":"t"}`:                                      "enter its address and an API token",
		`{"donetick_url":"ftp://d.example"}`:                                                  "http:// or https://",
		`{"donetick_url":"d.example:2021"}`:                                                   "http:// or https://",
		`{"donetick_url":"https://user:pw@d.example"}`:                                        "API token field",
		`{"donetick_url":"https://d.example/?x=1"}`:                                           "query",
		`{"donetick_token":"a\nb"}`:                                                           "doesn't look like",
		`{"donetick_token":"` + strings.Repeat("a", 600) + `"}`:                               "doesn't look like",
		`{"donetick_enabled":true,"donetick_url":"javascript:alert(1)","donetick_token":"t"}`: "http:// or https://",
	} {
		if rec := putAddons(s, body); rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%.60s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if a := db.Get().Addons; a.DonetickEnabled || a.DonetickURL != "" || a.DonetickToken != "" {
		t.Fatalf("a rejected save changed %v", a)
	}
}

func TestDonetickTasksOnThePage(t *testing.T) {
	var status atomic.Int32
	dt := fakeDonetickAPI(t, &status)
	s, db := newTestServerStore(t)
	var logs bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))

	if strings.Contains(getAnon(s, "/").Body.String(), `class="tasks"`) {
		t.Fatal("tasks shown while off")
	}

	// Save: trailing slash trimmed, Donetick checked straight away.
	rec := putAddons(s, `{"donetick_enabled":true,"donetick_url":" `+dt.URL+`/ ","donetick_token":"`+dtToken+`"}`)
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var res struct {
		URL      string `json:"donetick_url"`
		TokenSet bool   `json:"donetick_token_set"`
		Check    struct {
			OK    bool `json:"ok"`
			Tasks int  `json:"tasks"`
			Shown int  `json:"shown"`
		} `json:"donetick_check"`
	}
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res.URL != dt.URL || !res.TokenSet || !res.Check.OK || res.Check.Tasks != 4 || res.Check.Shown != 3 {
		t.Fatalf("save response: %s", rec.Body)
	}
	if a := db.Get().Addons; !a.DonetickEnabled || a.DonetickURL != dt.URL || a.DonetickToken != dtToken {
		t.Fatalf("saved %v", a)
	}

	// The page: the top 3, in order, right before the first group; the
	// token is nowhere a browser can see.
	page := getAnon(s, "/").Body.String()
	sec := strings.Index(page, `<section class="tasks" aria-labelledby="tasks-heading">`)
	group := strings.Index(page, `<section class="group"`)
	if sec < 0 || group < sec || strings.Contains(page[sec:group], `class="group"`) {
		t.Fatalf("tasks not right before the first group (%d, %d)", sec, group)
	}
	block := page[sec:group]
	if !strings.Contains(block, "Important tasks that need to get done") || !strings.Contains(block, `href="`+dt.URL+`"`) {
		t.Fatal("heading or link missing")
	}
	i1, i2, i3 := strings.Index(block, "Pay rent &lt;now&gt;"), strings.Index(block, "Take out trash"), strings.Index(block, "Fix the fence")
	if i1 < 0 || i2 < i1 || i3 < i2 || strings.Contains(block, "Water plants") || strings.Contains(block, "Retired") {
		t.Fatalf("wrong tasks or order:\n%s", block)
	}
	if !strings.Contains(block, `<li class="task is-overdue"><span class="task-priority p1" title="Priority 1">P1</span>`) ||
		!strings.Contains(block, "Overdue since ") || !strings.Contains(block, ", 2020</time>") {
		t.Fatalf("overdue P1 not marked:\n%s", block)
	}
	for _, where := range []string{page, get(t, s, "/").Body.String(), get(t, s, "/api/addons").Body.String(),
		getAnon(s, "/api/services").Body.String(), get(t, s, "/api/layout").Body.String(), rec.Body.String()} {
		if strings.Contains(where, dtToken) {
			t.Fatal("token sent to a browser")
		}
	}

	// Saving without a token keeps it; "" removes it (and needs the
	// add-on off).
	putAddons(s, `{"donetick_url":"`+dt.URL+`"}`)
	if db.Get().Addons.DonetickToken != dtToken {
		t.Fatal("token lost when left out")
	}
	if rec := putAddons(s, `{"donetick_token":""}`); rec.Code != 400 {
		t.Fatalf("removing the token while on: %d", rec.Code)
	}

	// Donetick fails: the section goes, the page still loads, and the
	// log says why without the token.
	s.donetick.Forget()
	status.Store(503)
	start := time.Now()
	rec = getAnon(s, "/")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `class="tasks"`) || time.Since(start) > 2*time.Second {
		t.Fatalf("failing Donetick: %d, took %v", rec.Code, time.Since(start))
	}
	rec = putAddons(s, `{"donetick_enabled":true}`)
	if !strings.Contains(rec.Body.String(), `"ok": false`) || !strings.Contains(rec.Body.String(), "503") {
		t.Fatalf("save check on failure: %s", rec.Body)
	}
	status.Store(0)
	if rec := putAddons(s, `{"donetick_token":"wrong"}`); !strings.Contains(rec.Body.String(), "refused the API token") {
		t.Fatalf("bad token: %s", rec.Body)
	}
	if strings.Contains(getAnon(s, "/").Body.String(), `class="tasks"`) {
		t.Fatal("tasks shown with a refused token")
	}
	if !strings.Contains(logs.String(), "donetick") || strings.Contains(logs.String(), dtToken) || strings.Contains(logs.String(), "wrong") {
		t.Fatalf("logs: %s", logs.String())
	}

	// Unreachable: no section, and no long wait.
	putAddons(s, `{"donetick_url":"http://127.0.0.1:1","donetick_token":"`+dtToken+`"}`)
	start = time.Now()
	if strings.Contains(getAnon(s, "/").Body.String(), `class="tasks"`) || time.Since(start) > 2*time.Second {
		t.Fatalf("unreachable: took %v", time.Since(start))
	}

	// Off: gone, and the token can be removed.
	putAddons(s, `{"donetick_url":"`+dt.URL+`","donetick_token":"`+dtToken+`"}`)
	putAddons(s, `{"donetick_enabled":false,"donetick_token":""}`)
	if a := db.Get().Addons; a.DonetickEnabled || a.DonetickToken != "" || a.DonetickURL != dt.URL {
		t.Fatalf("off: %v", a)
	}
	if strings.Contains(getAnon(s, "/").Body.String(), `class="tasks"`) {
		t.Fatal("tasks shown while off")
	}
}

func TestDonetickSurvivesBackupRestore(t *testing.T) {
	var status atomic.Int32
	dt := fakeDonetickAPI(t, &status)
	s, db := newTestServerStore(t)
	putAddons(s, `{"donetick_enabled":true,"donetick_url":"`+dt.URL+`","donetick_token":"`+dtToken+`"}`)
	backup := send(s, "GET", "/api/backup", "", "", signedIn())
	putAddons(s, `{"donetick_enabled":false,"donetick_token":""}`)
	if rec := restoreReq(s, "file", bytes.NewReader(backup.Body.Bytes()), nil); rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if a := db.Get().Addons; !a.DonetickEnabled || a.DonetickToken != dtToken {
		t.Fatalf("restored %v", a)
	}
	if !strings.Contains(getAnon(s, "/").Body.String(), "Take out trash") {
		t.Fatal("restored add-on not showing tasks")
	}
}

func TestDueLabel(t *testing.T) {
	loc := time.FixedZone("X", 2*3600)
	now := time.Date(2026, 12, 5, 15, 0, 0, 0, loc) // a Saturday
	for due, want := range map[time.Time]string{
		time.Date(2026, 12, 5, 9, 0, 0, 0, loc):  "Overdue",
		time.Date(2026, 12, 4, 9, 0, 0, 0, loc):  "Overdue since yesterday",
		time.Date(2026, 11, 20, 9, 0, 0, 0, loc): "Overdue since Nov 20",
		time.Date(2026, 12, 5, 18, 0, 0, 0, loc): "Due today",
		time.Date(2026, 12, 6, 8, 0, 0, 0, loc):  "Due tomorrow",
		time.Date(2026, 12, 9, 8, 0, 0, 0, loc):  "Due Wednesday",
		time.Date(2026, 12, 20, 8, 0, 0, 0, loc): "Due Sun, Dec 20",
		time.Date(2027, 1, 20, 8, 0, 0, 0, loc):  "Due Jan 20, 2027",
	} {
		if got := dueLabel(due, now); got != want {
			t.Errorf("%v: %q, want %q", due, got, want)
		}
	}
}
