package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/bigscreen"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/store"
	"github.com/novapixel1010/outpost-hub/internal/tandoor"
	"github.com/novapixel1010/outpost-hub/internal/weather"
)

// The front page: the newspaper layout of /big-screen. The wall reads
// its words (masthead, supper, countdown, notice, weather) from
// /api/big-screen/front; the photo, calendar and chores come from their
// own endpoints.

const (
	weatherTTL      = 15 * time.Minute
	weatherErrorTTL = 5 * time.Minute
	weatherWait     = 6 * time.Second
	// countdownWindows is how many calendar ranges (calendar.MaxRange
	// each) the auto countdown looks through: about four months.
	countdownWindows = 2
)

// weatherCache keeps Open-Meteo's answer per spot and unit.
type weatherCache struct {
	client weather.Client
	mu     sync.Mutex
	key    string
	at     time.Time
	now    weather.Now
	err    error
}

func newWeatherCache() *weatherCache {
	return &weatherCache{client: weather.FromEnv(&http.Client{Timeout: weather.Timeout})}
}

func (c *weatherCache) get(ctx context.Context, b config.BigScreen) (weather.Now, error) {
	key := fmt.Sprintf("%.4f,%.4f,%s", b.WeatherLat, b.WeatherLon, b.WeatherUnit)
	c.mu.Lock()
	defer c.mu.Unlock()
	ttl := weatherTTL
	if c.err != nil {
		ttl = weatherErrorTTL
	}
	if c.key == key && time.Since(c.at) < ttl {
		return c.now, c.err
	}
	n, err := c.client.Current(ctx, b.WeatherLat, b.WeatherLon, b.WeatherUnit)
	if ctx.Err() == nil {
		c.key, c.at, c.now, c.err = key, time.Now(), n, err
	}
	return n, err
}

// frontSupper is tonight's supper as the wall gets it. Recipes are
// Tandoor's cached recipes for it (ingredients and steps), when it has
// any; the wall opens them from the meal's name.
type frontSupper struct {
	Text     string           `json:"text"`
	Planned  bool             `json:"planned"`
	Override bool             `json:"override"`
	Source   string           `json:"source"` // override, tandoor, weekly or none
	Recipes  []tandoor.Recipe `json:"recipes"`
}

func supperOf(b config.BigScreen, now time.Time) frontSupper {
	sup := b.TonightSupper(now)
	rs := supperRecipes(b, sup)
	if rs == nil {
		rs = []tandoor.Recipe{}
	}
	return frontSupper{Text: sup.Text, Planned: sup.Planned(), Override: sup.Source == config.SupperFromOverride, Source: sup.Source, Recipes: rs}
}

// countdownEvents lists the calendar's events from today on that carry a
// countdown tag (for the auto countdown).
func (s *Server) countdownEvents(ctx context.Context, b config.BigScreen, now time.Time) []config.CountdownEvent {
	cal := s.calendarFor(b)
	from := dayStart(now)
	var out []config.CountdownEvent
	for i := 0; i < countdownWindows && len(out) == 0; i++ {
		to := from.Add(calendarMaxDays * 24 * time.Hour)
		evs, _ := cal.ListEvents(ctx, from, to) // errors: no countdown
		for _, e := range evs {
			if _, tagged := config.CountdownTitle(e.Title); !tagged {
				continue
			}
			day := e.StartDate
			if !e.AllDay || day == "" {
				day = e.Start.In(now.Location()).Format(config.DateLayout)
			}
			out = append(out, config.CountdownEvent{Title: e.Title, Date: day})
		}
		from = to
	}
	return out
}

// calendarMaxDays is calendar.MaxRange in days, less a day of slack.
const calendarMaxDays = 61

// handleBigScreenFront is the front page's words: {"date", "masthead",
// "supper", "countdown", "weather"}.
func (s *Server) handleBigScreenFront(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b, ok := s.wallGet(w, r)
	if !ok {
		return
	}
	now := time.Now()
	res := map[string]any{
		"date":     now.Format(config.DateLayout),
		"masthead": b.Masthead(),
		"supper":   supperOf(b, now),
	}
	var events []config.CountdownEvent
	if b.CountdownMode != config.CountdownPinned || !pinnedLive(b, now) {
		events = s.countdownEvents(r.Context(), b, now)
	}
	if c, ok := b.ResolveCountdown(now, events); ok {
		res["countdown"] = c
	} else {
		res["countdown"] = nil
	}
	wx := map[string]any{"status": "unconfigured"}
	if b.WeatherSet() {
		ctx, cancel := context.WithTimeout(r.Context(), weatherWait)
		n, err := s.big.weather.get(ctx, b)
		cancel()
		if err != nil {
			wx = map[string]any{"status": "error"}
			if s.auth.Authenticated(r) {
				wx["error"] = err.Error()
			}
		} else {
			wx = map[string]any{"status": "ok", "temp": n.Temp, "high": n.High, "low": n.Low, "condition": n.Condition,
				"code": n.Code, "unit": n.Unit, "day": n.Day}
		}
		wx["location"] = b.WeatherLocation
	}
	res["weather"] = wx
	writeJSON(w, http.StatusOK, res)
}

// pinnedLive reports whether the pinned countdown still counts (today
// or later), so the calendar needn't be asked.
func pinnedLive(b config.BigScreen, now time.Time) bool {
	days, ok := config.DaysUntil(now, b.CountdownDate)
	return ok && days >= 0 && b.CountdownTitle != ""
}

// handleWeatherPlaces looks a town up for the Admin panel's weather
// spot: GET ?q=Albany. Admin session only.
func (s *Server) handleWeatherPlaces(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > config.MaxWeatherNameLen {
		writeError(w, http.StatusBadRequest, "Type a town or city to look up.")
		return
	}
	if !s.big.limit.allow("geocode", 300*time.Millisecond) {
		writeError(w, http.StatusTooManyRequests, "Slow down a moment and try again.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), weatherWait)
	defer cancel()
	places, err := s.big.weather.client.Geocode(ctx, q)
	if err != nil {
		writeError(w, http.StatusBadGateway, capitalize(err.Error())+".")
		return
	}
	out := make([]map[string]any, 0, len(places))
	for _, p := range places {
		out = append(out, map[string]any{"label": p.Label(), "lat": p.Lat, "lon": p.Lon})
	}
	writeJSON(w, http.StatusOK, map[string]any{"places": out})
}

// voiceFront handles the webhook's front-page actions: tonight_supper
// (or supper), with "text" ("" clears it). handled is false for any
// other action.
func (s *Server) voiceFront(ctx context.Context, a bigscreen.Action) (res map[string]any, handled bool, err error) {
	action := strings.ToLower(strings.TrimSpace(a.Action))
	if action != "tonight_supper" && action != "supper" {
		return nil, false, nil
	}
	text, err := config.CleanLine("tonight's supper", a.Text, config.MaxSupperLen)
	if err != nil {
		return nil, true, err
	}
	set := func(b *config.BigScreen, now time.Time) {
		if text == "" {
			b.SupperOverrideDate, b.SupperOverrideText = "", ""
			return
		}
		b.SupperOverrideDate, b.SupperOverrideText = now.Format(config.DateLayout), text
	}
	now := time.Now()
	for attempt := 0; ; attempt++ {
		err = s.db.Update(ctx, s.db.Version(), func(c *config.Config) error {
			set(&c.BigScreen, now)
			return c.Validate()
		})
		if !errors.Is(err, store.ErrConflict) || attempt == 2 {
			break
		}
	}
	if err != nil {
		return nil, true, fmt.Errorf("couldn't save that: %w", err)
	}
	ev, _ := s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "front"})
	b := s.db.Get().BigScreen
	res = map[string]any{"ok": true, "event": ev, "displays": s.big.hub.Subscribers(), "supper": supperOf(b, now)}
	return res, true, nil
}

// frontSettings is the front page's part of the Admin settings.
func frontSettings(b config.BigScreen) map[string]any {
	week := map[string]string{}
	for i, d := range config.Weekdays {
		week[d] = b.SupperWeek[i]
	}
	return map[string]any{
		"masthead_title":         b.MastheadTitle,
		"default_masthead_title": config.DefaultMastheadTitle,
		"voice_button_label":     b.VoiceButtonLabel,
		"default_voice_label":    config.DefaultVoiceButtonLabel,
		"supper_week":            week,
		"supper_override_date":   b.SupperOverrideDate,
		"supper_override_text":   b.SupperOverrideText,
		"countdown_mode":         firstNonEmpty(b.CountdownMode, config.CountdownAuto),
		"countdown_title":        b.CountdownTitle,
		"countdown_date":         b.CountdownDate,
		"weather_location":       b.WeatherLocation,
		"weather_lat":            b.WeatherLat,
		"weather_lon":            b.WeatherLon,
		"weather_unit":           firstNonEmpty(b.WeatherUnit, config.WeatherFahrenheit),
		"today":                  time.Now().Format(config.DateLayout),
		"tandoor_url":            b.TandoorURL,
		"tandoor_token_set":      b.TandoorToken != "",
		"tandoor_meal_type":      b.TandoorMealType,
		"default_tandoor_meal":   config.DefaultTandoorMealType,
	}
}

// frontInput is the front page's part of a settings save.
type frontInput struct {
	MastheadTitle      *string            `json:"masthead_title"`
	VoiceButtonLabel   *string            `json:"voice_button_label"`
	SupperWeek         *map[string]string `json:"supper_week"`
	SupperOverrideDate *string            `json:"supper_override_date"`
	SupperOverrideText *string            `json:"supper_override_text"`
	CountdownMode      *string            `json:"countdown_mode"`
	CountdownTitle     *string            `json:"countdown_title"`
	CountdownDate      *string            `json:"countdown_date"`
	WeatherLocation    *string            `json:"weather_location"`
	WeatherLat         *float64           `json:"weather_lat"`
	WeatherLon         *float64           `json:"weather_lon"`
	WeatherUnit        *string            `json:"weather_unit"`
	TandoorURL         *string            `json:"tandoor_url"`
	TandoorToken       *string            `json:"tandoor_token"` // "" removes it
	TandoorMealType    *string            `json:"tandoor_meal_type"`
}

func (in frontInput) apply(b *config.BigScreen) error {
	for _, f := range []struct {
		dst  *string
		src  *string
		what string
		max  int
	}{
		{&b.MastheadTitle, in.MastheadTitle, "the masthead title", config.MaxMastheadLen},
		{&b.VoiceButtonLabel, in.VoiceButtonLabel, "the voice button label", config.MaxVoiceLabelLen},
		{&b.SupperOverrideText, in.SupperOverrideText, "tonight's supper", config.MaxSupperLen},
		{&b.CountdownTitle, in.CountdownTitle, "the countdown title", config.MaxCountdownLen},
		{&b.WeatherLocation, in.WeatherLocation, "the weather location", config.MaxWeatherNameLen},
	} {
		if f.src == nil {
			continue
		}
		v, err := config.CleanLine(f.what, *f.src, f.max)
		if err != nil {
			return err
		}
		*f.dst = v
	}
	for _, f := range []struct {
		dst  *string
		src  *string
		what string
	}{
		{&b.SupperOverrideDate, in.SupperOverrideDate, "the supper override date"},
		{&b.CountdownDate, in.CountdownDate, "the countdown date"},
	} {
		if f.src == nil {
			continue
		}
		v, err := config.CleanDate(f.what, *f.src)
		if err != nil {
			return err
		}
		*f.dst = v
	}
	if in.SupperWeek != nil {
		var w [7]string
		known := map[string]int{}
		for i, d := range config.Weekdays {
			known[d] = i
		}
		for d, meal := range *in.SupperWeek {
			i, ok := known[strings.ToLower(d)]
			if !ok {
				return fmt.Errorf("%q isn't a day of the week (use sun, mon, tue, wed, thu, fri or sat)", d)
			}
			w[i] = meal
		}
		w, err := config.CleanSupperWeek(w)
		if err != nil {
			return err
		}
		b.SupperWeek = w
	}
	if err := in.applyTandoor(b); err != nil {
		return err
	}
	if in.CountdownMode != nil {
		switch m := strings.ToLower(strings.TrimSpace(*in.CountdownMode)); m {
		case "", config.CountdownAuto:
			b.CountdownMode = config.CountdownAuto
		case config.CountdownPinned:
			b.CountdownMode = m
		default:
			return fmt.Errorf("the countdown mode must be %q or %q", config.CountdownAuto, config.CountdownPinned)
		}
	}
	if b.CountdownMode == config.CountdownPinned && (b.CountdownTitle == "" || b.CountdownDate == "") {
		return errors.New("a pinned countdown needs a title and a date")
	}
	if in.WeatherUnit != nil {
		u, err := config.CleanWeatherUnit(*in.WeatherUnit)
		if err != nil {
			return err
		}
		b.WeatherUnit = u
	}
	if in.WeatherLat != nil {
		b.WeatherLat = *in.WeatherLat
	}
	if in.WeatherLon != nil {
		b.WeatherLon = *in.WeatherLon
	}
	if b.WeatherLocation == "" && in.WeatherLocation != nil {
		// Clearing the place clears the spot.
		b.WeatherLat, b.WeatherLon = 0, 0
	}
	return nil
}

// applyTandoor saves Tandoor's address, token and meal type. A change to
// any of them empties the cache, so the next pull starts afresh.
func (in frontInput) applyTandoor(b *config.BigScreen) error {
	before := [3]string{b.TandoorURL, b.TandoorToken, b.TandoorMealType}
	if in.TandoorURL != nil {
		v := strings.TrimSpace(*in.TandoorURL)
		if v != "" {
			base, err := tandoor.NormalizeURL(v)
			if err != nil {
				return err
			}
			if v, err = config.CleanServiceURL("the Tandoor address", base); err != nil {
				return err
			}
			b.TandoorURL = v
		} else {
			b.TandoorURL = ""
		}
	}
	if in.TandoorToken != nil {
		v, err := config.CleanBigScreenSecret("the Tandoor token", *in.TandoorToken)
		if err != nil {
			return err
		}
		b.TandoorToken = v
	}
	if in.TandoorMealType != nil {
		v, err := config.CleanLine("the Tandoor meal type", *in.TandoorMealType, config.MaxTandoorMealTypeLen)
		if err != nil {
			return err
		}
		b.TandoorMealType = v
	}
	if before != [3]string{b.TandoorURL, b.TandoorToken, b.TandoorMealType} {
		b.TandoorCachedDate, b.TandoorCachedSupper, b.TandoorCachedRecipes = "", "", ""
	}
	return nil
}
