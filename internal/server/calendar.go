package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/beaconcal"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

// calendarDeadline bounds how long one calendar request waits for
// BeaconCal (the fetch itself goes on in the background for the next ask).
const calendarDeadline = beaconcal.Timeout + 500*time.Millisecond

var errCalendarIncomplete = errors.New("To turn calendar sync on, enter BeaconCal’s address and an API key.")

// calendarOn reports whether the Time & Date pill opens the calendar.
func calendarOn(a config.Addons) bool {
	return a.ClockEnabled && a.CalendarSyncEnabled && a.CalendarURL != "" && a.CalendarAPIKey != ""
}

var (
	monthParam = regexp.MustCompile(`^(\d{4})-(\d{2})$`)
	tzParam    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-]*(/[A-Za-z0-9_+\-]+){0,2}$`)
)

// viewerLocation is the time zone the calendar is drawn in: the tz query
// parameter (an IANA name such as "Europe/Berlin"), else offset (minutes
// east of UTC, as -Date.getTimezoneOffset() gives), else the server's.
func viewerLocation(tz, offset string) *time.Location {
	if tz != "" && len(tz) <= 64 && tzParam.MatchString(tz) {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if offset != "" {
		if m, err := strconv.Atoi(offset); err == nil && m >= -14*60 && m <= 14*60 {
			if m == 0 {
				return time.UTC
			}
			sign, abs := "+", m
			if m < 0 {
				sign, abs = "-", -m
			}
			return time.FixedZone(fmt.Sprintf("UTC%s%02d:%02d", sign, abs/60, abs%60), m*60)
		}
	}
	return time.Local
}

// calendarResponse is GET /api/addons/calendar's answer. It never carries
// the API key.
type calendarResponse struct {
	Month     string                          `json:"month"` // "2026-12"
	TimeZone  string                          `json:"tz"`
	Days      map[string][]beaconcal.DayEvent `json:"days"`
	Truncated bool                            `json:"truncated,omitempty"`
	// Status is "ok", or "error" when BeaconCal couldn't be asked (Days
	// may then hold the last good answer, or nothing).
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// handleCalendar returns the events of one month from BeaconCal, by local
// date: GET /api/addons/calendar?month=YYYY-MM&tz=Area/City (or
// &offset=minutes). month defaults to the current one. It's open to
// everyone who can see the dashboard, like the Donetick tasks, but only
// while calendar sync is on; the key stays on the server.
func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := s.db.Get().Addons
	if !calendarOn(a) {
		writeError(w, http.StatusNotFound, "Calendar sync is off.")
		return
	}
	q := r.URL.Query()
	loc := viewerLocation(q.Get("tz"), q.Get("offset"))
	now := time.Now().In(loc)
	year, month := now.Year(), now.Month()
	if m := q.Get("month"); m != "" {
		p := monthParam.FindStringSubmatch(m)
		if p == nil {
			writeError(w, http.StatusBadRequest, "month must look like 2026-12.")
			return
		}
		y, _ := strconv.Atoi(p[1])
		mo, _ := strconv.Atoi(p[2])
		if mo < 1 || mo > 12 || y < now.Year()-50 || y > now.Year()+50 {
			writeError(w, http.StatusBadRequest, "month is out of range.")
			return
		}
		year, month = y, time.Month(mo)
	}
	start, _ := beaconcal.Month(year, month, loc)
	ctx, cancel := context.WithTimeout(r.Context(), calendarDeadline)
	defer cancel()
	res := s.calendar.Month(ctx, a.CalendarURL, a.CalendarAPIKey, start)
	out := calendarResponse{
		Month: start.Format("2006-01"), TimeZone: loc.String(),
		Days: res.Days, Truncated: res.Truncated, Status: "ok",
	}
	if out.Days == nil {
		out.Days = map[string][]beaconcal.DayEvent{}
	}
	if res.Err != nil {
		out.Status = "error"
		// Visitors get a plain note; the admin sees why (the messages
		// never contain the key, but may name internal addresses).
		out.Error = "Couldn’t load events from the calendar right now."
		if s.auth.Authenticated(r) {
			out.Error = "Couldn’t load events from BeaconCal: " + res.Err.Error() + "."
		}
	}
	writeJSON(w, http.StatusOK, out)
}
