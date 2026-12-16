package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The Big Screen's front page: the newspaper-style layout of /big-screen.
const (
	DefaultMastheadTitle    = "THE DAILY DASHBOARD"
	DefaultVoiceButtonLabel = "Talk to AI"
	NoSupperText            = "No supper planned yet"
	DefaultTandoorMealType  = "Dinner"

	// Where tonight's supper came from.
	SupperFromOverride = "override"
	SupperFromTandoor  = "tandoor"
	SupperFromWeekly   = "weekly"
	SupperFromNone     = "none"

	MaxTandoorMealTypeLen = 40
	MaxTandoorSupperLen   = 300
	MaxTandoorRecipesLen  = 512 << 10

	CountdownAuto   = "auto"
	CountdownPinned = "pinned"

	WeatherFahrenheit = "fahrenheit"
	WeatherCelsius    = "celsius"

	MaxMastheadLen    = 60
	MaxVoiceLabelLen  = 30
	MaxSupperLen      = 120
	MaxCountdownLen   = 80
	MaxWeatherNameLen = 100

	// DateLayout is the YYYY-MM-DD form the front page stores dates in.
	DateLayout = "2006-01-02"
)

// Weekdays names SupperWeek's days, Sunday first (time.Weekday order).
var Weekdays = [7]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// CleanLine trims a one-line text field and checks its length; spaces
// inside are collapsed.
func CleanLine(what, s string, max int) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	switch {
	case utf8.RuneCountInString(s) > max:
		return "", fmt.Errorf("%s is longer than %d characters", what, max)
	case strings.ContainsFunc(s, unicode.IsControl):
		return "", fmt.Errorf("%s contains control characters", what)
	}
	return s, nil
}

// CleanDate checks a YYYY-MM-DD date; "" is allowed (no date).
func CleanDate(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if _, err := time.Parse(DateLayout, s); err != nil {
		return "", fmt.Errorf("%s must be a date like 2026-12-25", what)
	}
	return s, nil
}

// CleanSupperWeek checks each day's meal.
func CleanSupperWeek(w [7]string) ([7]string, error) {
	for i, m := range w {
		c, err := CleanLine("supper for "+Weekdays[i], m, MaxSupperLen)
		if err != nil {
			return w, err
		}
		w[i] = c
	}
	return w, nil
}

// SupperWeekJSON is the week as stored: {"sun": "...", ...}, days with
// no meal left out.
func SupperWeekJSON(w [7]string) string {
	m := map[string]string{}
	for i, v := range w {
		if v != "" {
			m[Weekdays[i]] = v
		}
	}
	if len(m) == 0 {
		return ""
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// ParseSupperWeek reads SupperWeekJSON's form; unknown days are ignored
// and "" is an empty week.
func ParseSupperWeek(s string) ([7]string, error) {
	var w [7]string
	if strings.TrimSpace(s) == "" {
		return w, nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return w, errors.New("the weekly supper plan isn't valid JSON")
	}
	for i, d := range Weekdays {
		w[i] = m[d]
	}
	return w, nil
}

// CleanWeatherUnit maps "", "f", "c" and the full words to a unit.
func CleanWeatherUnit(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "f", WeatherFahrenheit:
		return WeatherFahrenheit, nil
	case "c", WeatherCelsius:
		return WeatherCelsius, nil
	}
	return "", errors.New(`the weather unit must be "fahrenheit" or "celsius"`)
}

// WeatherSet reports whether a weather spot is configured.
func (b BigScreen) WeatherSet() bool { return b.WeatherLat != 0 || b.WeatherLon != 0 }

// Masthead is the front page's title, or the default.
func (b BigScreen) Masthead() string {
	if b.MastheadTitle == "" {
		return DefaultMastheadTitle
	}
	return b.MastheadTitle
}

// VoiceLabel is the voice button's label, or the default.
func (b BigScreen) VoiceLabel() string {
	if b.VoiceButtonLabel == "" {
		return DefaultVoiceButtonLabel
	}
	return b.VoiceButtonLabel
}

// Supper is tonight's supper and where it came from.
type Supper struct {
	Text   string // NoSupperText when nothing is planned
	Source string // SupperFromOverride, SupperFromTandoor, SupperFromWeekly or SupperFromNone
	// Recipes lists which of Tandoor's cached recipes go with it (indexes
	// into TandoorCachedRecipes); none for a meal without a recipe.
	Recipes []int
}

// Planned reports whether a supper is planned.
func (s Supper) Planned() bool { return s.Source != SupperFromNone }

// TandoorSet reports whether Tandoor is set up.
func (b BigScreen) TandoorSet() bool { return b.TandoorURL != "" && b.TandoorToken != "" }

// TandoorToday reports whether Tandoor's cache is today's and names a
// supper.
func (b BigScreen) TandoorToday(today time.Time) bool {
	return b.TandoorURL != "" && b.TandoorCachedDate == today.Format(DateLayout) && b.TandoorCachedSupper != ""
}

// TonightSupper resolves tonight's supper, first match wins:
//  1. tonight's override (its date is today), with Tandoor's recipes
//     only when it names Tandoor's supper or one of its recipes;
//  2. Tandoor's supper pulled for today, with its recipes;
//  3. the weekly menu's meal for today's weekday;
//  4. NoSupperText.
func (b BigScreen) TonightSupper(today time.Time) Supper {
	var names []string // the cached recipes' names
	if b.TandoorToday(today) && b.TandoorCachedRecipes != "" {
		var rs []struct {
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(b.TandoorCachedRecipes), &rs) == nil {
			for _, r := range rs {
				names = append(names, r.Name)
			}
		}
	}
	all := func() []int {
		var out []int
		for i := range names {
			out = append(out, i)
		}
		return out
	}
	if b.SupperOverrideText != "" && b.SupperOverrideDate == today.Format(DateLayout) {
		s := Supper{Text: b.SupperOverrideText, Source: SupperFromOverride}
		if strings.EqualFold(b.SupperOverrideText, b.TandoorCachedSupper) && b.TandoorToday(today) {
			s.Recipes = all()
		} else {
			for i, n := range names {
				if strings.EqualFold(strings.TrimSpace(n), b.SupperOverrideText) {
					s.Recipes = append(s.Recipes, i)
				}
			}
		}
		return s
	}
	if b.TandoorToday(today) {
		return Supper{Text: b.TandoorCachedSupper, Source: SupperFromTandoor, Recipes: all()}
	}
	if m := b.SupperWeek[today.Weekday()]; m != "" {
		return Supper{Text: m, Source: SupperFromWeekly}
	}
	return Supper{Text: NoSupperText, Source: SupperFromNone}
}

// DaysUntil counts whole calendar days from today to date (YYYY-MM-DD),
// in today's location. ok is false for a bad date.
func DaysUntil(today time.Time, date string) (days int, ok bool) {
	d, err := time.ParseInLocation(DateLayout, date, today.Location())
	if err != nil {
		return 0, false
	}
	y, m, dd := today.Date()
	t := time.Date(y, m, dd, 0, 0, 0, 0, today.Location())
	// Round: a DST change makes some days 23 or 25 hours long.
	return int(math.Round(d.Sub(t).Hours() / 24)), true
}

// Countdown is what the front page counts down to.
type Countdown struct {
	Title string `json:"title"`
	Date  string `json:"date"` // YYYY-MM-DD
	Days  int    `json:"days"`
	// Source is "pinned" (Admin) or "calendar" (a tagged event).
	Source string `json:"source"`
}

// CountdownEvent is a calendar event the auto countdown may pick.
type CountdownEvent struct {
	Title string
	Date  string // YYYY-MM-DD, its first day
}

// countdownTags mark an event for the auto countdown.
var countdownTags = []string{"#countdown", "#milestone"}

// CountdownTitle reports whether an event title carries a countdown tag
// (#countdown or #milestone, any case) and returns the title without it.
func CountdownTitle(title string) (clean string, tagged bool) {
	words := strings.Fields(title)
	kept := words[:0:0]
	for _, w := range words {
		lw := strings.ToLower(strings.TrimRight(w, ".,;:!?"))
		hit := false
		for _, t := range countdownTags {
			if lw == t {
				hit = true
			}
		}
		if hit {
			tagged = true
			continue
		}
		kept = append(kept, w)
	}
	return strings.Join(kept, " "), tagged
}

// ResolveCountdown picks the front page's countdown. A pinned countdown
// whose date is today or later wins; otherwise (auto mode, or a pinned
// date that has passed) the nearest tagged event from today on is used.
// ok is false when there's nothing to count down to.
func (b BigScreen) ResolveCountdown(today time.Time, events []CountdownEvent) (Countdown, bool) {
	if b.CountdownMode == CountdownPinned && b.CountdownTitle != "" {
		if days, ok := DaysUntil(today, b.CountdownDate); ok && days >= 0 {
			return Countdown{Title: b.CountdownTitle, Date: b.CountdownDate, Days: days, Source: CountdownPinned}, true
		}
	}
	var best []Countdown
	for _, e := range events {
		title, tagged := CountdownTitle(e.Title)
		if !tagged || title == "" {
			continue
		}
		days, ok := DaysUntil(today, e.Date)
		if !ok || days < 0 {
			continue
		}
		best = append(best, Countdown{Title: title, Date: e.Date, Days: days, Source: "calendar"})
	}
	if len(best) == 0 {
		return Countdown{}, false
	}
	sort.SliceStable(best, func(i, j int) bool { return best[i].Days < best[j].Days })
	return best[0], true
}

// validateFront checks the front page's stored settings.
func (b BigScreen) validateFront() error {
	for _, f := range []struct {
		what, v string
		max     int
	}{
		{"the masthead title", b.MastheadTitle, MaxMastheadLen},
		{"the voice button label", b.VoiceButtonLabel, MaxVoiceLabelLen},
		{"tonight's supper", b.SupperOverrideText, MaxSupperLen},
		{"the countdown title", b.CountdownTitle, MaxCountdownLen},
		{"the weather location", b.WeatherLocation, MaxWeatherNameLen},
	} {
		if c, err := CleanLine(f.what, f.v, f.max); err != nil {
			return err
		} else if c != f.v {
			return fmt.Errorf("%s isn't in its clean form", f.what)
		}
	}
	if w, err := CleanSupperWeek(b.SupperWeek); err != nil {
		return err
	} else if w != b.SupperWeek {
		return errors.New("the weekly supper plan isn't in its clean form")
	}
	for _, d := range []struct{ what, v string }{
		{"the supper override date", b.SupperOverrideDate},
		{"the countdown date", b.CountdownDate},
	} {
		if c, err := CleanDate(d.what, d.v); err != nil {
			return err
		} else if c != d.v {
			return fmt.Errorf("%s has spaces around it", d.what)
		}
	}
	if b.CountdownMode != "" && b.CountdownMode != CountdownAuto && b.CountdownMode != CountdownPinned {
		return fmt.Errorf("the countdown mode must be %q or %q", CountdownAuto, CountdownPinned)
	}
	if b.WeatherUnit != "" && b.WeatherUnit != WeatherFahrenheit && b.WeatherUnit != WeatherCelsius {
		return fmt.Errorf("the weather unit must be %q or %q", WeatherFahrenheit, WeatherCelsius)
	}
	if c, err := CleanLine("the Tandoor meal type", b.TandoorMealType, MaxTandoorMealTypeLen); err != nil {
		return err
	} else if c != b.TandoorMealType {
		return errors.New("the Tandoor meal type isn't in its clean form")
	}
	if c, err := CleanDate("the Tandoor pull date", b.TandoorCachedDate); err != nil {
		return err
	} else if c != b.TandoorCachedDate {
		return errors.New("the Tandoor pull date has spaces around it")
	}
	if utf8.RuneCountInString(b.TandoorCachedSupper) > MaxTandoorSupperLen || strings.ContainsFunc(b.TandoorCachedSupper, unicode.IsControl) {
		return errors.New("Tandoor's cached supper is too long or has control characters")
	}
	if r := b.TandoorCachedRecipes; r != "" {
		var list []json.RawMessage
		if len(r) > MaxTandoorRecipesLen || json.Unmarshal([]byte(r), &list) != nil {
			return errors.New("Tandoor's cached recipes aren't a JSON list (or are too big)")
		}
	}
	if math.IsNaN(b.WeatherLat) || b.WeatherLat < -90 || b.WeatherLat > 90 {
		return errors.New("the weather latitude must be between -90 and 90")
	}
	if math.IsNaN(b.WeatherLon) || b.WeatherLon < -180 || b.WeatherLon > 180 {
		return errors.New("the weather longitude must be between -180 and 180")
	}
	return nil
}
