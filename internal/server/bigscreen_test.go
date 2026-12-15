package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/auth"
)

// fakeBigScreenDonetick serves chores assigned to users 1 and 2 (and one
// unassigned) and counts completions.
func fakeBigScreenDonetick(t *testing.T, completed *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("secretkey") != dtToken {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/eapi/v1/chore":
			w.Write([]byte(`[
			  {"id": 11, "name": "Feed the cat", "nextDueDate": "2020-01-01T08:00:00Z", "assignedTo": 1, "isActive": true},
			  {"id": 12, "name": "Homework <b>", "nextDueDate": "2099-01-01T08:00:00Z", "assignedTo": 2, "isActive": true},
			  {"id": 13, "name": "Dishes", "assignees": [{"userId": 1}, {"userId": 2}], "isActive": true},
			  {"id": 14, "name": "Water plants", "isActive": true}
			]`))
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/eapi/v1/chore/") && strings.HasSuffix(r.URL.Path, "/complete"):
			completed.Add(1)
			w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func putBigScreen(s http.Handler, body string) *httptest.ResponseRecorder {
	return send(s, "PUT", "/api/big-screen/settings", "application/json", body, signedIn())
}

func TestBigScreenSettingsAuthAndMasking(t *testing.T) {
	s, db := newTestServerStore(t)
	// Anonymous and forged sessions can neither read nor change anything.
	for _, c := range []*http.Cookie{nil, {Name: auth.CookieName, Value: "forged"}} {
		var cs []*http.Cookie
		if c != nil {
			cs = append(cs, c)
		}
		if rec := send(s, "GET", "/api/big-screen/settings", "", "", cs...); rec.Code != 401 {
			t.Errorf("anonymous GET: %d", rec.Code)
		}
		if rec := send(s, "PUT", "/api/big-screen/settings", "application/json", `{"enabled":true}`, cs...); rec.Code != 401 {
			t.Errorf("anonymous PUT: %d", rec.Code)
		}
	}
	if db.Get().BigScreen.Enabled {
		t.Fatal("anonymous save went through")
	}
	// Cross-site writes are refused even when signed in.
	req := httptest.NewRequest("PUT", "/api/big-screen/settings", strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(signedIn())
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("cross-site: %d", rec.Code)
	}

	rec = putBigScreen(s, `{"enabled":true,"title":" Our House ","donetick_url":"http://127.0.0.1:1/","donetick_token":"dt-secret-1",
	  "voice_ws_url":"ws://127.0.0.1:6055","ai_endpoint_url":"http://127.0.0.1:1/talk","beaconcal_token":"bc-secret-2","immich_token":"im-secret-3",
	  "members":[{"name":"Ada","donetick_user_id":1,"color":"#FF8800"},{"name":"Bo","donetick_user_id":2}],"generate_webhook_token":true,"map_mode":"tiles",
	  "map_config_json":"{\"url\":\"/x\"}","show_photos":false}`)
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var res map[string]any
	json.Unmarshal(rec.Body.Bytes(), &res)
	tok, _ := res["new_webhook_token"].(string)
	b := db.Get().BigScreen
	if !strings.HasPrefix(tok, "obs_") || b.VoiceWebhookToken != tok || b.Title != "Our House" || b.DonetickURL != "http://127.0.0.1:1" ||
		len(b.Members) != 2 || b.Members[0].ID != "ada" || b.Members[0].Color != "#ff8800" || b.ShowPhotos || !b.ShowMap || b.MapMode != "tiles" {
		t.Fatalf("saved %v %+v", b, b.Members)
	}
	// The secrets never come back, only whether they're set.
	get := send(s, "GET", "/api/big-screen/settings", "", "", signedIn()).Body.String()
	for _, secret := range []string{"dt-secret-1", "bc-secret-2", "im-secret-3", tok} {
		if strings.Contains(get, secret) {
			t.Fatalf("settings leak %q: %s", secret, get)
		}
	}
	if !strings.Contains(get, `"donetick_token_set": true`) || !strings.Contains(get, `"voice_webhook_token_set": true`) || !strings.Contains(get, `"uses_main_donetick": false`) {
		t.Fatalf("masked flags: %s", get)
	}
	// Leaving a token out keeps it; "" removes it.
	if rec := putBigScreen(s, `{"title":"Home"}`); rec.Code != 200 || db.Get().BigScreen.DonetickToken != "dt-secret-1" {
		t.Fatalf("keep: %d %s", rec.Code, rec.Body)
	}
	if rec := putBigScreen(s, `{"immich_token":""}`); rec.Code != 200 || db.Get().BigScreen.ImmichToken != "" {
		t.Fatalf("remove: %d", rec.Code)
	}
	// Nor is any of it on the public page.
	page := getAnon(s, "/big-screen").Body.String()
	for _, secret := range []string{"dt-secret-1", "bc-secret-2", tok, "127.0.0.1:1/talk"} {
		if strings.Contains(page, secret) {
			t.Fatalf("page leaks %q", secret)
		}
	}

	for body, want := range map[string]string{
		`{"donetick_url":"javascript:alert(1)"}`:                            "http:// or https://",
		`{"voice_ws_url":"http://x"}`:                                       "ws://",
		`{"ai_endpoint_url":"ftp://x"}`:                                     "http://",
		`{"voice_webhook_token":"short"}`:                                   "at least 16",
		`{"voice_webhook_token":"a b c d e f g h i j k"}`:                   "spaces",
		`{"generate_webhook_token":true,"voice_webhook_token":"x"}`:         "not both",
		`{"members":[{"name":"A"},{"name":"a"}]}`:                           "twice",
		`{"members":[{"name":"A","color":"red"}]}`:                          "colour",
		`{"map_mode":"globe"}`:                                              "map mode",
		`{"map_config_json":"[1]"}`:                                         "JSON object",
		`{"secret":"x"}`:                                                    "unknown field",
		`{"title":"` + strings.Repeat("x", 200) + `"}`:                      "longer than",
		`{"donetick_token":"` + strings.Repeat("x", 600) + `"}`:             "longer than",
		`{"members":[{"name":"A","donetick_user_id":-1}]}`:                  "negative",
		`{"immich_url":"https://user:pw@immich.lan"}`:                       "token field",
		`{"beaconcal_url":"https://b.lan/?key=1"}`:                          "query",
		`{"enabled":true,"voice_ws_url":"ws://x/#frag"}`:                    "fragment",
		`{"members":[{"name":"\u0007"}]}`:                                   "control",
		`{"members":[` + strings.Repeat(`{"name":"x"},`, 12) + `{}]}`:       "at most 12",
		`{"members":[{"name":"` + strings.Repeat("n", 41) + `"}]}`:          "longer than 40",
		`{"show_map":"yes"}`:                                                "invalid request",
		`{"members":[{"name":"Ok","donetick_user_id":1}],"title":"\u0000"}`: "control",
	} {
		before := db.Get().BigScreen
		if rec := putBigScreen(s, body); rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%.60s: %d %s", body, rec.Code, rec.Body)
		}
		if !db.Get().BigScreen.Equal(before) {
			t.Errorf("%.60s: a rejected save changed the settings", body)
		}
	}
}

func TestBigScreenPage(t *testing.T) {
	s, _ := newTestServerStore(t)
	// Off by default: a 404 page, and the live endpoints are off too.
	if rec := getAnon(s, "/big-screen"); rec.Code != 404 {
		t.Fatalf("off: %d", rec.Code)
	}
	for _, p := range []string{"/api/big-screen/tasks", "/api/big-screen/events"} {
		if rec := getAnon(s, p); rec.Code != 404 {
			t.Errorf("%s while off: %d", p, rec.Code)
		}
	}
	if rec := putBigScreen(s, `{"enabled":true,"voice_ws_url":"ws://192.168.1.5:6055/ws?x=1","members":[{"name":"<script>x</script>"}]}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	rec := getAnon(s, "/big-screen")
	if rec.Code != 200 {
		t.Fatalf("on: %d", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, "<script>x</script>") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatal("member name not escaped")
	}
	if c := rec.Header().Get("Content-Security-Policy"); !strings.Contains(c, "connect-src 'self' ws://192.168.1.5:6055") || strings.Contains(c, "?x") {
		t.Fatalf("csp: %s", c)
	}
	// The main dashboard's CSP is unchanged.
	if c := getAnon(s, "/").Header().Get("Content-Security-Policy"); strings.Contains(c, "connect-src") {
		t.Fatalf("main csp changed: %s", c)
	}
	for raw, want := range map[string]string{
		"ws://h:1/x":             "ws://h:1",
		"wss://[::1]:6055":       "wss://[::1]:6055",
		"ws://h;script-src *":    "",
		"http://h":               "",
		"ws://h 'unsafe-inline'": "",
	} {
		if got := wsOrigin(raw); got != want {
			t.Errorf("wsOrigin(%q) = %q", raw, got)
		}
	}
}

func TestBigScreenTasks(t *testing.T) {
	s, db := newTestServerStore(t)
	var completed atomic.Int64
	dt := fakeBigScreenDonetick(t, &completed)
	putBigScreen(s, `{"enabled":true,"members":[{"name":"Ada","donetick_user_id":1,"color":"#112233"},{"name":"Bo","donetick_user_id":2},{"name":"Guest"}]}`)

	// Without any Donetick: "unconfigured", not an error.
	var res struct {
		Status string          `json:"status"`
		Error  string          `json:"error"`
		Total  int             `json:"total"`
		Tasks  []bigScreenTask `json:"tasks"`
	}
	get := func(path string, cookies ...*http.Cookie) int {
		res.Status, res.Error, res.Tasks = "", "", nil
		rec := send(s, "GET", path, "", "", cookies...)
		json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code
	}
	if get("/api/big-screen/tasks"); res.Status != "unconfigured" {
		t.Fatalf("unconfigured: %+v", res)
	}
	// It falls back to the main Donetick add-on's settings.
	if rec := putAddons(s, `{"donetick_url":"`+dt.URL+`","donetick_token":"`+dtToken+`"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if get("/api/big-screen/tasks"); res.Status != "ok" || len(res.Tasks) != 4 {
		t.Fatalf("fallback: %+v", res)
	}
	if res.Tasks[0].ID != 11 || !res.Tasks[0].Overdue || res.Tasks[0].Who != "Ada" || res.Tasks[0].WhoColor != "#112233" {
		t.Fatalf("first task: %+v", res.Tasks[0])
	}
	for path, want := range map[string][]int64{
		"/api/big-screen/tasks?member=all":   {11, 12, 13, 14},
		"/api/big-screen/tasks?member=ada":   {11, 13},
		"/api/big-screen/tasks?member=bo":    {12, 13},
		"/api/big-screen/tasks?member=guest": {14},
	} {
		if get(path); res.Status != "ok" || len(res.Tasks) != len(want) {
			t.Errorf("%s: %+v", path, res)
			continue
		}
		for i, id := range want {
			if res.Tasks[i].ID != id {
				t.Errorf("%s: task %d is %d", path, i, res.Tasks[i].ID)
			}
		}
	}
	if code := get("/api/big-screen/tasks?member=nobody"); code != 404 {
		t.Errorf("unknown member: %d", code)
	}

	// Completing: same-origin JSON only, known ids only.
	post := func(path, ctype string, h map[string]string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		for k, v := range h {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := post("/api/big-screen/tasks/11/complete", "text/plain", nil); c != 415 {
		t.Errorf("form post: %d", c)
	}
	if c := post("/api/big-screen/tasks/11/complete", "application/json", map[string]string{"Origin": "https://evil.example"}); c != 403 {
		t.Errorf("cross-origin: %d", c)
	}
	if c := post("/api/big-screen/tasks/999/complete", "application/json", nil); c != 404 {
		t.Errorf("unknown task: %d", c)
	}
	if c := post("/api/big-screen/tasks/abc/complete", "application/json", nil); c != 400 {
		t.Errorf("bad id: %d", c)
	}
	if completed.Load() != 0 {
		t.Fatal("a refused request completed a task")
	}
	ch, _, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	if c := post("/api/big-screen/tasks/11/complete", "application/json", nil); c != 200 || completed.Load() != 1 {
		t.Fatalf("complete: %d %d", c, completed.Load())
	}
	select {
	case msg := <-ch:
		if !strings.Contains(string(msg), `"refresh"`) {
			t.Fatalf("event: %s", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no refresh broadcast")
	}
	if c := post("/api/big-screen/tasks/12/complete", "application/json", nil); c != 429 {
		t.Errorf("second complete straight away: %d", c)
	}

	// Errors: details only for the admin, and the token never shows.
	putBigScreen(s, `{"donetick_url":"`+dt.URL+`","donetick_token":"wrong-token"}`)
	deadline := time.Now().Add(3 * time.Second)
	for get("/api/big-screen/tasks"); res.Status != "error" && time.Now().Before(deadline); get("/api/big-screen/tasks") {
		time.Sleep(50 * time.Millisecond)
	}
	if res.Status != "error" || res.Error != "" {
		t.Fatalf("anonymous error: %+v", res)
	}
	if get("/api/big-screen/tasks", signedIn()); res.Status != "error" || res.Error == "" || strings.Contains(res.Error, "wrong-token") {
		t.Fatalf("admin error: %+v", res)
	}
	_ = db
}

func TestVoiceWebhook(t *testing.T) {
	s, db := newTestServerStore(t)
	hook := func(token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/big-screen/voice/webhook", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	timer := `{"action":"start_timer","seconds":300,"label":"Pasta"}`
	if rec := hook("anything-long-enough", timer); rec.Code != 404 {
		t.Fatalf("while off: %d", rec.Code)
	}
	putBigScreen(s, `{"enabled":true}`)
	if rec := hook("anything-long-enough", timer); rec.Code != 403 {
		t.Fatalf("without a token set: %d", rec.Code)
	}
	putBigScreen(s, `{"voice_webhook_token":"the-webhook-token-123"}`)
	for _, tok := range []string{"", "wrong-token-wrong-token", "the-webhook-token-12", "the-webhook-token-1234"} {
		if rec := hook(tok, timer); rec.Code != 401 {
			t.Errorf("token %q: %d", tok, rec.Code)
		}
	}
	// A session cookie isn't a webhook token.
	req := httptest.NewRequest("POST", "/api/big-screen/voice/webhook", strings.NewReader(timer))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(signedIn())
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 401 || len(s.big.hub.Timers()) != 0 {
		t.Fatalf("cookie: %d", rec.Code)
	}

	ch, snap, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	if len(snap) != 2 {
		t.Fatalf("snapshot: %d", len(snap))
	}
	if rec := hook("the-webhook-token-123", timer); rec.Code != 200 || len(s.big.hub.Timers()) != 1 {
		t.Fatalf("timer: %d %s", rec.Code, rec.Body)
	}
	if msg := <-ch; !strings.Contains(string(msg), `"Pasta"`) {
		t.Fatalf("broadcast: %s", msg)
	}
	for body, want := range map[string]int{
		`{"action":"announce","text":"Dinner is ready"}`: 200,
		`{"action":"refresh","target":"page"}`:           200,
		`{"action":"voice_state","state":"listening"}`:   200,
		`{"action":"cancel_timer","label":"pasta"}`:      200,
		`{"action":"launch_rockets"}`:                    400,
		`{"action":"start_timer","seconds":0}`:           400,
		`{"action":"announce","text":""}`:                400,
		`{"action":"announce","text":"x","extra":1}`:     400,
		`not json`: 400,
		`{"action":"announce","text":"` + strings.Repeat("x", 5000) + `"}`: 400,
	} {
		if rec := hook("the-webhook-token-123", body); rec.Code != want {
			t.Errorf("%.50s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(s.big.hub.Timers()) != 0 {
		t.Fatal("cancel by label didn't")
	}
	_ = db
}

func TestBigScreenEventStream(t *testing.T) {
	s, _ := newTestServerStore(t)
	putBigScreen(s, `{"enabled":true,"voice_webhook_token":"the-webhook-token-123"}`)
	srv := httptest.NewServer(s)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/big-screen/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if l := sc.Text(); strings.HasPrefix(l, "data: ") {
				lines <- strings.TrimPrefix(l, "data: ")
			}
		}
		close(lines)
	}()
	next := func() string {
		select {
		case l := <-lines:
			return l
		case <-time.After(3 * time.Second):
			t.Fatal("no event")
			return ""
		}
	}
	if l := next(); !strings.Contains(l, `"type":"timers"`) || !strings.Contains(l, `"timers":[]`) {
		t.Fatalf("snapshot timers: %s", l)
	}
	if l := next(); !strings.Contains(l, `"voice_state"`) || !strings.Contains(l, `"idle"`) {
		t.Fatalf("snapshot state: %s", l)
	}
	hr, _ := http.NewRequest("POST", srv.URL+"/api/big-screen/voice/webhook", strings.NewReader(`{"action":"announce","text":"Hi <b>all</b>","seconds":5}`))
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Authorization", "Bearer the-webhook-token-123")
	hresp, err := http.DefaultClient.Do(hr)
	if err != nil || hresp.StatusCode != 200 {
		t.Fatalf("webhook: %v %v", err, hresp)
	}
	hresp.Body.Close()
	var ev struct{ Type, Text string }
	if l := next(); json.Unmarshal([]byte(l), &ev) != nil || ev.Type != "announce" || ev.Text != "Hi <b>all</b>" {
		t.Fatalf("announce: %s", l)
	}
	// Shutting down ends the stream.
	s.Shutdown()
	select {
	case _, ok := <-lines:
		for ok {
			_, ok = <-lines
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stream didn't end on shutdown")
	}
}

func TestVoiceTalk(t *testing.T) {
	s, _ := newTestServerStore(t)
	var asked atomic.Int32
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if r.Method == "POST" && body["action"] == "talk" {
			asked.Add(1)
		}
	}))
	defer ai.Close()
	talk := func() int { return send(s, "POST", "/api/big-screen/voice/talk", "application/json", `{}`).Code }
	putBigScreen(s, `{"enabled":true}`)
	if c := talk(); c != 404 {
		t.Fatalf("without an endpoint: %d", c)
	}
	putBigScreen(s, `{"ai_endpoint_url":"`+ai.URL+`/talk"}`)
	if c := talk(); c != 200 || asked.Load() != 1 {
		t.Fatalf("talk: %d %d", c, asked.Load())
	}
	if c := talk(); c != 429 || asked.Load() != 1 {
		t.Fatalf("talk again straight away: %d", c)
	}
	if c := send(s, "POST", "/api/big-screen/voice/talk", "text/plain", `{}`).Code; c != 415 {
		t.Fatalf("form post: %d", c)
	}
}
