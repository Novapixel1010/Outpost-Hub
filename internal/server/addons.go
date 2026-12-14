package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/addons"
	"github.com/novapixel1010/outpost-hub/internal/beaconcal"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/donetick"
	"github.com/novapixel1010/outpost-hub/internal/linkding"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// weatherDeadline bounds how long a page load waits for the weather.
const weatherDeadline = 250 * time.Millisecond

// headerAddons is what the header's add-on area shows. It's empty, and
// the area isn't rendered at all, when every add-on is off.
type headerAddons struct {
	Clock       bool
	ClockFormat string
	// Calendar makes the clock a button that opens the month calendar
	// (calendar sync is on and set up).
	Calendar bool
	// Weather is set only when a WeatherProvider is configured and
	// answered in time.
	Weather *addons.WeatherStatus
}

// Any reports whether the header shows any add-on.
func (h headerAddons) Any() bool { return h.Clock || h.Weather != nil }

// SetWeather plugs in a weather provider (none by default).
func (s *Server) SetWeather(p addons.WeatherProvider) { s.weather = p }

func (s *Server) headerAddons(ctx context.Context, cfg config.Config) headerAddons {
	h := headerAddons{Clock: cfg.Addons.ClockEnabled, ClockFormat: firstNonEmpty(cfg.Addons.ClockFormat, config.ClockAuto), Calendar: calendarOn(cfg.Addons)}
	if s.weather != nil {
		ctx, cancel := context.WithTimeout(ctx, weatherDeadline)
		defer cancel()
		if w, err := s.weather.Weather(ctx); err == nil {
			h.Weather = &w
		} else {
			s.log.Debug("weather unavailable", "err", err)
		}
	}
	return h
}

// maxDonetickToken bounds the API token's length.
const maxDonetickToken = 512

// donetickWait is how long a page load waits for Donetick's first answer
// (later loads use the cached one, refreshed in the background).
const donetickWait = 800 * time.Millisecond

var errDonetickIncomplete = errors.New("To turn Donetick on, enter its address and an API token.")

// taskSection is the "Important tasks" list above the first group.
type taskSection struct {
	Link  string // Donetick's address, for "Open Donetick"
	Items []taskItem
}

type taskItem struct {
	Name     string
	Priority int
	DueISO   string // for <time datetime>; "" without a due date
	DueLabel string // "Overdue", "Due today", "Due Mon, Dec 7"…
	Overdue  bool
}

// taskSection returns the top Donetick tasks, or nil when the add-on is
// off, not set up, failing or has nothing to do. It never waits long.
func (s *Server) taskSection(ctx context.Context, cfg config.Config) *taskSection {
	a := cfg.Addons
	if !a.DonetickEnabled || a.DonetickURL == "" || a.DonetickToken == "" {
		return nil
	}
	tasks, _, ok := s.donetick.Top(ctx, a.DonetickURL, a.DonetickToken, donetickWait)
	if !ok || len(tasks) == 0 {
		return nil
	}
	now := time.Now()
	sec := &taskSection{Link: a.DonetickURL}
	for _, t := range tasks {
		it := taskItem{Name: t.Name, Priority: t.Priority}
		if !t.Due.IsZero() {
			due := t.Due.In(now.Location())
			it.DueISO = due.Format(time.RFC3339)
			it.Overdue = due.Before(now)
			it.DueLabel = dueLabel(due, now)
		}
		sec.Items = append(sec.Items, it)
	}
	return sec
}

// dueLabel describes a due date relative to now, by calendar day.
func dueLabel(due, now time.Time) string {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	dy, dm, dd := due.Date()
	days := int(time.Date(dy, dm, dd, 0, 0, 0, 0, now.Location()).Sub(today).Hours() / 24)
	switch {
	case due.Before(now) && days < 0:
		if days == -1 {
			return "Overdue since yesterday"
		}
		if dy != y {
			return "Overdue since " + due.Format("Jan 2, 2006")
		}
		return "Overdue since " + due.Format("Jan 2")
	case due.Before(now):
		return "Overdue"
	case days == 0:
		return "Due today"
	case days == 1:
		return "Due tomorrow"
	case days < 7:
		return "Due " + due.Format("Monday")
	case dy == y:
		return "Due " + due.Format("Mon, Jan 2")
	}
	return "Due " + due.Format("Jan 2, 2006")
}

// addonsResponse is the Add-ons tab's data.
func (s *Server) addonsResponse(cfg config.Config) map[string]any {
	return map[string]any{
		"catalog":       addons.Catalog,
		"clock_enabled": cfg.Addons.ClockEnabled,
		"clock_format":  firstNonEmpty(cfg.Addons.ClockFormat, config.ClockAuto),
		"clock_formats": config.ClockFormats,
		// The token itself never leaves the server: only whether it's set.
		"donetick_enabled":   cfg.Addons.DonetickEnabled,
		"donetick_url":       cfg.Addons.DonetickURL,
		"donetick_token_set": cfg.Addons.DonetickToken != "",
		// Likewise the BeaconCal key.
		"calendar_sync_enabled": cfg.Addons.CalendarSyncEnabled,
		"calendar_url":          cfg.Addons.CalendarURL,
		"calendar_api_key_set":  cfg.Addons.CalendarAPIKey != "",
		// And the Linkding token.
		"linkding_enabled":   cfg.Addons.LinkdingEnabled,
		"linkding_url":       cfg.Addons.LinkdingURL,
		"linkding_name":      firstNonEmpty(cfg.Addons.LinkdingName, config.DefaultLinkdingName),
		"linkding_token_set": cfg.Addons.LinkdingToken != "",
	}
}

// handleGetAddons returns the add-on settings for the Admin panel.
func (s *Server) handleGetAddons(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.addonsResponse(s.db.Get()))
}

// handleSaveAddons saves add-on settings (PUT or POST, JSON): any of
// clock_enabled (bool), clock_format ("auto", "12h" or "24h"),
// donetick_enabled (bool), donetick_url (http or https) and
// donetick_token (a new token; "" removes it, leaving it out keeps it),
// calendar_sync_enabled (bool), calendar_url (BeaconCal's http or https
// address) and calendar_api_key (as donetick_token), linkding_enabled,
// linkding_url, linkding_name ("" for the default) and linkding_token
// (as donetick_token).
func (s *Server) handleSaveAddons(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var body struct {
		ClockEnabled    *bool   `json:"clock_enabled"`
		ClockFormat     *string `json:"clock_format"`
		DonetickEnabled *bool   `json:"donetick_enabled"`
		DonetickURL     *string `json:"donetick_url"`
		DonetickToken   *string `json:"donetick_token"`
		CalendarSync    *bool   `json:"calendar_sync_enabled"`
		CalendarURL     *string `json:"calendar_url"`
		CalendarAPIKey  *string `json:"calendar_api_key"`
		LinkdingEnabled *bool   `json:"linkding_enabled"`
		LinkdingURL     *string `json:"linkding_url"`
		LinkdingName    *string `json:"linkding_name"`
		LinkdingToken   *string `json:"linkding_token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if body.ClockEnabled == nil && body.ClockFormat == nil && body.DonetickEnabled == nil && body.DonetickURL == nil && body.DonetickToken == nil &&
		body.CalendarSync == nil && body.CalendarURL == nil && body.CalendarAPIKey == nil &&
		body.LinkdingEnabled == nil && body.LinkdingURL == nil && body.LinkdingName == nil && body.LinkdingToken == nil {
		writeError(w, http.StatusBadRequest, "Nothing to save.")
		return
	}
	if body.ClockFormat != nil && !config.ValidClockFormat(*body.ClockFormat) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Unknown clock format %q: choose one of %s.", *body.ClockFormat, strings.Join(config.ClockFormats, ", ")))
		return
	}

	var dtURL, dtToken string
	if body.DonetickURL != nil && strings.TrimSpace(*body.DonetickURL) != "" {
		u, err := donetick.NormalizeURL(*body.DonetickURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Donetick address: "+err.Error()+".")
			return
		}
		dtURL = u
	}
	if body.DonetickToken != nil {
		dtToken = strings.TrimSpace(*body.DonetickToken)
		if len(dtToken) > maxDonetickToken || strings.ContainsAny(dtToken, "\r\n\x00") {
			writeError(w, http.StatusBadRequest, "That doesn't look like a Donetick API token.")
			return
		}
	}
	var calURL, calKey string
	if body.CalendarURL != nil && strings.TrimSpace(*body.CalendarURL) != "" {
		u, err := beaconcal.NormalizeURL(*body.CalendarURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "BeaconCal address: "+err.Error()+".")
			return
		}
		calURL = u
	}
	if body.CalendarAPIKey != nil {
		k, err := beaconcal.CleanKey(*body.CalendarAPIKey)
		if err != nil {
			writeError(w, http.StatusBadRequest, "That doesn’t look like a BeaconCal API key.")
			return
		}
		calKey = k
	}
	var ldURL, ldToken, ldName string
	if body.LinkdingURL != nil && strings.TrimSpace(*body.LinkdingURL) != "" {
		u, err := linkding.NormalizeURL(*body.LinkdingURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Linkding URL: "+err.Error()+".")
			return
		}
		ldURL = u
	}
	if body.LinkdingToken != nil {
		t, err := linkding.CleanToken(*body.LinkdingToken)
		if err != nil {
			writeError(w, http.StatusBadRequest, "That doesn’t look like a Linkding API token.")
			return
		}
		ldToken = t
	}
	if body.LinkdingName != nil {
		n, err := linkding.CleanName(*body.LinkdingName, config.DefaultLinkdingName)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Linkding display name: "+err.Error()+".")
			return
		}
		ldName = n
	}

	// As with the other settings: only these fields, retried once if a
	// save lands in between.
	var prev string
	var err error
	for attempt := 0; ; attempt++ {
		prev = s.db.Version()
		err = s.db.Update(r.Context(), prev, func(c *config.Config) error {
			if body.ClockEnabled != nil {
				c.Addons.ClockEnabled = *body.ClockEnabled
			}
			if body.ClockFormat != nil {
				c.Addons.ClockFormat = *body.ClockFormat
			}
			if body.DonetickEnabled != nil {
				c.Addons.DonetickEnabled = *body.DonetickEnabled
			}
			if body.DonetickURL != nil {
				c.Addons.DonetickURL = dtURL
			}
			if body.DonetickToken != nil {
				c.Addons.DonetickToken = dtToken
			}
			if body.CalendarSync != nil {
				c.Addons.CalendarSyncEnabled = *body.CalendarSync
			}
			if body.CalendarURL != nil {
				c.Addons.CalendarURL = calURL
			}
			if body.CalendarAPIKey != nil {
				c.Addons.CalendarAPIKey = calKey
			}
			if body.LinkdingEnabled != nil {
				c.Addons.LinkdingEnabled = *body.LinkdingEnabled
			}
			if body.LinkdingURL != nil {
				c.Addons.LinkdingURL = ldURL
			}
			if body.LinkdingToken != nil {
				c.Addons.LinkdingToken = ldToken
			}
			if body.LinkdingName != nil {
				c.Addons.LinkdingName = ldName
			}
			if c.Addons.LinkdingEnabled && (c.Addons.LinkdingURL == "" || c.Addons.LinkdingToken == "") {
				return errLinkdingIncomplete
			}
			if c.Addons.DonetickEnabled && (c.Addons.DonetickURL == "" || c.Addons.DonetickToken == "") {
				return errDonetickIncomplete
			}
			if c.Addons.CalendarSyncEnabled && (c.Addons.CalendarURL == "" || c.Addons.CalendarAPIKey == "") {
				return errCalendarIncomplete
			}
			return nil
		})
		if !errors.Is(err, store.ErrConflict) || attempt == 1 {
			break
		}
	}
	if errors.Is(err, errDonetickIncomplete) || errors.Is(err, errCalendarIncomplete) || errors.Is(err, errLinkdingIncomplete) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.log.Error("save add-ons", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the add-ons: "+err.Error())
		return
	}
	cfg := s.db.Get()
	s.log.Info("add-ons changed", "clock", cfg.Addons.ClockEnabled, "clock_format", cfg.Addons.ClockFormat,
		"donetick", cfg.Addons.DonetickEnabled, "donetick_url", cfg.Addons.DonetickURL, "donetick_token_set", cfg.Addons.DonetickToken != "",
		"calendar", cfg.Addons.CalendarSyncEnabled, "calendar_url", cfg.Addons.CalendarURL, "calendar_key_set", cfg.Addons.CalendarAPIKey != "",
		"linkding", cfg.Addons.LinkdingEnabled, "linkding_url", cfg.Addons.LinkdingURL, "linkding_name", cfg.Addons.LinkdingName,
		"linkding_token_set", cfg.Addons.LinkdingToken != "")
	res := s.addonsResponse(cfg)
	// Check Donetick now, so the Admin panel can say whether it works.
	if a := cfg.Addons; a.DonetickEnabled {
		top, total, err := s.donetick.Check(r.Context(), a.DonetickURL, a.DonetickToken)
		check := map[string]any{"ok": err == nil}
		if err != nil {
			s.log.Warn("donetick check failed", "url", a.DonetickURL, "err", err)
			check["error"] = err.Error()
		} else {
			check["tasks"], check["shown"] = total, len(top)
		}
		res["donetick_check"] = check
	} else {
		s.donetick.Forget()
	}
	// Likewise BeaconCal, for this month in the server's time zone.
	s.calendar.Forget()
	if a := cfg.Addons; a.CalendarSyncEnabled {
		now := time.Now()
		start, _ := beaconcal.Month(now.Year(), now.Month(), now.Location())
		began := time.Now()
		days, err := s.calendar.Check(r.Context(), a.CalendarURL, a.CalendarAPIKey, start)
		check := map[string]any{"ok": err == nil}
		if err != nil {
			s.log.Warn("beaconcal check failed", append([]any{"url", a.CalendarURL}, beaconcal.LogAttrs(err)...)...)
			check["error"] = err.Error()
			var fe *beaconcal.FetchError
			if errors.As(err, &fe) {
				check["stage"] = fe.Stage
			}
		} else {
			s.log.Info("beaconcal check ok", "url", a.CalendarURL, "days_with_events", days,
				"elapsed", time.Since(began).Round(time.Millisecond).String())
			check["days"] = days
		}
		res["calendar_check"] = check
	}
	// And Linkding: count its bookmarks.
	s.linkding.Forget()
	if a := cfg.Addons; a.LinkdingEnabled {
		began := time.Now()
		total, err := s.linkding.Check(r.Context(), a.LinkdingURL, a.LinkdingToken)
		check := map[string]any{"ok": err == nil}
		if err != nil {
			s.log.Warn("linkding check failed", "url", a.LinkdingURL, "err", err)
			check["error"] = err.Error()
		} else {
			s.log.Info("linkding check ok", "url", a.LinkdingURL, "bookmarks", total,
				"elapsed", time.Since(began).Round(time.Millisecond).String())
			check["bookmarks"] = total
		}
		res["linkding_check"] = check
	}
	// Lets an open Edit session keep saving: only these settings changed.
	res["previous_version"] = prev
	res["version"] = s.db.Version()
	writeJSON(w, http.StatusOK, res)
}
