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

	"golang.org/x/crypto/bcrypt"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

var lastCompletedBy, lastCompleteToken atomic.Value

// Each person's own Donetick token sees some of the circle's chores: Ada's
// sees 11, 13 and 14, Bo's 12, 13 and 14; the household token sees all.
const (
	adaToken = "ada-own-TOKEN-1"
	boToken  = "bo-own-TOKEN-2"
)

var tokenSees = map[string]map[int]bool{
	dtToken:  {11: true, 12: true, 13: true, 14: true},
	adaToken: {11: true, 13: true, 14: true},
	boToken:  {12: true, 13: true, 14: true},
}

// fakeBigScreenDonetick serves chores assigned to users 1 and 2 (and one
// unassigned) and counts completions.
func fakeBigScreenDonetick(t *testing.T, completed *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("secretkey")
		sees, ok := tokenSees[tok]
		if !ok {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/eapi/v1/chore":
			all := map[int]string{
				11: `{"id": 11, "name": "Feed the cat", "nextDueDate": "2020-01-01T08:00:00Z", "assignedTo": 1, "isActive": true}`,
				12: `{"id": 12, "name": "Homework <b>", "nextDueDate": "2099-01-01T08:00:00Z", "assignedTo": 2, "isActive": true}`,
				13: `{"id": 13, "name": "Dishes", "assignees": [{"userId": 1}, {"userId": 2}], "isActive": true}`,
				14: `{"id": 14, "name": "Water plants", "isActive": true}`,
			}
			var parts []string
			for _, id := range []int{11, 12, 13, 14} {
				if sees[id] {
					parts = append(parts, all[id])
				}
			}
			w.Write([]byte("[" + strings.Join(parts, ",") + "]"))
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/eapi/v1/chore/") && strings.HasSuffix(r.URL.Path, "/complete"):
			if strings.HasSuffix(r.URL.Path, "/12/complete") {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"error":"Chore is out of completion window"}`))
				return
			}
			completed.Add(1)
			lastCompletedBy.Store(r.URL.Query().Get("completedBy"))
			lastCompleteToken.Store(tok)
			w.Write([]byte(`{}`))
		case r.Method == "GET" && r.URL.Path == "/eapi/v1/circle/members":
			w.Write([]byte(`{"res":[{"userId":1,"displayName":"Ada L","points":50,"pointsRedeemed":8},{"userId":2,"displayName":"Bo","points":3}]}`))
		case r.Method == "GET" && r.URL.Path == "/api/v1/chores/history":
			now := time.Now().UTC().Format(time.RFC3339)
			w.Write([]byte(`{"res":[{"choreId":20,"choreName":"Make bed","completedBy":1,"performedAt":"` + now + `","status":1},
			  {"choreId":13,"completedBy":2,"performedAt":"` + now + `","status":1}]}`))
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
	onLAN(s).ServeHTTP(rec, req)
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
	page := getAnon(onLAN(s), "/big-screen").Body.String()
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
	if rec := getAnon(onLAN(s), "/big-screen"); rec.Code != 404 {
		t.Fatalf("off: %d", rec.Code)
	}
	for _, p := range []string{"/api/big-screen/tasks", "/api/big-screen/events"} {
		if rec := getAnon(onLAN(s), p); rec.Code != 404 {
			t.Errorf("%s while off: %d", p, rec.Code)
		}
	}
	if rec := putBigScreen(s, `{"enabled":true,"voice_ws_url":"ws://192.168.1.5:6055/ws?x=1","members":[{"name":"<script>x</script>"}]}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	rec := getAnon(onLAN(s), "/big-screen")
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
	if c := getAnon(onLAN(s), "/").Header().Get("Content-Security-Policy"); strings.Contains(c, "connect-src") {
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
		Status  string          `json:"status"`
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Total   int             `json:"total"`
		Tasks   []bigScreenTask `json:"tasks"`
	}
	get := func(path string, cookies ...*http.Cookie) int {
		res.Status, res.Error, res.Message, res.Tasks = "", "", "", nil
		rec := send(onLAN(s), "GET", path, "", "", cookies...)
		json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code
	}
	if get("/api/big-screen/tasks"); res.Status != "unconfigured" {
		t.Fatalf("unconfigured: %+v", res)
	}
	// It falls back to the main Donetick add-on's address and token (the
	// household token: it only reads).
	if rec := putAddons(s, `{"donetick_url":"`+dt.URL+`","donetick_token":"`+dtToken+`"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if get("/api/big-screen/tasks"); res.Status != "ok" || len(res.Tasks) != 4 {
		t.Fatalf("fallback: %+v", res)
	}
	if res.Tasks[0].ID != 11 || !res.Tasks[0].Overdue || res.Tasks[0].Who != "Ada" || res.Tasks[0].WhoID != "ada" || res.Tasks[0].WhoColor != "#112233" {
		t.Fatalf("first task: %+v", res.Tasks[0])
	}
	// Without their own token, a person's list says so rather than
	// borrowing anyone else's.
	if get("/api/big-screen/tasks?member=ada"); res.Status != "no_token" || !strings.Contains(res.Message, "Ada doesn't have a Donetick token") || len(res.Tasks) != 0 {
		t.Fatalf("no token: %+v", res)
	}

	// Each person's own token and PIN.
	if rec := putBigScreen(s, `{"members":[
		{"id":"ada","name":"Ada","donetick_user_id":1,"color":"#112233","donetick_token":"`+adaToken+`","pin":"1234"},
		{"id":"bo","name":"Bo","donetick_user_id":2,"donetick_token":"`+boToken+`","pin":"0007"},
		{"id":"guest","name":"Guest"}]}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	} else if body := rec.Body.String(); strings.Contains(body, adaToken) || strings.Contains(body, "1234") || strings.Contains(body, "$2") ||
		!strings.Contains(body, `"pin_set": true`) || !strings.Contains(body, `"donetick_token_set": true`) {
		t.Fatalf("settings show a secret, or don't say it's set: %s", body)
	}
	b := db.Get().BigScreen
	if b.Members[0].DonetickToken != adaToken || bcrypt.CompareHashAndPassword([]byte(b.Members[0].PinHash), []byte("1234")) != nil || strings.Contains(b.Members[0].PinHash, "1234") {
		t.Fatalf("stored: %v", b.Members[0].PinHash)
	}
	// Saving the roster again without the secrets keeps them.
	if rec := putBigScreen(s, `{"members":[{"id":"ada","name":"Ada","donetick_user_id":1,"color":"#112233"},
		{"id":"bo","name":"Bo","donetick_user_id":2,"donetick_token":"`+boToken+`"},{"id":"guest","name":"Guest"}]}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if b := db.Get().BigScreen; b.Members[0].DonetickToken != adaToken || b.Members[0].PinHash == "" || b.Members[1].PinHash == "" {
		t.Fatal("secrets lost on a save without them")
	}
	// Two people can't share a Donetick account.
	if rec := putBigScreen(s, `{"members":[{"id":"ada","name":"Ada","donetick_user_id":1},{"id":"bo","name":"Bo","donetick_user_id":1},{"id":"guest","name":"Guest"}]}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "same Donetick account") {
		t.Errorf("shared account: %d %s", rec.Code, rec.Body)
	}
	if b := db.Get().BigScreen; b.Members[1].DonetickUserID != 2 {
		t.Fatal("a refused save changed the roster")
	}
	// The roster's account picker: admin only, ids and names, no token.
	if c := send(s, "POST", "/api/big-screen/donetick/members", "application/json", `{}`).Code; c != 401 {
		t.Errorf("anonymous account list: %d", c)
	}
	if rec := send(s, "POST", "/api/big-screen/donetick/members", "application/json", `{}`, signedIn()); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"name": "Ada L"`) || !strings.Contains(rec.Body.String(), `"id": 2`) ||
		strings.Contains(rec.Body.String(), adaToken) || strings.Contains(rec.Body.String(), dtToken) || strings.Contains(rec.Body.String(), "points") {
		t.Errorf("account list: %d %s", rec.Code, rec.Body)
	}
	if rec := send(s, "POST", "/api/big-screen/donetick/members", "application/json", `{"donetick_token":"not-a-real-token"}`, signedIn()); rec.Code != 502 || !strings.Contains(rec.Body.String(), "Plus") {
		t.Errorf("refused token: %d %s", rec.Code, rec.Body)
	}
	if c := send(s, "POST", "/api/big-screen/donetick/members", "text/plain", `{}`, signedIn()).Code; c != 415 {
		t.Errorf("form post: %d", c)
	}
	for _, bad := range []string{`"pin":"12345"`, `"pin":"12a4"`, `"pin":" 12"`} {
		if rec := putBigScreen(s, `{"members":[{"id":"ada","name":"Ada",`+bad+`}]}`); rec.Code != 400 {
			t.Errorf("PIN %s: %d", bad, rec.Code)
		}
	}
	for path, want := range map[string][]int64{
		"/api/big-screen/tasks?member=all": {11, 12, 13, 14},
		"/api/big-screen/tasks?member=ada": {11, 13, 14},
		"/api/big-screen/tasks?member=bo":  {12, 13, 14},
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
	// Who can tick it off follows Donetick's assignment; no one assigned
	// means anyone with a token.
	get("/api/big-screen/tasks")
	for i, want := range [][]string{{"ada"}, {"bo"}, {"ada", "bo"}, {"ada", "bo"}} {
		if got := res.Tasks[i].Members; strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("who can tick off %s: %v, want %v", res.Tasks[i].Name, got, want)
		}
	}
	// Hiding unassigned chores takes them off every list.
	if rec := putBigScreen(s, `{"show_unassigned":false}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	for path, want := range map[string]int{"/api/big-screen/tasks": 3, "/api/big-screen/tasks?member=ada": 2, "/api/big-screen/tasks?member=bo": 2} {
		if get(path); len(res.Tasks) != want {
			t.Errorf("%s with unassigned hidden: %+v", path, res.Tasks)
		}
		for _, tk := range res.Tasks {
			if tk.ID == 14 {
				t.Errorf("%s still lists the unassigned chore", path)
			}
		}
	}
	if rec := putBigScreen(s, `{"show_unassigned":true}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if get("/api/big-screen/tasks?member=guest"); res.Status != "no_token" {
		t.Errorf("guest: %+v", res)
	}
	if code := get("/api/big-screen/tasks?member=nobody"); code != 404 {
		t.Errorf("unknown member: %d", code)
	}

	// Completing: same-origin JSON, the right PIN, a chore on that
	// person's own list; Donetick is told with their own token.
	post := func(body string, h map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/big-screen/tasks/complete", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range h {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		onLAN(s).ServeHTTP(rec, req)
		return rec
	}
	if c := post(`{"member_id":"ada","chore_id":11,"pin":"1234"}`, map[string]string{"Content-Type": "text/plain"}).Code; c != 415 {
		t.Errorf("form post: %d", c)
	}
	if c := post(`{"member_id":"ada","chore_id":11,"pin":"1234"}`, map[string]string{"Origin": "https://evil.example"}).Code; c != 403 {
		t.Errorf("cross-origin: %d", c)
	}
	if c := post(`{"member_id":"ada","chore_id":11,"pin":"1234","extra":1}`, nil).Code; c != 400 {
		t.Errorf("unknown field: %d", c)
	}
	if c := post(`{"member_id":"guest","chore_id":14,"pin":"1234"}`, nil); c.Code != 409 || !strings.Contains(c.Body.String(), "no_token") {
		t.Errorf("no token: %d %s", c.Code, c.Body)
	}
	if c := post(`{"member_id":"nobody","chore_id":11,"pin":"1234"}`, nil).Code; c != 404 {
		t.Errorf("unknown member: %d", c)
	}
	if c := post(`{"member_id":"ada","chore_id":11,"pin":"12"}`, nil).Code; c != 400 {
		t.Errorf("short PIN: %d", c)
	}
	// Three wrong PINs rest the pad for 10 seconds, whatever is typed.
	var refusal struct {
		Code    string `json:"code"`
		Left    int    `json:"attempts_left"`
		RetryIn int    `json:"retry_in"`
	}
	for i, want := range []int{403, 403, 429, 429} {
		rec := post(`{"member_id":"ada","chore_id":11,"pin":"9999"}`, nil)
		refusal = struct {
			Code    string `json:"code"`
			Left    int    `json:"attempts_left"`
			RetryIn int    `json:"retry_in"`
		}{}
		json.Unmarshal(rec.Body.Bytes(), &refusal)
		if rec.Code != want || (i == 0 && (refusal.Code != "wrong_pin" || refusal.Left != 2)) || (i >= 2 && (refusal.Code != "locked" || refusal.RetryIn < 9 || refusal.RetryIn > 10)) {
			t.Fatalf("wrong PIN %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	if c := post(`{"member_id":"ada","chore_id":11,"pin":"1234"}`, nil).Code; c != 429 {
		t.Fatalf("the right PIN while resting: %d", c)
	}
	if c := post(`{"member_id":"bo","chore_id":12,"pin":"1111"}`, nil).Code; c != 403 {
		t.Fatalf("Bo's pad isn't Ada's: %d", c)
	}
	if completed.Load() != 0 {
		t.Fatal("a refused request completed a task")
	}
	s.big.pins.now = func() time.Time { return time.Now().Add(pinLockout + time.Second) }
	// Chore 11 is assigned to Ada in Donetick, so Bo can't tick it off.
	if c := post(`{"member_id":"bo","chore_id":11,"pin":"0007"}`, nil).Code; c != 403 {
		t.Errorf("someone else's chore: %d", c)
	}
	if c := post(`{"member_id":"bo","chore_id":999,"pin":"0007"}`, nil).Code; c != 404 {
		t.Errorf("unknown chore: %d", c)
	}
	ch, _, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	if rec := post(`{"member_id":"ada","chore_id":11,"pin":"1234"}`, nil); rec.Code != 200 || completed.Load() != 1 {
		t.Fatalf("complete: %d %s %d", rec.Code, rec.Body, completed.Load())
	}
	if tok, _ := lastCompleteToken.Load().(string); tok != adaToken {
		t.Fatalf("completed with %q, not Ada's own token", tok)
	}
	if got, _ := lastCompletedBy.Load().(string); got != "" {
		t.Errorf("sent completedBy=%q; the token's own account is credited", got)
	}
	select {
	case msg := <-ch:
		if !strings.Contains(string(msg), `"refresh"`) {
			t.Fatalf("event: %s", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no refresh broadcast")
	}
	if c := post(`{"member_id":"ada","chore_id":13,"pin":"1234"}`, nil).Code; c != 429 {
		t.Errorf("second complete straight away: %d", c)
	}
	time.Sleep(completeGap)
	if c := post(`{"member_id":"bo","chore_id":13,"pin":"0007"}`, nil).Code; c != 200 {
		t.Fatalf("complete for bo: %d", c)
	}
	if tok, _ := lastCompleteToken.Load().(string); tok != boToken {
		t.Errorf("completed with %q, not Bo's own token", tok)
	}
	// Anyone may tick off a chore no one is assigned (14).
	time.Sleep(completeGap)
	if c := post(`{"member_id":"ada","chore_id":14,"pin":"1234"}`, nil).Code; c != 200 {
		t.Errorf("unassigned chore: %d", c)
	}
	// Donetick's own refusal reaches the pad in plain words.
	time.Sleep(completeGap)
	if rec := post(`{"member_id":"bo","chore_id":12,"pin":"0007"}`, nil); rec.Code != 409 || !strings.Contains(rec.Body.String(), "too early") {
		t.Errorf("refused by Donetick: %d %s", rec.Code, rec.Body)
	}

	// The people board: open/due/done counts and spendable points.
	var board struct {
		People []bigScreenPerson `json:"people"`
	}
	rec := send(onLAN(s), "GET", "/api/big-screen/tasks", "", "")
	json.Unmarshal(rec.Body.Bytes(), &board)
	if len(board.People) != 3 {
		t.Fatalf("people: %s", rec.Body)
	}
	ada, bo, guest := board.People[0], board.People[1], board.People[2]
	if ada.Name != "Ada" || ada.Open != 2 || ada.DueToday != 1 || ada.DoneToday != 1 || ada.DoneNames[0] != "Make bed" || ada.Points == nil || *ada.Points != 42 {
		t.Errorf("ada: %+v", ada)
	}
	if bo.Open != 2 || bo.DueToday != 0 || bo.DoneToday != 1 || bo.DoneNames[0] != "Dishes" || *bo.Points != 3 {
		t.Errorf("bo: %+v", bo)
	}
	if guest.Open != 1 || guest.DoneToday != 0 || guest.Points != nil {
		t.Errorf("guest: %+v", guest)
	}
	if strings.Contains(rec.Body.String(), dtToken) {
		t.Fatal("token in the board")
	}

	// Errors: details only for the admin, and the token never shows.
	putBigScreen(s, `{"donetick_url":"`+dt.URL+`","donetick_token":"wrong-token","members":[
		{"id":"ada","name":"Ada","donetick_user_id":1,"donetick_token":"wrong-ada"},{"id":"bo","name":"Bo","donetick_user_id":2,"donetick_token":""}]}`)
	deadline := time.Now().Add(3 * time.Second)
	for get("/api/big-screen/tasks"); res.Status != "error" && time.Now().Before(deadline); get("/api/big-screen/tasks") {
		time.Sleep(50 * time.Millisecond)
	}
	if res.Status != "error" || res.Error != "" {
		t.Fatalf("anonymous error: %+v", res)
	}
	if get("/api/big-screen/tasks", signedIn()); res.Status != "error" || !strings.Contains(res.Error, "Ada's token") || strings.Contains(res.Error, "wrong-") {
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
		onLAN(s).ServeHTTP(rec, req)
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
	onLAN(s).ServeHTTP(rec, req)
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
	talk := func() int { return send(onLAN(s), "POST", "/api/big-screen/voice/talk", "application/json", `{}`).Code }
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
	if c := send(onLAN(s), "POST", "/api/big-screen/voice/talk", "text/plain", `{}`).Code; c != 415 {
		t.Fatalf("form post: %d", c)
	}
}

// onLAN serves requests as if they came from a device on the home network
// (httptest.NewRequest's default address is a public documentation one).
func onLAN(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.168.1.20:52000"
		h.ServeHTTP(w, r)
	})
}

func TestWallFence(t *testing.T) {
	nets := func(s string) config.WallNets {
		n, err := config.ParseWallNets(s)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	cases := []struct {
		nets, peer string
		hdr        map[string]string
		want       bool
	}{
		{"private", "192.168.1.5:1", nil, true},
		{"private", "10.0.0.9:1", nil, true},
		{"private", "[::1]:1", nil, true},
		{"private", "[::ffff:192.168.1.5]:1", nil, true},
		{"private", "203.0.113.9:1", nil, false},
		{"private", "[2001:db8::1]:1", nil, false},
		// Behind Caddy on the same machine: the forwarded client decides.
		{"private", "127.0.0.1:1", map[string]string{"X-Forwarded-For": "192.168.1.30"}, true},
		{"private", "127.0.0.1:1", map[string]string{"X-Forwarded-For": "203.0.113.9"}, false},
		// A made-up LAN entry before the real address doesn't help.
		{"private", "127.0.0.1:1", map[string]string{"X-Forwarded-For": "192.168.1.30, 203.0.113.9"}, false},
		{"private", "127.0.0.1:1", map[string]string{"X-Real-IP": "8.8.8.8"}, false},
		{"private", "127.0.0.1:1", map[string]string{"Forwarded": `for="[2001:db8::7]:443";proto=https`}, false},
		{"private", "127.0.0.1:1", map[string]string{"Forwarded": "for=unknown"}, true},
		{"private", "127.0.0.1:1", map[string]string{"CF-Connecting-IP": "192.168.1.30"}, false},
		{"192.168.1.0/24", "192.168.2.5:1", nil, false},
		{"192.168.1.0/24, 100.64.0.7", "100.64.0.7:1", nil, true},
		{"any", "203.0.113.9:1", map[string]string{"CF-Connecting-IP": "1.2.3.4"}, true},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/big-screen", nil)
		r.RemoteAddr = c.peer
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		if got := wallClientTrusted(r, nets(c.nets)); got != c.want {
			t.Errorf("%s from %s %v: got %v", c.nets, c.peer, c.hdr, got)
		}
	}

	// End to end: the page and its data refuse an outside address, the
	// signed-in admin gets through, and the webhook never does.
	s, _ := newTestServerStore(t)
	putBigScreen(s, `{"enabled":true,"voice_webhook_token":"the-webhook-token-123"}`)
	outside := func(method, path string, cookie bool, hdr map[string]string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		if cookie {
			req.AddCookie(signedIn())
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, p := range []string{"/big-screen", "/api/big-screen/tasks", "/api/big-screen/events"} {
		if c := outside("GET", p, false, nil); c != 403 {
			t.Errorf("%s from outside: %d", p, c)
		}
	}
	if c := outside("GET", "/big-screen", true, nil); c != 200 {
		t.Errorf("admin from outside: %d", c)
	}
	hook := map[string]string{"Authorization": "Bearer the-webhook-token-123"}
	if c := outside("POST", "/api/big-screen/voice/webhook", true, hook); c != 403 {
		t.Errorf("webhook from outside: %d", c)
	}
	putBigScreen(s, `{"wall_nets":"any"}`)
	if c := outside("GET", "/big-screen", false, nil); c != 200 {
		t.Errorf("anywhere: %d", c)
	}
	if c := send(s, "PUT", "/api/big-screen/settings", "application/json", `{"wall_nets":"192.168.1.0/33"}`, signedIn()).Code; c != 400 {
		t.Errorf("bad network saved: %d", c)
	}
	if c := send(s, "PUT", "/api/big-screen/settings", "application/json", `{"newspaper_minutes":999}`, signedIn()).Code; c != 400 {
		t.Errorf("bad minutes saved: %d", c)
	}
}
