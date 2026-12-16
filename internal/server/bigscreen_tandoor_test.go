package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/tandoor"
)

// fakeTandoor answers like Tandoor Recipes with today's meal plan.
type fakeTandoor struct {
	mu        sync.Mutex
	meals     string // JSON entries for today ("%s" is today's date)
	recipeOK  bool
	calls     int
	lastToken string
}

func (f *fakeTandoor) set(meals string, recipeOK bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.meals, f.recipeOK = meals, recipeOK
}

func (f *fakeTandoor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastToken = r.Header.Get("Authorization")
	if f.lastToken != "Bearer tda_good_token" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"Invalid token."}`))
		return
	}
	today := time.Now().Format(config.DateLayout)
	switch r.URL.Path {
	case "/api/meal-plan/":
		_, _ = w.Write([]byte(`{"count":1,"results":[` + strings.ReplaceAll(f.meals, "%s", today) + `]}`))
	case "/api/recipe/7/":
		if !f.recipeOK {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"id":7,"name":"Shepherd's pie","servings":4,"working_time":25,"waiting_time":40,"steps":[
			{"name":"Fry","instruction":"Brown the <b>mince</b>.","order":0,"time":10,"ingredients":[
				{"food":{"name":"lamb mince"},"unit":{"name":"g"},"amount":500,"note":"","order":0},
				{"food":{"name":"onion"},"unit":null,"amount":1,"note":"chopped","order":1}]},
			{"name":"","instruction":"Top with mash and bake.","order":1,"time":40,"ingredients":[
				{"food":{"name":"potato","plural_name":"potatoes"},"unit":{"name":"kg"},"amount":1.5,"order":0}]}]}`))
	default:
		http.NotFound(w, r)
	}
}

type tandoorSupperRes struct {
	Supper struct {
		Text     string           `json:"text"`
		Planned  bool             `json:"planned"`
		Override bool             `json:"override"`
		Source   string           `json:"source"`
		Recipes  []tandoor.Recipe `json:"recipes"`
	} `json:"supper"`
}

func TestTandoorSupper(t *testing.T) {
	fake := &fakeTandoor{}
	fake.set(`{"id":1,"title":"","recipe":{"id":7,"name":"Shepherd's pie"},"from_date":"%sT00:00:00Z","to_date":"%sT00:00:00Z","meal_type":{"id":2,"name":"Dinner"}},
		{"id":2,"title":"Toast","recipe":null,"from_date":"%s","to_date":"%s","meal_type":{"id":1,"name":"Breakfast"}}`, true)
	ts := httptest.NewServer(fake)
	defer ts.Close()
	s, db := newTestServerStore(t)
	wall := onLAN(s)
	today := time.Now().Format(config.DateLayout)
	supper := func() tandoorSupperRes {
		t.Helper()
		rec := send(wall, "GET", "/api/big-screen/front", "", "")
		var f tandoorSupperRes
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &f) != nil {
			t.Fatalf("front: %d %s", rec.Code, rec.Body)
		}
		return f
	}
	pull := func(cookies ...*http.Cookie) *httptest.ResponseRecorder {
		time.Sleep(2100 * time.Millisecond) // one Force Pull per 2 s
		return send(s, "POST", "/api/big-screen/tandoor/pull", "application/json", "{}", cookies...)
	}

	day := config.Weekdays[time.Now().Weekday()]
	putBigScreen(s, `{"enabled":true,"supper_week":{"`+day+`":"Tacos"}}`)
	if rec := send(s, "POST", "/api/big-screen/tandoor/pull", "application/json", "{}"); rec.Code != 401 {
		t.Fatalf("pull without a session: %d", rec.Code)
	}
	if rec := send(s, "POST", "/api/big-screen/tandoor/pull", "application/json", "{}", signedIn()); rec.Code != 400 || !strings.Contains(rec.Body.String(), "address and API token first") {
		t.Fatalf("pull before setup: %d %s", rec.Code, rec.Body)
	}

	// Settings: the token is saved but never shown.
	rec := putBigScreen(s, `{"tandoor_url":"`+ts.URL+`/api/","tandoor_token":"tda_good_token","tandoor_meal_type":"  Supper "}`)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "tda_good_token") || !strings.Contains(rec.Body.String(), `"tandoor_token_set": true`) ||
		!strings.Contains(rec.Body.String(), `"tandoor_url": "`+ts.URL+`"`) || !strings.Contains(rec.Body.String(), `"tandoor_meal_type": "Supper"`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if get := send(s, "GET", "/api/big-screen/settings", "", "", signedIn()); strings.Contains(get.Body.String(), "tda_good_token") {
		t.Fatal("settings GET has the token")
	}
	if rec := putBigScreen(s, `{"tandoor_url":"recipes.local"}`); rec.Code != 400 {
		t.Errorf("bad address: %d", rec.Code)
	}
	// Before a pull: the weekly menu.
	if f := supper(); f.Supper.Text != "Tacos" || f.Supper.Source != "weekly" || len(f.Supper.Recipes) != 0 {
		t.Fatalf("before the pull: %+v", f.Supper)
	}

	// The daily pull caches tonight's supper and its recipe.
	ch, _, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	s.dailyTandoorPull(context.Background())
	if msg := <-ch; !strings.Contains(string(msg), `"target":"front"`) {
		t.Fatalf("broadcast: %s", msg)
	}
	b := db.Get().BigScreen
	if b.TandoorCachedDate != today || b.TandoorCachedSupper != "Shepherd's pie" || !strings.Contains(b.TandoorCachedRecipes, "lamb mince") {
		t.Fatalf("cache: %q %q %q", b.TandoorCachedDate, b.TandoorCachedSupper, b.TandoorCachedRecipes)
	}
	f := supper()
	if f.Supper.Text != "Shepherd's pie" || f.Supper.Source != "tandoor" || !f.Supper.Planned || len(f.Supper.Recipes) != 1 {
		t.Fatalf("from Tandoor: %+v", f.Supper)
	}
	r := f.Supper.Recipes[0]
	if r.Name != "Shepherd's pie" || r.Servings != 4 || len(r.Ingredients) != 3 || r.Ingredients[2].Food != "potatoes" || r.Ingredients[2].Amount != "1½" ||
		len(r.Steps) != 2 || r.Steps[0].Text != "Brown the mince." || r.Steps[1].Minutes != 40 {
		t.Fatalf("recipe: %+v", r)
	}
	// Once a day: the daily pull doesn't ask again.
	calls := fake.calls
	s.dailyTandoorPull(context.Background())
	if fake.calls != calls {
		t.Fatal("pulled twice in a day")
	}
	// The page and the front page never carry the token.
	if strings.Contains(send(wall, "GET", "/big-screen", "", "").Body.String(), "tda_good_token") ||
		strings.Contains(send(wall, "GET", "/api/big-screen/front", "", "").Body.String(), "tda_good_token") {
		t.Fatal("the wall got the token")
	}

	// Tonight's override wins, with the recipe only when it names it.
	putBigScreen(s, `{"supper_override_text":"Takeaway","supper_override_date":"`+today+`"}`)
	if f := supper(); f.Supper.Text != "Takeaway" || f.Supper.Source != "override" || len(f.Supper.Recipes) != 0 {
		t.Fatalf("override: %+v", f.Supper)
	}
	putBigScreen(s, `{"supper_override_text":"shepherd's pie"}`)
	if f := supper(); f.Supper.Source != "override" || len(f.Supper.Recipes) != 1 {
		t.Fatalf("override naming the recipe: %+v", f.Supper)
	}
	putBigScreen(s, `{"supper_override_text":"","supper_override_date":""}`)

	// Force Pull: a freeform meal (no recipe) has no recipes.
	fake.set(`{"id":3,"title":"Leftovers","recipe":null,"from_date":"%s","to_date":"%s","meal_type":{"id":2,"name":"Supper"}}`, true)
	if rec := pull(signedIn()); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"message": "Pulled: Leftovers"`) {
		t.Fatalf("force pull: %d %s", rec.Code, rec.Body)
	}
	if f := supper(); f.Supper.Text != "Leftovers" || f.Supper.Source != "tandoor" || len(f.Supper.Recipes) != 0 {
		t.Fatalf("freeform: %+v", f.Supper)
	}
	// A recipe that won't load: the title stays, with a warning.
	fake.set(`{"id":1,"title":"","recipe":{"id":7,"name":"Shepherd's pie"},"from_date":"%s","to_date":"%s","meal_type":{"id":2,"name":"Dinner"}}`, false)
	if rec := pull(signedIn()); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Pulled: Shepherd's pie") || !strings.Contains(rec.Body.String(), "1 recipe didn't load") {
		t.Fatalf("recipe failure: %d %s", rec.Code, rec.Body)
	}
	if f := supper(); f.Supper.Text != "Shepherd's pie" || len(f.Supper.Recipes) != 0 {
		t.Fatalf("title without recipe: %+v", f.Supper)
	}
	// Nothing planned: say so, and the weekly menu is back.
	fake.set(`{"id":4,"title":"Porridge","recipe":null,"from_date":"2001-01-01","to_date":"2001-01-01","meal_type":{"id":1,"name":"Breakfast"}}`, true)
	if rec := pull(signedIn()); rec.Code != 200 || !strings.Contains(rec.Body.String(), "No meal planned for today in Tandoor.") {
		t.Fatalf("empty day: %d %s", rec.Code, rec.Body)
	}
	if f := supper(); f.Supper.Text != "Tacos" || f.Supper.Source != "weekly" {
		t.Fatalf("empty day falls back: %+v", f.Supper)
	}

	// A bad token: a clear error, and the cache (and the wall) stay as they were.
	putBigScreen(s, `{"tandoor_token":"tda_bad_token"}`)
	if b := db.Get().BigScreen; b.TandoorCachedDate != "" {
		t.Fatalf("a new token keeps the old cache: %q", b.TandoorCachedDate)
	}
	if rec := pull(signedIn()); rec.Code != 502 || !strings.Contains(rec.Body.String(), "401 Unauthorized") {
		t.Fatalf("bad token: %d %s", rec.Code, rec.Body)
	}
	if st := send(s, "GET", "/api/big-screen/settings", "", "", signedIn()).Body.String(); !strings.Contains(st, "401 Unauthorized") {
		t.Errorf("Admin doesn't see the failure: %s", st)
	}
	if f := supper(); f.Supper.Text != "Tacos" {
		t.Fatalf("after a failure: %+v", f.Supper)
	}
	// The daily pull waits after a failure, and doesn't break anything.
	calls = fake.calls
	s.dailyTandoorPull(context.Background())
	if fake.calls != calls {
		t.Error("the daily pull didn't wait after a failure")
	}
	// Tandoor down.
	ts.Close()
	putBigScreen(s, `{"tandoor_token":"tda_good_token"}`)
	if rec := pull(signedIn()); rec.Code != 502 || !strings.Contains(rec.Body.String(), "Couldn't reach Tandoor") {
		t.Fatalf("down: %d %s", rec.Code, rec.Body)
	}
	// Removing the token turns Tandoor off.
	putBigScreen(s, `{"tandoor_token":""}`)
	if b := db.Get().BigScreen; b.TandoorToken != "" || b.TandoorSet() {
		t.Fatal("token not removed")
	}
}
