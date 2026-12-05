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
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// weatherDeadline bounds how long a page load waits for the weather.
const weatherDeadline = 250 * time.Millisecond

// headerAddons is what the header's add-on area shows. It's empty, and
// the area isn't rendered at all, when every add-on is off.
type headerAddons struct {
	Clock       bool
	ClockFormat string
	// Weather is set only when a WeatherProvider is configured and
	// answered in time.
	Weather *addons.WeatherStatus
}

// Any reports whether the header shows any add-on.
func (h headerAddons) Any() bool { return h.Clock || h.Weather != nil }

// SetWeather plugs in a weather provider (none by default).
func (s *Server) SetWeather(p addons.WeatherProvider) { s.weather = p }

func (s *Server) headerAddons(ctx context.Context, cfg config.Config) headerAddons {
	h := headerAddons{Clock: cfg.Addons.ClockEnabled, ClockFormat: firstNonEmpty(cfg.Addons.ClockFormat, config.ClockAuto)}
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

// addonsResponse is the Add-ons tab's data.
func (s *Server) addonsResponse(cfg config.Config) map[string]any {
	return map[string]any{
		"catalog":       addons.Catalog,
		"clock_enabled": cfg.Addons.ClockEnabled,
		"clock_format":  firstNonEmpty(cfg.Addons.ClockFormat, config.ClockAuto),
		"clock_formats": config.ClockFormats,
	}
}

// handleGetAddons returns the add-on settings for the Admin panel.
func (s *Server) handleGetAddons(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.addonsResponse(s.db.Get()))
}

// handleSaveAddons saves add-on settings (PUT or POST, JSON): any of
// clock_enabled (bool) and clock_format ("auto", "12h" or "24h").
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
		ClockEnabled *bool   `json:"clock_enabled"`
		ClockFormat  *string `json:"clock_format"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if body.ClockEnabled == nil && body.ClockFormat == nil {
		writeError(w, http.StatusBadRequest, "Nothing to save.")
		return
	}
	if body.ClockFormat != nil && !config.ValidClockFormat(*body.ClockFormat) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Unknown clock format %q: choose one of %s.", *body.ClockFormat, strings.Join(config.ClockFormats, ", ")))
		return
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
			return nil
		})
		if !errors.Is(err, store.ErrConflict) || attempt == 1 {
			break
		}
	}
	if err != nil {
		s.log.Error("save add-ons", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the add-ons: "+err.Error())
		return
	}
	cfg := s.db.Get()
	s.log.Info("add-ons changed", "clock", cfg.Addons.ClockEnabled, "clock_format", cfg.Addons.ClockFormat)
	res := s.addonsResponse(cfg)
	// Lets an open Edit session keep saving: only these settings changed.
	res["previous_version"] = prev
	res["version"] = s.db.Version()
	writeJSON(w, http.StatusOK, res)
}
