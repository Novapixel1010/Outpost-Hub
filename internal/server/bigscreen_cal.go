package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/beaconcal"
	"github.com/novapixel1010/outpost-hub/internal/bigscreen"
	"github.com/novapixel1010/outpost-hub/internal/calendar"
	"github.com/novapixel1010/outpost-hub/internal/config"
)

// The Big Screen's calendar: BeaconCal's events (read only, cached for
// calTTL) and the events added on the wall (kept in dashboard.db), with a
// PIN-gated Add Event flow and an Undo for a minute after.
const (
	calTTL      = 60 * time.Second
	calErrorTTL = 20 * time.Second
	undoWindow  = 90 * time.Second
	addEventGap = time.Second
	// The longest timed event, in minutes.
	maxEventMinutes = 12 * 60
)

// calendarCache keeps BeaconCal's answers per range for calTTL.
type calendarCache struct {
	client *http.Client
	mu     sync.Mutex
	m      map[[32]byte]calEntry
	// recent remembers the events added on the wall lately, for Undo:
	// id → when and by which client.
	recent map[string]recentEvent
}

type calEntry struct {
	at     time.Time
	events []calendar.Event
	err    error
}

type recentEvent struct {
	at     time.Time
	client string
}

func newCalendarCache() *calendarCache {
	return &calendarCache{client: &http.Client{Timeout: beaconcal.Timeout}, m: map[[32]byte]calEntry{}, recent: map[string]recentEvent{}}
}

func (c *calendarCache) forget() {
	c.mu.Lock()
	c.m = map[[32]byte]calEntry{}
	c.mu.Unlock()
}

// cachedBeaconCal is a calendar.Provider that reads BeaconCal through the
// cache.
type cachedBeaconCal struct {
	c  *calendarCache
	bc calendar.BeaconCal
}

func (p cachedBeaconCal) ListEvents(ctx context.Context, from, to time.Time) ([]calendar.Event, error) {
	if !p.bc.Configured() {
		return nil, calendar.ErrUnconfigured
	}
	key := sha256.Sum256([]byte(strings.Join([]string{p.bc.Base, p.bc.Key, p.bc.CalendarIDs, from.Format(time.RFC3339), to.Format(time.RFC3339)}, "\x00")))
	p.c.mu.Lock()
	e, ok := p.c.m[key]
	p.c.mu.Unlock()
	ttl := calTTL
	if e.err != nil {
		ttl = calErrorTTL
	}
	if ok && time.Since(e.at) < ttl {
		return append([]calendar.Event(nil), e.events...), e.err
	}
	evs, err := p.bc.ListEvents(ctx, from, to)
	if ctx.Err() == nil {
		p.c.mu.Lock()
		if len(p.c.m) > 32 {
			p.c.m = map[[32]byte]calEntry{}
		}
		p.c.m[key] = calEntry{at: time.Now(), events: evs, err: err}
		p.c.mu.Unlock()
	}
	return append([]calendar.Event(nil), evs...), err
}

// CreateEvent and DeleteEvent go straight to BeaconCal and drop the cache,
// so the change shows at once.
func (p cachedBeaconCal) CreateEvent(ctx context.Context, e calendar.Event) (calendar.Event, error) {
	ev, err := p.bc.CreateEvent(ctx, e)
	p.c.forget()
	return ev, err
}

func (p cachedBeaconCal) DeleteEvent(ctx context.Context, id string) error {
	err := p.bc.DeleteEvent(ctx, id)
	p.c.forget()
	return err
}

// calendarFor is the Big Screen's calendar provider.
func (s *Server) calendarFor(b config.BigScreen) calendar.Combined {
	names := make(map[string]string, len(b.Members))
	for _, m := range b.Members {
		names[m.ID] = m.Name
	}
	bc := calendar.BeaconCal{Client: s.big.cal.client, Base: b.BeaconCalURL, Key: b.BeaconCalToken, CalendarIDs: b.BeaconCalCalendarID,
		WriteCalendar: b.BeaconCalWriteCalendarID, Names: names}
	return calendar.Combined{Read: cachedBeaconCal{c: s.big.cal, bc: bc}, Write: calendar.Local{Store: s.db}, Remote: bc.Writable()}
}

// calEvent is an event as the wall gets it.
type calEvent struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Start     string   `json:"start"` // RFC 3339, the server's zone
	End       string   `json:"end"`
	AllDay    bool     `json:"all_day"`
	StartDate string   `json:"start_date,omitempty"`
	EndDate   string   `json:"end_date,omitempty"` // exclusive
	Who       []string `json:"who"`
	AddedBy   string   `json:"added_by,omitempty"`
	Source    string   `json:"source"`
	ReadOnly  bool     `json:"read_only"`
}

// wordRE finds a roster name as a whole word in a BeaconCal title, so
// "Sam's dentist" gets Sam's badge.
func mentions(title, name string) bool {
	re, err := regexp.Compile(`(?i)(^|[^\pL\pN])` + regexp.QuoteMeta(name) + `($|[^\pL\pN])`)
	return err == nil && re.MatchString(title)
}

func toCalEvent(e calendar.Event, members []config.Member) calEvent {
	out := calEvent{ID: e.ID, Title: e.Title, Start: e.Start.Format(time.RFC3339), End: e.End.Format(time.RFC3339),
		AllDay: e.AllDay, StartDate: e.StartDate, EndDate: e.EndDate, AddedBy: e.AddedBy, Source: e.Source, ReadOnly: e.ReadOnly}
	known := map[string]bool{}
	for _, m := range members {
		known[m.ID] = true
	}
	out.Who = []string{}
	if !known[out.AddedBy] {
		out.AddedBy = ""
	}
	if e.Source == "wall" || len(e.Who) > 0 {
		// The wall's own events, and BeaconCal events with a "For:" line.
		for _, id := range e.Who {
			if known[id] {
				out.Who = append(out.Who, id)
			}
		}
	} else {
		for _, m := range members {
			if mentions(e.Title, m.Name) {
				out.Who = append(out.Who, m.ID)
			}
		}
	}
	return out
}

// parseDay reads "2006-01-02" in loc.
func parseDay(s string, loc *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation(time.DateOnly, s, loc)
	return t, err == nil
}

// handleBigScreenCalendar lists events for ?start=YYYY-MM-DD&end=YYYY-MM-DD
// (end exclusive; at most 62 days; today and the next 7 days by
// default). status is "ok", "unconfigured" (no BeaconCal: only the
// wall's own events) or "error" (BeaconCal failed: the wall's events are
// still there); the error's details are for the signed-in admin.
func (s *Server) handleBigScreenCalendar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b := s.db.Get().BigScreen
	if !b.Enabled || !b.ShowCalendar {
		writeError(w, http.StatusNotFound, "The calendar is turned off.")
		return
	}
	if !s.wallAllowed(r, b, true) {
		writeError(w, http.StatusForbidden, wallRefused)
		return
	}
	now := time.Now()
	from := dayStart(now)
	to := from.AddDate(0, 0, 8)
	q := r.URL.Query()
	if v := q.Get("start"); v != "" {
		t, ok := parseDay(v, now.Location())
		if !ok {
			writeError(w, http.StatusBadRequest, "start must be a date like 2026-12-01")
			return
		}
		from, to = t, t.AddDate(0, 0, 8)
	}
	if v := q.Get("end"); v != "" {
		t, ok := parseDay(v, now.Location())
		if !ok {
			writeError(w, http.StatusBadRequest, "end must be a date like 2026-12-31")
			return
		}
		to = t
	}
	if !to.After(from) || to.Sub(from) > calendar.MaxRange+2*time.Hour {
		writeError(w, http.StatusBadRequest, "Ask for 1 to 62 days at a time.")
		return
	}
	evs, err := s.calendarFor(b).ListEvents(r.Context(), from, to)
	res := map[string]any{"status": "ok", "start": from.Format(time.DateOnly), "end": to.Format(time.DateOnly)}
	switch {
	case errors.Is(err, calendar.ErrUnconfigured):
		res["status"] = "unconfigured"
	case err != nil && evs == nil:
		// The wall's own events couldn't be read: that's ours.
		s.log.Error("big screen calendar", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't read the calendar.")
		return
	case err != nil:
		res["status"] = "error"
		if s.auth.Authenticated(r) {
			res["error"] = err.Error()
		}
	}
	out := make([]calEvent, 0, len(evs))
	for _, e := range evs {
		out = append(out, toCalEvent(e, b.Members))
	}
	res["events"] = out
	writeJSON(w, http.StatusOK, res)
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

var clockRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)

// handleBigScreenAddEvent adds an event from the wall's Add Event flow:
// {"member_id", "pin", "title", "who", "date", "all_day", "start",
// "minutes"}. The PIN says who added it; times are the server's zone.
func (s *Server) handleBigScreenAddEvent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Member  string   `json:"member_id"`
		PIN     string   `json:"pin"`
		Title   string   `json:"title"`
		Who     []string `json:"who"`
		Date    string   `json:"date"`
		AllDay  bool     `json:"all_day"`
		Start   string   `json:"start"`
		Minutes int      `json:"minutes"`
	}
	cfg, ok := s.wallJSON(w, r, 4<<10, &in)
	if !ok {
		return
	}
	b := cfg.BigScreen
	if !b.ShowCalendar {
		writeError(w, http.StatusNotFound, "The calendar is turned off.")
		return
	}
	// Check the event before the PIN, so a typo doesn't cost a try.
	title, err := calendar.CleanTitle(in.Title)
	if err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	now := time.Now()
	day, ok := parseDay(in.Date, now.Location())
	today := dayStart(now)
	if !ok || day.Before(today.AddDate(0, 0, -1)) || day.After(today.AddDate(1, 0, 0)) {
		writeError(w, http.StatusBadRequest, "Pick a day from today to a year ahead.")
		return
	}
	var who []string
	seen := map[string]bool{}
	for _, id := range in.Who {
		if _, ok := memberByID(b, id); !ok {
			writeError(w, http.StatusBadRequest, "Someone on that event isn't on the roster.")
			return
		}
		if !seen[id] {
			seen[id] = true
			who = append(who, id)
		}
	}
	ev := calendar.Event{Title: title, Who: who, AllDay: in.AllDay}
	if in.AllDay {
		ev.Start, ev.End = day, day.AddDate(0, 0, 1)
	} else {
		m := clockRE.FindStringSubmatch(in.Start)
		if m == nil || in.Minutes < 5 || in.Minutes > maxEventMinutes {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Pick a start time and a length from 5 minutes to %d hours.", maxEventMinutes/60))
			return
		}
		var hh, mm int
		fmt.Sscanf(m[1]+" "+m[2], "%d %d", &hh, &mm)
		ev.Start = time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, now.Location())
		ev.End = ev.Start.Add(time.Duration(in.Minutes) * time.Minute)
	}
	member, ok := s.verifyPIN(w, b, in.Member, in.PIN)
	if !ok {
		return
	}
	if !s.big.limit.allow("event "+auth.ClientKey(r), addEventGap) {
		writeError(w, http.StatusTooManyRequests, "One moment…")
		return
	}
	ev.AddedBy = member.ID
	cal := s.calendarFor(b)
	created, err := cal.CreateEvent(r.Context(), ev)
	if err != nil {
		var we *beaconcal.WriteError
		switch {
		case errors.As(err, &we) && we.BadInput():
			writeError(w, http.StatusBadRequest, "BeaconCal didn't take it: "+we.Message)
		case cal.Remote:
			// The calendar couldn't be reached or refused the key: say so
			// rather than quietly keeping the event somewhere else.
			s.log.Warn("big screen: add event to BeaconCal", "err", err)
			writeError(w, http.StatusBadGateway, "Couldn't save it to the family calendar ("+err.Error()+"). Try again in a moment.")
		default:
			s.log.Error("big screen: add event", "err", err)
			writeError(w, http.StatusInternalServerError, "Couldn't add the event.")
		}
		return
	}
	s.big.cal.mu.Lock()
	for id, rc := range s.big.cal.recent {
		if time.Since(rc.at) > undoWindow {
			delete(s.big.cal.recent, id)
		}
	}
	s.big.cal.recent[created.ID] = recentEvent{at: time.Now(), client: auth.ClientKey(r)}
	s.big.cal.mu.Unlock()
	s.log.Info("big screen: event added", "id", created.ID, "by", member.ID)
	_, _ = s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "calendar"})
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "event": toCalEvent(created, b.Members), "undo_seconds": int(undoWindow.Seconds()),
		"saved_to": map[bool]string{true: "beaconcal", false: "wall"}[cal.Remote]})
}

// handleBigScreenUndoEvent takes back an event the same display added
// within undoWindow (the confirmation's Undo button). Older events, and
// BeaconCal's, can't be removed from the wall.
func (s *Server) handleBigScreenUndoEvent(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	r.Body = http.MaxBytesReader(w, r.Body, 64)
	cfg, ok := s.wallJSON(w, r, 64, &in)
	if !ok {
		return
	}
	id := r.PathValue("id")
	s.big.cal.mu.Lock()
	rc, ok := s.big.cal.recent[id]
	if ok && (time.Since(rc.at) > undoWindow || rc.client != auth.ClientKey(r)) {
		ok = false
	}
	if ok {
		delete(s.big.cal.recent, id)
	}
	s.big.cal.mu.Unlock()
	if !ok {
		writeError(w, http.StatusGone, "It's too late to undo that here.")
		return
	}
	if err := s.calendarFor(cfg.BigScreen).DeleteEvent(r.Context(), id); err != nil && !errors.Is(err, calendar.ErrNotFound) {
		s.log.Error("big screen: undo event", "err", err)
		s.big.cal.mu.Lock()
		s.big.cal.recent[id] = rc // let them try again
		s.big.cal.mu.Unlock()
		writeError(w, http.StatusBadGateway, "Couldn't take the event back. Try again.")
		return
	}
	s.log.Info("big screen: event undone", "id", id)
	_, _ = s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "calendar"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// checkBeaconCalWrites says, after a save, whether events added on the
// wall can go to BeaconCal: the key must have write access and the chosen
// calendar must be one it was granted. nil when no calendar is chosen.
func (s *Server) checkBeaconCalWrites(ctx context.Context, b config.BigScreen) map[string]any {
	if b.BeaconCalWriteCalendarID <= 0 || b.BeaconCalURL == "" || b.BeaconCalToken == "" {
		return nil
	}
	access, err := beaconcal.CheckAccess(ctx, s.big.cal.client, b.BeaconCalURL, b.BeaconCalToken)
	res := map[string]any{"ok": false, "access": string(access)}
	switch {
	case err != nil:
		res["error"] = err.Error()
		return res
	case access == beaconcal.AccessRead:
		res["error"] = "the API key is read-only, so new events can't be saved to BeaconCal: in BeaconCal, open Admin → API Keys and give it Read & Write access"
		return res
	case access == beaconcal.AccessUnsupported:
		res["error"] = "this BeaconCal doesn't accept new events yet: update it to a version with API write access"
		return res
	}
	cals, err := beaconcal.Calendars(ctx, s.big.cal.client, b.BeaconCalURL, b.BeaconCalToken)
	if err != nil {
		res["error"] = err.Error()
		return res
	}
	for _, c := range cals {
		if c.ID == b.BeaconCalWriteCalendarID {
			res["ok"], res["calendar"] = true, c.Name
			return res
		}
	}
	res["error"] = fmt.Sprintf("the API key wasn't granted calendar %d", b.BeaconCalWriteCalendarID)
	return res
}

// handleBeaconCalCalendars lists the calendars BeaconCal's key can use,
// and whether it may write, for the Admin panel's picker (admin only).
// The typed address and key are used, or the saved ones.
func (s *Server) handleBeaconCalCalendars(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL   string `json:"beaconcal_url"`
		Token string `json:"beaconcal_token"`
	}
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	saved := s.db.Get().BigScreen
	if strings.TrimSpace(in.URL) == "" {
		in.URL = saved.BeaconCalURL
	}
	if in.Token == "" {
		in.Token = saved.BeaconCalToken
	}
	base, err := beaconcal.NormalizeURL(in.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	if in.Token == "" {
		writeError(w, http.StatusBadRequest, "Enter BeaconCal's API key first.")
		return
	}
	cals, err := beaconcal.Calendars(r.Context(), s.big.cal.client, base, in.Token)
	if err != nil {
		writeError(w, http.StatusBadGateway, capitalize(err.Error())+".")
		return
	}
	access, err := beaconcal.CheckAccess(r.Context(), s.big.cal.client, base, in.Token)
	if err != nil {
		writeError(w, http.StatusBadGateway, capitalize(err.Error())+".")
		return
	}
	if cals == nil {
		cals = []beaconcal.Calendar{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"calendars": cals, "access": access})
}
