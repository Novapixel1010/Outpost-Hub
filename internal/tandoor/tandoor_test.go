package tandoor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fake answers like Tandoor: the meal plan (paged or a plain array) and
// recipes; recipe 404 is missing.
func fake(t *testing.T, plain bool) (*httptest.Server, *[]string) {
	t.Helper()
	var asked []string
	meals := `[
	 {"id":1,"title":"","recipe":{"id":7,"name":"Shepherd's pie"},"recipe_name":"Shepherd's pie","note":"","from_date":"2026-12-16T00:00:00+01:00","to_date":"2026-12-16T00:00:00+01:00","meal_type":{"id":2,"name":"Dinner"},"meal_type_name":"Dinner"},
	 {"id":2,"title":"Green salad","recipe":null,"note":"","from_date":"2026-12-16","to_date":"2026-12-16","meal_type":{"id":2,"name":"dinner"}},
	 {"id":3,"title":"","recipe":{"id":404,"name":"Lost pudding"},"note":"","from_date":"2026-12-15","to_date":"2026-12-17","meal_type":{"id":2,"name":"Dinner"}},
	 {"id":4,"title":"Porridge","recipe":null,"note":"","from_date":"2026-12-16","to_date":"2026-12-16","meal_type":{"id":1,"name":"Breakfast"}},
	 {"id":5,"title":"Tomorrow's tacos","recipe":null,"note":"","from_date":"2026-12-17","to_date":"2026-12-17","meal_type":{"id":2,"name":"Dinner"}}
	]`
	recipe := `{"id":7,"name":"Shepherd's pie","servings":4,"servings_text":"","working_time":25,"waiting_time":"40",
	 "steps":[
	  {"name":"Bake","instruction":"Top with **mash** and bake for 40 min.","order":2,"time":40,"ingredients":[
	    {"food":{"name":"potato","plural_name":"potatoes"},"unit":{"name":"kg"},"amount":"1.5","note":"floury","order":0},
	    {"food":{"name":"butter"},"unit":{"name":"tbsp"},"amount":2,"order":1}]},
	  {"name":"","instruction":"# Fry\nBrown {{ ingredients[1] }} with the {{ ingredients[0].food }}.\n\n\n- stir often","order":1,"time":10,"ingredients":[
	    {"food":null,"unit":null,"amount":0,"note":"For the filling","is_header":true,"order":0},
	    {"food":{"name":"onion"},"unit":null,"amount":1,"note":"","order":1},
	    {"food":{"name":"lamb mince"},"unit":{"name":"g"},"amount":500,"order":2},
	    {"food":{"name":"salt"},"unit":null,"amount":0,"no_amount":true,"order":3},
	    {"food":{"name":"onion"},"unit":null,"amount":1,"note":"","order":4},
	    {"food":null,"unit":null,"amount":0,"original_text":"a splash of stock","order":5}]},
	  {"name":"","instruction":"","order":3,"ingredients":[]}
	 ]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		if r.Header.Get("Authorization") != "Bearer good-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/sub/api/meal-plan/":
			if plain {
				w.Write([]byte(meals))
			} else {
				w.Write([]byte(`{"count":5,"next":null,"previous":null,"results":` + meals + `}`))
			}
		case "/sub/api/recipe/7/":
			w.Write([]byte(recipe))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &asked
}

func day() time.Time { return time.Date(2026, 12, 16, 9, 0, 0, 0, time.Local) }

func TestSupper(t *testing.T) {
	for _, plain := range []bool{false, true} {
		srv, asked := fake(t, plain)
		base, err := NormalizeURL(srv.URL + "/sub/api/")
		if err != nil || base != srv.URL+"/sub" {
			t.Fatalf("normalize: %q %v", base, err)
		}
		c := Client{HTTP: srv.Client(), Base: base, Token: "good-token"}
		meals, err := c.MealsOn(context.Background(), day())
		if err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, m := range meals {
			titles = append(titles, m.Title+"/"+m.MealType)
		}
		if got := strings.Join(titles, ","); got != "Shepherd's pie/Dinner,Green salad/dinner,Lost pudding/Dinner,Porridge/Breakfast" {
			t.Fatalf("plain=%v meals on the day: %s", plain, got)
		}
		if !strings.Contains((*asked)[0], "from_date=2026-12-16") || !strings.Contains((*asked)[0], "to_date=2026-12-23") {
			t.Errorf("query: %s", (*asked)[0])
		}

		s, err := c.Supper(context.Background(), day(), "Supper")
		if err != nil {
			t.Fatal(err)
		}
		if s.Title != "Shepherd's pie & Green salad & Lost pudding" || s.Meals != 3 || len(s.Recipes) != 1 || s.Missing != 1 {
			t.Fatalf("supper: %+v", s)
		}
		var se *StatusError
		if !errors.As(s.FirstErr, &se) || se.Code != 404 {
			t.Errorf("missing recipe's error: %v", s.FirstErr)
		}
		r := s.Recipes[0]
		if r.Name != "Shepherd's pie" || r.Servings != 4 || r.WorkingTime != 25 || r.WaitingTime != 40 {
			t.Fatalf("recipe: %+v", r)
		}
		var ings []string
		for _, in := range r.Ingredients {
			l := strings.Join(strings.Fields(in.Amount+" "+in.Unit+" "+in.Food), " ")
			if in.Note != "" {
				l += " (" + in.Note + ")"
			}
			if in.Header {
				l = "## " + l
			}
			ings = append(ings, l)
		}
		want := "## For the filling|1 onion|500 g lamb mince|salt|a splash of stock|1½ kg potatoes (floury)|2 tbsp butter"
		if got := strings.Join(ings, "|"); got != want {
			t.Errorf("ingredients:\n got %s\nwant %s", got, want)
		}
		if len(r.Steps) != 2 || r.Steps[0].Text != "Fry\nBrown 1 onion with the For the filling.\n\n• stir often" || r.Steps[0].Minutes != 10 ||
			r.Steps[1].Name != "Bake" || r.Steps[1].Text != "Top with mash and bake for 40 min." {
			t.Errorf("steps: %#v", r.Steps)
		}

		// Breakfast only; an unknown meal type falls back to the whole day.
		if s, _ := c.Supper(context.Background(), day(), "breakfast"); s.Title != "Porridge" || len(s.Recipes) != 0 {
			t.Errorf("breakfast: %+v", s)
		}
		if s, _ := c.Supper(context.Background(), day(), "Elevenses"); s.Meals != 4 {
			t.Errorf("fallback to the day: %+v", s)
		}
		// Nothing planned.
		if s, err := c.Supper(context.Background(), day().AddDate(0, 0, 3), "Dinner"); err != nil || s.Title != "" {
			t.Errorf("empty day: %+v %v", s, err)
		}
		// A bad token.
		bad := c
		bad.Token = "nope"
		if _, err := bad.Supper(context.Background(), day(), "Dinner"); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("bad token: %v", err)
		}
	}
}

func TestUnreachableAndBadAnswers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html>not tandoor</html>`))
	}))
	c := Client{HTTP: srv.Client(), Base: srv.URL, Token: "t"}
	if _, err := c.MealsOn(context.Background(), day()); err == nil || !strings.Contains(err.Error(), "isn't what was expected") {
		t.Errorf("html: %v", err)
	}
	srv.Close()
	if _, err := c.MealsOn(context.Background(), day()); err == nil || !strings.Contains(err.Error(), "couldn't reach Tandoor") {
		t.Errorf("down: %v", err)
	}
}

func TestAmountAndURL(t *testing.T) {
	for f, want := range map[float64]string{0: "", 0.5: "½", 1.25: "1¼", 2: "2", 0.3: "0.3", 1.0 / 3: "⅓", 2.756: "2.76", 250: "250"} {
		if got := Amount(f); got != want {
			t.Errorf("Amount(%v) = %q, want %q", f, got, want)
		}
	}
	for _, bad := range []string{"", "ftp://x", "https://u:p@x", "https://x/?a=1", "recipes.local"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if u, _ := NormalizeURL(" https://recipes.example.com/ "); u != "https://recipes.example.com" {
		t.Errorf("normalize: %q", u)
	}
}
