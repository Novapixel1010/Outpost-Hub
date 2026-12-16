package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func day(s string) time.Time {
	t, err := time.ParseInLocation(DateLayout, s, time.UTC)
	if err != nil {
		panic(err)
	}
	return t.Add(15 * time.Hour) // the afternoon
}

func TestTonightSupper(t *testing.T) {
	b := DefaultBigScreen()
	b.SupperWeek[time.Wednesday] = "Tacos"
	wed := day("2026-12-16") // a Wednesday

	check := func(name string, got Supper, text, source string, recipes ...int) {
		t.Helper()
		if got.Text != text || got.Source != source || fmt.Sprint(got.Recipes) != fmt.Sprint(recipes) {
			t.Fatalf("%s: %+v, want %q from %s with %v", name, got, text, source, recipes)
		}
	}
	check("weekly", b.TonightSupper(wed), "Tacos", SupperFromWeekly)
	b.SupperOverrideDate, b.SupperOverrideText = "2026-12-16", "Pizza night"
	check("override", b.TonightSupper(wed), "Pizza night", SupperFromOverride)
	// An override for another day falls back to the weekly plan.
	check("stale override", b.TonightSupper(day("2026-12-23")), "Tacos", SupperFromWeekly)
	// An empty override text doesn't hide the plan.
	b.SupperOverrideText = ""
	check("blank override", b.TonightSupper(wed), "Tacos", SupperFromWeekly)
	// Nothing planned.
	if s := b.TonightSupper(day("2026-12-17")); s.Text != NoSupperText || s.Planned() {
		t.Fatalf("thursday: %+v", s)
	}

	// Tandoor's supper for today comes before the weekly menu...
	b.TandoorURL, b.TandoorCachedDate, b.TandoorCachedSupper = "https://recipes.example", "2026-12-16", "Shepherd's pie & Salad"
	b.TandoorCachedRecipes = `[{"recipe_id":7,"name":"Shepherd's pie"},{"recipe_id":8,"name":"Salad"}]`
	check("tandoor", b.TonightSupper(wed), "Shepherd's pie & Salad", SupperFromTandoor, 0, 1)
	// ...but not on another day, or without the address.
	check("tandoor, stale", b.TonightSupper(day("2026-12-23")), "Tacos", SupperFromWeekly)
	nb := b
	nb.TandoorURL = ""
	check("tandoor, off", nb.TonightSupper(wed), "Tacos", SupperFromWeekly)
	// A day Tandoor had nothing for: the weekly menu.
	nb = b
	nb.TandoorCachedSupper, nb.TandoorCachedRecipes = "", "[]"
	check("tandoor, empty", nb.TonightSupper(wed), "Tacos", SupperFromWeekly)
	// The override wins; its recipes only when it names Tandoor's.
	b.SupperOverrideText = "Takeaway"
	check("override over tandoor", b.TonightSupper(wed), "Takeaway", SupperFromOverride)
	b.SupperOverrideText = "salad"
	check("override naming a recipe", b.TonightSupper(wed), "salad", SupperFromOverride, 1)
	b.SupperOverrideText = "shepherd's pie & salad"
	check("override naming the supper", b.TonightSupper(wed), "shepherd's pie & salad", SupperFromOverride, 0, 1)
	// A freeform Tandoor supper (no recipes).
	b.SupperOverrideText, b.TandoorCachedSupper, b.TandoorCachedRecipes = "", "Leftovers", "[]"
	check("tandoor note", b.TonightSupper(wed), "Leftovers", SupperFromTandoor)
}

func TestSupperWeekJSON(t *testing.T) {
	var w [7]string
	w[0], w[5] = "Roast", "Fish & chips"
	s := SupperWeekJSON(w)
	back, err := ParseSupperWeek(s)
	if err != nil || back != w {
		t.Fatalf("round trip %q: %v %v", s, back, err)
	}
	if SupperWeekJSON([7]string{}) != "" {
		t.Fatal("an empty week should store as empty")
	}
	if _, err := ParseSupperWeek("{nope"); err == nil {
		t.Fatal("bad JSON accepted")
	}
}

func TestCountdownTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Beach trip #countdown":  "Beach trip",
		"#Milestone Grandma 90!": "Grandma 90!",
		"Party #countdown!":      "Party",
	} {
		if got, ok := CountdownTitle(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	if _, ok := CountdownTitle("Dentist #count"); ok {
		t.Error("a partial tag matched")
	}
}

func TestResolveCountdown(t *testing.T) {
	today := day("2026-12-16")
	events := []CountdownEvent{
		{Title: "Dentist", Date: "2026-12-18"},
		{Title: "Ski week #countdown", Date: "2027-02-01"},
		{Title: "Christmas #milestone", Date: "2026-12-25"},
		{Title: "Old #countdown", Date: "2026-12-01"},
	}
	b := DefaultBigScreen()

	// Auto: the nearest tagged future event.
	c, ok := b.ResolveCountdown(today, events)
	if !ok || c.Title != "Christmas" || c.Days != 9 || c.Source != "calendar" {
		t.Fatalf("auto: %+v %v", c, ok)
	}
	// Pinned beats the calendar.
	b.CountdownMode, b.CountdownTitle, b.CountdownDate = CountdownPinned, "Recital", "2026-12-30"
	c, ok = b.ResolveCountdown(today, events)
	if !ok || c.Title != "Recital" || c.Days != 14 || c.Source != CountdownPinned {
		t.Fatalf("pinned: %+v %v", c, ok)
	}
	// Pinned today is day 0.
	b.CountdownDate = "2026-12-16"
	if c, _ = b.ResolveCountdown(today, events); c.Days != 0 || c.Title != "Recital" {
		t.Fatalf("today: %+v", c)
	}
	// A pinned date that has passed falls back to auto.
	b.CountdownDate = "2026-12-10"
	if c, _ = b.ResolveCountdown(today, events); c.Title != "Christmas" {
		t.Fatalf("passed: %+v", c)
	}
	// Nothing at all.
	if _, ok = DefaultBigScreen().ResolveCountdown(today, nil); ok {
		t.Fatal("found a countdown in nothing")
	}
}

func TestDaysUntilDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata")
	}
	today := time.Date(2027, 3, 13, 22, 0, 0, 0, ny) // DST starts the 14th
	if d, ok := DaysUntil(today, "2027-03-20"); !ok || d != 7 {
		t.Fatalf("got %d %v", d, ok)
	}
}

func TestValidateFront(t *testing.T) {
	ok := DefaultBigScreen()
	ok.WeatherLat, ok.WeatherLon = 40.7, -74
	if err := ok.validateFront(); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(*BigScreen){
		"mode":   func(b *BigScreen) { b.CountdownMode = "soon" },
		"date":   func(b *BigScreen) { b.CountdownDate = "12/25" },
		"unit":   func(b *BigScreen) { b.WeatherUnit = "kelvin" },
		"lat":    func(b *BigScreen) { b.WeatherLat = 91 },
		"long":   func(b *BigScreen) { b.MastheadTitle = strings.Repeat("x", MaxMastheadLen+1) },
		"ctl":    func(b *BigScreen) { b.MastheadTitle = "A\tB" },
		"supper": func(b *BigScreen) { b.SupperWeek[2] = " padded " },
	} {
		b := DefaultBigScreen()
		f(&b)
		if err := b.validateFront(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateTandoor(t *testing.T) {
	ok := DefaultBigScreen()
	if ok.TandoorMealType != DefaultTandoorMealType {
		t.Fatalf("default meal type %q", ok.TandoorMealType)
	}
	ok.TandoorURL, ok.TandoorToken, ok.TandoorCachedDate, ok.TandoorCachedSupper = "https://recipes.example.com", "tda_abc", "2026-12-16", "Pie"
	ok.TandoorCachedRecipes = `[{"name":"Pie"}]`
	if err := ok.validate(); err != nil {
		t.Fatal(err)
	}
	if s := ok.String(); strings.Contains(s, "tda_abc") || !strings.Contains(s, "tandoor_token:set") {
		t.Errorf("String: %s", s)
	}
	for name, f := range map[string]func(*BigScreen){
		"url":     func(b *BigScreen) { b.TandoorURL = "ftp://x" },
		"token":   func(b *BigScreen) { b.TandoorToken = " padded " },
		"type":    func(b *BigScreen) { b.TandoorMealType = strings.Repeat("x", MaxTandoorMealTypeLen+1) },
		"date":    func(b *BigScreen) { b.TandoorCachedDate = "16/12" },
		"supper":  func(b *BigScreen) { b.TandoorCachedSupper = "a\nb" },
		"recipes": func(b *BigScreen) { b.TandoorCachedRecipes = `{"name":"Pie"}` },
		"big":     func(b *BigScreen) { b.TandoorCachedRecipes = `["` + strings.Repeat("x", MaxTandoorRecipesLen) + `"]` },
	} {
		b := ok
		f(&b)
		if err := b.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
