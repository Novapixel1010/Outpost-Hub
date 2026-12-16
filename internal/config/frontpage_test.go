package config

import (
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

	if meal, over := b.TonightSupper(wed); meal != "Tacos" || over {
		t.Fatalf("weekly: %q %v", meal, over)
	}
	b.SupperOverrideDate, b.SupperOverrideText = "2026-12-16", "Pizza night"
	if meal, over := b.TonightSupper(wed); meal != "Pizza night" || !over {
		t.Fatalf("override: %q %v", meal, over)
	}
	// An override for another day falls back to the weekly plan.
	if meal, over := b.TonightSupper(day("2026-12-23")); meal != "Tacos" || over {
		t.Fatalf("stale override: %q %v", meal, over)
	}
	// An empty override text doesn't hide the plan.
	b.SupperOverrideText = ""
	if meal, _ := b.TonightSupper(wed); meal != "Tacos" {
		t.Fatalf("blank override: %q", meal)
	}
	// Nothing planned.
	if meal, _ := b.TonightSupper(day("2026-12-17")); meal != "" {
		t.Fatalf("thursday: %q", meal)
	}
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
	ok.NoticeText = "Line one\nLine two"
	ok.WeatherLat, ok.WeatherLon = 40.7, -74
	if err := ok.validateFront(); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(*BigScreen){
		"mode":   func(b *BigScreen) { b.CountdownMode = "soon" },
		"date":   func(b *BigScreen) { b.CountdownDate = "12/25" },
		"unit":   func(b *BigScreen) { b.WeatherUnit = "kelvin" },
		"lat":    func(b *BigScreen) { b.WeatherLat = 91 },
		"long":   func(b *BigScreen) { b.NoticeText = strings.Repeat("x", MaxNoticeLen+1) },
		"ctl":    func(b *BigScreen) { b.MastheadTitle = "A\tB" },
		"supper": func(b *BigScreen) { b.SupperWeek[2] = " padded " },
	} {
		b := DefaultBigScreen()
		f(&b)
		if err := b.validateFront(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if c, _ := CleanNotice(" a \r\n\n\n\n b "); c != "a\n\nb" {
		t.Errorf("notice clean: %q", c)
	}
}
