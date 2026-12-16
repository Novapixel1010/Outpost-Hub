package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/beaconcal"
	"github.com/novapixel1010/outpost-hub/internal/bigscreen"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/donetick"
	"github.com/novapixel1010/outpost-hub/internal/homeassistant"
	"github.com/novapixel1010/outpost-hub/internal/immich"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// The /big-screen family wall display. The page and its live data (tasks,
// the event stream) are public while the Big Screen is turned on, like
// the dashboard itself; its settings need the admin session; the voice
// webhook needs its own Bearer token. Tokens never leave the server.

const (
	// bigScreenTaskLimit is how many tasks the wall display's cache keeps
	// (all of them, in practice) and bigScreenTasksShown how many a
	// member's list shows.
	bigScreenTaskLimit  = 200
	bigScreenTasksShown = 15
	bigScreenTaskTTL    = 30 * time.Second
	// bigScreenTaskWait is how long /api/big-screen/tasks waits for
	// Donetick's first answer (the page shows "Loading" meanwhile).
	bigScreenTaskWait = 3 * time.Second
	maxBigScreenBody  = 32 << 10
	maxWebhookBody    = 4 << 10
	// sseHeartbeat keeps proxies from closing a quiet event stream.
	sseHeartbeat = 25 * time.Second
	talkTimeout  = 5 * time.Second
	talkEvery    = 3 * time.Second
	completeGap  = time.Second
)

// bigScreen is the Big Screen's server side state.
type bigScreen struct {
	hub   *bigscreen.Hub
	tasks *donetick.Cache
	board *donetick.BoardCache
	photo *photoOfDay
	talk  *http.Client
	limit limiter
	// caches holds a task list per address and token (each person's own).
	caches   map[[32]byte]*donetick.Cache
	cachesMu sync.Mutex
	pins     pinGuard
	cal      *calendarCache
	ha       *haCache
	weather  *weatherCache
	tandoor  *tandoorPuller
	// done is closed when the server shuts down, ending event streams.
	done     chan struct{}
	doneOnce sync.Once
}

func newBigScreen(onError func(base string, err error)) *bigScreen {
	c := donetick.NewCache(&http.Client{Timeout: donetick.Timeout})
	c.Limit, c.MaxAge, c.OnError = bigScreenTaskLimit, bigScreenTaskTTL, onError
	return &bigScreen{
		hub:     bigscreen.NewHub(),
		tasks:   c,
		board:   donetick.NewBoardCache(c.Client),
		photo:   newPhotoOfDay(),
		cal:     newCalendarCache(),
		ha:      newHACache(),
		weather: newWeatherCache(),
		tandoor: newTandoorPuller(),
		talk:    &http.Client{Timeout: talkTimeout},
		done:    make(chan struct{}),
	}
}

// Shutdown ends the wall displays' event streams so the HTTP server can
// stop (see http.Server.RegisterOnShutdown).
func (s *Server) Shutdown() {
	s.big.doneOnce.Do(func() { close(s.big.done) })
}

// limiter allows one action per key per interval.
type limiter struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (l *limiter) allow(key string, every time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.last == nil {
		l.last = map[string]time.Time{}
	}
	if len(l.last) > 1024 { // forget old clients
		for k, t := range l.last {
			if now.Sub(t) > time.Minute {
				delete(l.last, k)
			}
		}
	}
	if t, ok := l.last[key]; ok && now.Sub(t) < every {
		return false
	}
	l.last[key] = now
	return true
}

// bigScreenDonetick is where the wall display's tasks come from: its own
// settings, or the main dashboard's Donetick add-on when both of its own
// are empty. shared reports the latter.
func bigScreenDonetick(cfg config.Config) (base, token string, shared bool) {
	b := cfg.BigScreen
	if b.DonetickURL == "" && b.DonetickToken == "" {
		return cfg.Addons.DonetickURL, cfg.Addons.DonetickToken, true
	}
	return b.DonetickURL, b.DonetickToken, false
}

// --- The page ------------------------------------------------------------

type bigScreenPage struct {
	Off      bool // turned off: the page says so
	SignedIn bool
	Version  string
	Title    string
	Members  []wallMember
	// VoiceWS is the voice assistant's state feed, Talk whether the Talk
	// button can ask the AI endpoint.
	VoiceWS string
	Talk    bool
	// Tasks is whether a Donetick is set up; the card says how otherwise.
	Tasks                                         bool
	ShowCalendar, ShowPhotos, ShowMap, ShowTimers bool
	// Newspaper is the idle minutes before the newspaper shows (0: never).
	Newspaper int
	// ShowNote shows The Note; Photo is whether an Immich album is chosen
	// (the picture of the day).
	ShowNote, Photo bool
	// Masthead is the front page's title; VoiceLabel the voice button's.
	Masthead, VoiceLabel string
}

// wallMember is what the public page knows of a roster member: never
// their Donetick token or PIN hash, only whether each is set.
type wallMember struct {
	ID, Name, Color string
	PIN, Tasks      bool
}

// wsHost is what a WebSocket host may look like in the page's CSP.
var wsHost = regexp.MustCompile(`^[A-Za-z0-9.\-]+(:[0-9]{1,5})?$|^\[[0-9A-Fa-f:.]+\](:[0-9]{1,5})?$`)

// wsOrigin is a WebSocket URL's origin for the page's CSP, or "" when it
// isn't one that can go in a header safely.
func wsOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || !wsHost.MatchString(u.Host) {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (s *Server) handleBigScreen(w http.ResponseWriter, r *http.Request) {
	cfg := s.db.Get()
	b := cfg.BigScreen
	base, token, _ := bigScreenDonetick(cfg)
	if b.Enabled && !s.wallAllowed(r, b, true) {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, wallRefused, http.StatusForbidden)
		return
	}
	page := bigScreenPage{
		Off:        !b.Enabled,
		SignedIn:   s.auth.Authenticated(r),
		Version:    s.version,
		Title:      firstNonEmpty(b.Title, config.DefaultBigScreenTitle),
		Masthead:   b.Masthead(),
		VoiceLabel: b.VoiceLabel(),
	}
	ws := ""
	if b.Enabled {
		anyToken := token != ""
		for _, m := range b.Members {
			page.Members = append(page.Members, wallMember{ID: m.ID, Name: m.Name, Color: m.Color, PIN: m.HasPIN(), Tasks: m.DonetickToken != ""})
			anyToken = anyToken || m.DonetickToken != ""
		}
		page.Talk = b.AIEndpointURL != ""
		page.Newspaper = b.NewspaperMinutes
		page.ShowNote = b.ShowNote
		_, page.Photo = s.big.photo.immichClient(b)
		page.Tasks = base != "" && anyToken
		page.ShowCalendar, page.ShowPhotos, page.ShowMap, page.ShowTimers = b.ShowCalendar, b.ShowPhotos, b.ShowMap, b.ShowTimers
		if ws = wsOrigin(b.VoiceWSURL); ws != "" {
			page.VoiceWS = b.VoiceWSURL
		}
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "big-screen.html", page); err != nil {
		s.log.Error("render big screen", "err", err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	if ws != "" {
		h.Set("Content-Security-Policy", csp(false)+"; connect-src 'self' "+ws)
	}
	if page.Off {
		w.WriteHeader(http.StatusNotFound)
	}
	_, _ = w.Write(buf.Bytes())
}

// --- Tasks ---------------------------------------------------------------

// bigScreenPerson is one roster member's tile on the people board.
type bigScreenPerson struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	// Open is every open task of theirs; DueToday those due by tonight
	// (overdue included); DoneToday what they finished since midnight.
	// The board shows DoneToday of DoneToday+DueToday.
	Open      int      `json:"open"`
	DueToday  int      `json:"due_today"`
	DoneToday int      `json:"done_today"`
	DoneNames []string `json:"done_names"`
	// Points is what they have to spend in Donetick; nil when unknown
	// (not linked, or the token can't read the circle).
	Points *int64 `json:"points,omitempty"`
}

// bigScreenPeople builds the people board from the open tasks and today's
// Donetick history and members. Roster members not linked to a Donetick
// user count the unassigned tasks.
func bigScreenPeople(roster []config.Member, tasks []donetick.Task, board donetick.Board, now time.Time) []bigScreenPerson {
	y, m, d := now.Date()
	tonight := time.Date(y, m, d+1, 0, 0, 0, 0, now.Location())
	names := map[int64]string{}
	for _, t := range tasks {
		names[t.ID] = t.Name
	}
	points := map[int64]int64{}
	for _, mem := range board.Members {
		points[mem.ID] = mem.Points
	}
	out := make([]bigScreenPerson, 0, len(roster))
	for _, mem := range roster {
		p := bigScreenPerson{ID: mem.ID, Name: mem.Name, Color: mem.Color, DoneNames: []string{}}
		for _, t := range tasks {
			if !taskFor(t, mem.DonetickUserID) {
				continue
			}
			p.Open++
			if !t.Due.IsZero() && t.Due.Before(tonight) {
				p.DueToday++
			}
		}
		if mem.DonetickUserID > 0 {
			for _, done := range board.Done {
				if done.CompletedBy != mem.DonetickUserID {
					continue
				}
				p.DoneToday++
				name := done.Name
				if name == "" {
					name = names[done.ChoreID]
				}
				if name != "" && len(p.DoneNames) < 8 {
					p.DoneNames = append(p.DoneNames, name)
				}
			}
			if pts, ok := points[mem.DonetickUserID]; ok {
				p.Points = &pts
			}
		}
		out = append(out, p)
	}
	return out
}

// taskFor reports whether t is the Donetick user uid's; uid 0 (a roster
// member without a Donetick account) gets the tasks no one is assigned.
func taskFor(t donetick.Task, uid int64) bool {
	if uid == 0 {
		return unassigned(t)
	}
	return t.For(uid)
}

// unassigned reports whether no one is assigned t in Donetick.
func unassigned(t donetick.Task) bool {
	return t.AssignedTo == 0 && len(t.Assignees) == 0
}

// onListOf reports whether t belongs on someone's own list: theirs in
// Donetick, or (when the wall shows them) one no one is assigned.
func onListOf(t donetick.Task, uid int64, showUnassigned bool) bool {
	if unassigned(t) {
		return showUnassigned
	}
	return uid > 0 && t.For(uid)
}

// mayComplete reports whether m may tick t off from the wall: the chore is
// assigned to their Donetick account, or to no one at all.
func mayComplete(t donetick.Task, m config.Member) bool {
	return unassigned(t) || (m.DonetickUserID > 0 && t.For(m.DonetickUserID))
}

// whoCan lists the roster ids that may tick t off: everyone it's assigned
// to who has a token, or everyone with a token when no one is assigned.
func whoCan(t donetick.Task, roster []config.Member) []string {
	out := []string{}
	for _, m := range roster {
		if m.DonetickToken != "" && mayComplete(t, m) {
			out = append(out, m.ID)
		}
	}
	return out
}

// --- Live events ---------------------------------------------------------

// handleBigScreenEvents streams timers, announcements, refreshes and the
// voice assistant's state to a wall display (Server-Sent Events).
func (s *Server) handleBigScreenEvents(w http.ResponseWriter, r *http.Request) {
	b := s.db.Get().BigScreen
	if !b.Enabled {
		writeError(w, http.StatusNotFound, "The Big Screen is turned off.")
		return
	}
	if !s.wallAllowed(r, b, true) {
		writeError(w, http.StatusForbidden, wallRefused)
		return
	}
	ch, snapshot, cancel, err := s.big.hub.Subscribe()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	defer cancel()
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{}) // the stream outlives WriteTimeout
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx: don't buffer
	w.WriteHeader(http.StatusOK)
	write := func(chunks ...[]byte) bool {
		for _, c := range chunks {
			if _, err := w.Write(c); err != nil {
				return false
			}
		}
		return rc.Flush() == nil
	}
	if !write([]byte("retry: 5000\n\n")) {
		return
	}
	for _, msg := range snapshot {
		if !write([]byte("data: "), msg, []byte("\n\n")) {
			return
		}
	}
	tick := time.NewTicker(sseHeartbeat)
	defer tick.Stop()
	for {
		select {
		case msg, ok := <-ch:
			if !ok || !write([]byte("data: "), msg, []byte("\n\n")) {
				return
			}
		case <-tick.C:
			if !write([]byte(": ping\n\n")) {
				return
			}
		case <-r.Context().Done():
			return
		case <-s.big.done:
			return
		}
	}
}

// handleVoiceWebhook takes an action from the voice assistant (or Home
// Assistant), authenticated with "Authorization: Bearer <token>", e.g.
// {"action":"start_timer","seconds":300,"label":"Pasta"}.
func (s *Server) handleVoiceWebhook(w http.ResponseWriter, r *http.Request) {
	b := s.db.Get().BigScreen
	if !b.Enabled {
		writeError(w, http.StatusNotFound, "The Big Screen is turned off.")
		return
	}
	if !s.wallAllowed(r, b, false) {
		writeError(w, http.StatusForbidden, wallRefused)
		return
	}
	if b.VoiceWebhookToken == "" {
		writeError(w, http.StatusForbidden, "The voice webhook has no token yet: generate one in Admin → Big Screen → Voice & AI.")
		return
	}
	got, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(b.VoiceWebhookToken)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="outpost-hub big screen"`)
		writeError(w, http.StatusUnauthorized, "wrong or missing webhook token")
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var a bigscreen.Action
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if res, handled, err := s.voiceFront(r.Context(), a); handled {
		if err != nil {
			writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
			return
		}
		s.log.Info("big screen: voice webhook", "action", a.Action, "displays", s.big.hub.Subscribers())
		writeJSON(w, http.StatusOK, res)
		return
	}
	ev, err := s.big.hub.Apply(a)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if ev.Type == "refresh" && ev.Target == "tasks" {
		s.big.forgetTasks()
	}
	if ev.Type == "refresh" && ev.Target == "calendar" {
		s.big.cal.forget()
	}
	s.log.Info("big screen: voice webhook", "action", a.Action, "displays", s.big.hub.Subscribers())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "event": ev, "displays": s.big.hub.Subscribers()})
}

// handleVoiceTalk is the Talk button's fallback when the page has no
// WebSocket to the assistant: the server asks the AI endpoint to start
// listening.
func (s *Server) handleVoiceTalk(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	b := s.db.Get().BigScreen
	if !b.Enabled || b.AIEndpointURL == "" {
		writeError(w, http.StatusNotFound, "No AI endpoint is set up.")
		return
	}
	if !s.wallAllowed(r, b, true) {
		writeError(w, http.StatusForbidden, wallRefused)
		return
	}
	if !s.big.limit.allow("talk", talkEvery) {
		writeError(w, http.StatusTooManyRequests, "Already asked; one moment…")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), talkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.AIEndpointURL, strings.NewReader(`{"source":"outpost-hub","action":"talk"}`))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "bad AI endpoint")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.big.talk.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			err = fmt.Errorf("it answered %s", resp.Status)
		}
	}
	if err != nil {
		s.log.Warn("big screen: AI endpoint failed", "url", b.AIEndpointURL, "err", err)
		writeError(w, http.StatusBadGateway, "The assistant didn't answer.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Settings (admin) ----------------------------------------------------

// bigScreenSettings is the Admin panel's Big Screen data. Tokens are only
// reported as set or not.
func (s *Server) bigScreenSettings(r *http.Request, cfg config.Config) map[string]any {
	b := cfg.BigScreen
	_, _, shared := bigScreenDonetick(cfg)
	// Each person's token and PIN are only ever reported as set or not.
	members := make([]map[string]any, 0, len(b.Members))
	for _, m := range b.Members {
		members = append(members, map[string]any{
			"id": m.ID, "name": m.Name, "donetick_user_id": m.DonetickUserID, "color": m.Color,
			"donetick_token_set": m.DonetickToken != "", "pin_set": m.HasPIN(),
		})
	}
	res := map[string]any{
		"enabled":                     b.Enabled,
		"title":                       b.Title,
		"default_title":               config.DefaultBigScreenTitle,
		"donetick_url":                b.DonetickURL,
		"donetick_token_set":          b.DonetickToken != "",
		"uses_main_donetick":          shared,
		"main_donetick_configured":    cfg.Addons.DonetickURL != "" && cfg.Addons.DonetickToken != "",
		"members":                     members,
		"max_members":                 config.MaxMembers,
		"voice_ws_url":                b.VoiceWSURL,
		"voice_webhook_token_set":     b.VoiceWebhookToken != "",
		"ai_endpoint_url":             b.AIEndpointURL,
		"beaconcal_url":               b.BeaconCalURL,
		"beaconcal_token_set":         b.BeaconCalToken != "",
		"beaconcal_calendar_id":       b.BeaconCalCalendarID,
		"beaconcal_write_calendar_id": b.BeaconCalWriteCalendarID,
		"immich_url":                  b.ImmichURL,
		"immich_token_set":            b.ImmichToken != "",
		"immich_album":                b.ImmichAlbum,
		"ha_url":                      b.HAURL,
		"ha_token_set":                b.HAToken != "",
		"map_mode":                    firstNonEmpty(b.MapMode, config.MapModeFloorplan),
		"map_config_json":             b.MapConfigJSON,
		"show_calendar":               b.ShowCalendar,
		"show_photos":                 b.ShowPhotos,
		"show_map":                    b.ShowMap,
		"show_timers":                 b.ShowTimers,
		"show_note":                   b.ShowNote,
		"show_unassigned":             b.ShowUnassigned,
		"wall_nets":                   b.WallNets,
		"newspaper_minutes":           b.NewspaperMinutes,
		"your_address_trusted":        wallClientTrusted(r, bigScreenNets(b)),
		"displays":                    s.big.hub.Subscribers(),
	}
	for k, v := range frontSettings(b) {
		res[k] = v
	}
	res["tandoor"] = tandoorStatus(b, s.big.tandoor)
	return res
}

func (s *Server) handleGetBigScreen(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.bigScreenSettings(r, s.db.Get()))
}

// bigScreenInput is a settings save: every field is optional and left
// alone when missing. Tokens: a value sets it, "" removes it.
type bigScreenInput struct {
	Enabled                  *bool          `json:"enabled"`
	Title                    *string        `json:"title"`
	DonetickURL              *string        `json:"donetick_url"`
	DonetickToken            *string        `json:"donetick_token"`
	Members                  *[]memberInput `json:"members"`
	VoiceWSURL               *string        `json:"voice_ws_url"`
	VoiceWebhookToken        *string        `json:"voice_webhook_token"`
	GenerateWebhookToken     bool           `json:"generate_webhook_token"`
	AIEndpointURL            *string        `json:"ai_endpoint_url"`
	BeaconCalURL             *string        `json:"beaconcal_url"`
	BeaconCalToken           *string        `json:"beaconcal_token"`
	BeaconCalCalendarID      *string        `json:"beaconcal_calendar_id"`
	BeaconCalWriteCalendarID *int64         `json:"beaconcal_write_calendar_id"`
	ImmichURL                *string        `json:"immich_url"`
	ImmichToken              *string        `json:"immich_token"`
	ImmichAlbum              *string        `json:"immich_album"`
	HAURL                    *string        `json:"ha_url"`
	HAToken                  *string        `json:"ha_token"`
	MapMode                  *string        `json:"map_mode"`
	MapConfigJSON            *string        `json:"map_config_json"`
	ShowCalendar             *bool          `json:"show_calendar"`
	ShowPhotos               *bool          `json:"show_photos"`
	ShowMap                  *bool          `json:"show_map"`
	ShowTimers               *bool          `json:"show_timers"`
	ShowNote                 *bool          `json:"show_note"`
	ShowUnassigned           *bool          `json:"show_unassigned"`
	WallNets                 *string        `json:"wall_nets"`
	NewspaperMinutes         *int           `json:"newspaper_minutes"`
	frontInput
}

// memberInput is one person as the Admin panel sends them. A token or PIN
// left out keeps the saved one; "" removes it. A PIN is hashed with
// bcrypt here and never stored or sent back.
type memberInput struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	DonetickUserID int64   `json:"donetick_user_id"`
	Color          string  `json:"color"`
	DonetickToken  *string `json:"donetick_token"`
	PIN            *string `json:"pin"`
}

// members turns the Admin panel's roster into config members, keeping
// each saved person's token and PIN unless they were changed.
func membersFrom(in []memberInput, saved []config.Member) ([]config.Member, error) {
	old := map[string]config.Member{}
	for _, m := range saved {
		old[m.ID] = m
	}
	out := make([]config.Member, 0, len(in))
	account := map[int64]string{} // Donetick user id -> who has it
	for _, mi := range in {
		m := config.Member{ID: mi.ID, Name: mi.Name, DonetickUserID: mi.DonetickUserID, Color: mi.Color}
		if who, ok := account[mi.DonetickUserID]; ok && mi.DonetickUserID > 0 {
			return nil, fmt.Errorf("%s and %s have the same Donetick account; each person needs their own", who, strings.TrimSpace(mi.Name))
		}
		account[mi.DonetickUserID] = strings.TrimSpace(mi.Name)
		if prev, ok := old[mi.ID]; ok && mi.ID != "" {
			m.DonetickToken, m.PinHash = prev.DonetickToken, prev.PinHash
		}
		name := strings.TrimSpace(mi.Name)
		if mi.DonetickToken != nil {
			t, err := config.CleanBigScreenSecret(name+"'s Donetick token", *mi.DonetickToken)
			if err != nil {
				return nil, err
			}
			m.DonetickToken = t
		}
		if mi.PIN != nil {
			switch pin := strings.TrimSpace(*mi.PIN); {
			case pin == "":
				m.PinHash = ""
			case !pinPattern.MatchString(pin):
				return nil, fmt.Errorf("%s's PIN must be exactly 4 digits", name)
			default:
				h, err := hashPIN(pin)
				if err != nil {
					return nil, err
				}
				m.PinHash = h
			}
		}
		out = append(out, m)
	}
	return config.CleanMembers(out)
}

// apply cleans in onto b, returning the first problem.
func (in bigScreenInput) apply(b *config.BigScreen) error {
	setURL := func(dst *string, src *string, clean func(string) (string, error)) error {
		if src == nil {
			return nil
		}
		v, err := clean(*src)
		if err == nil {
			*dst = v
		}
		return err
	}
	setSecret := func(dst *string, src *string, what string) error {
		if src == nil {
			return nil
		}
		v, err := config.CleanBigScreenSecret(what, *src)
		if err == nil {
			*dst = v
		}
		return err
	}
	service := func(what string) func(string) (string, error) {
		return func(s string) (string, error) { return config.CleanServiceURL(what, s) }
	}
	if in.Enabled != nil {
		b.Enabled = *in.Enabled
	}
	if in.Title != nil {
		t, err := config.CleanTitle("the title", *in.Title)
		if err != nil {
			return err
		}
		b.Title = t
	}
	for _, f := range []error{
		setURL(&b.DonetickURL, in.DonetickURL, func(s string) (string, error) {
			if strings.TrimSpace(s) == "" {
				return "", nil
			}
			u, err := donetick.NormalizeURL(s)
			if err != nil {
				return "", fmt.Errorf("Donetick address: %v", err)
			}
			return u, nil
		}),
		setSecret(&b.DonetickToken, in.DonetickToken, "the Donetick token"),
		setURL(&b.VoiceWSURL, in.VoiceWSURL, config.CleanVoiceWSURL),
		setSecret(&b.VoiceWebhookToken, in.VoiceWebhookToken, "the webhook token"),
		setURL(&b.AIEndpointURL, in.AIEndpointURL, service("the AI endpoint")),
		setURL(&b.BeaconCalURL, in.BeaconCalURL, func(s string) (string, error) {
			u, err := service("the BeaconCal address")(s)
			if err != nil || u == "" {
				return u, err
			}
			return beaconcal.NormalizeURL(u) // "…/api/v1" is a common paste
		}),
		setSecret(&b.BeaconCalToken, in.BeaconCalToken, "the BeaconCal token"),
		setURL(&b.ImmichURL, in.ImmichURL, func(s string) (string, error) {
			u, err := service("the Immich address")(s)
			if err != nil || u == "" {
				return u, err
			}
			return immich.NormalizeURL(u) // "…/api/" is a common paste
		}),
		setSecret(&b.ImmichToken, in.ImmichToken, "the Immich token"),
		setURL(&b.HAURL, in.HAURL, func(s string) (string, error) {
			u, err := service("the Home Assistant address")(s)
			if err != nil || u == "" {
				return u, err
			}
			return homeassistant.NormalizeURL(u) // "…/api/" is a common paste
		}),
		setSecret(&b.HAToken, in.HAToken, "the Home Assistant token"),
	} {
		if f != nil {
			return f
		}
	}
	if in.VoiceWebhookToken != nil && b.VoiceWebhookToken != "" && len(b.VoiceWebhookToken) < config.MinWebhookTokenLen {
		return fmt.Errorf("the webhook token must be at least %d characters (or generate one)", config.MinWebhookTokenLen)
	}
	if in.Members != nil {
		m, err := membersFrom(*in.Members, b.Members)
		if err != nil {
			return err
		}
		b.Members = m
	}
	if in.BeaconCalCalendarID != nil {
		c, err := config.CleanCalendarIDs(*in.BeaconCalCalendarID)
		if err != nil {
			return err
		}
		b.BeaconCalCalendarID = c
	}
	if in.BeaconCalWriteCalendarID != nil {
		if *in.BeaconCalWriteCalendarID < 0 {
			return badInput{errors.New("pick a BeaconCal calendar for new events, or none")}
		}
		b.BeaconCalWriteCalendarID = *in.BeaconCalWriteCalendarID
	}
	if in.ImmichAlbum != nil {
		a, err := config.CleanTitle("the Immich album", *in.ImmichAlbum)
		if err != nil {
			return err
		}
		b.ImmichAlbum = a
	}
	if in.MapMode != nil {
		switch m := strings.TrimSpace(*in.MapMode); m {
		case "", config.MapModeFloorplan, config.MapModeTiles:
			b.MapMode = m
		default:
			return fmt.Errorf("the map mode must be %q or %q", config.MapModeFloorplan, config.MapModeTiles)
		}
	}
	if in.MapConfigJSON != nil {
		v := strings.TrimSpace(*in.MapConfigJSON)
		if err := config.ValidMapConfig(v); err != nil {
			return err
		}
		b.MapConfigJSON = v
	}
	if in.WallNets != nil {
		n, err := config.CleanWallNets(*in.WallNets)
		if err != nil {
			return err
		}
		b.WallNets = n
	}
	if in.NewspaperMinutes != nil {
		if *in.NewspaperMinutes < 0 || *in.NewspaperMinutes > config.MaxNewspaperMinutes {
			return fmt.Errorf("the newspaper starts after 0 to %d minutes (0 turns it off)", config.MaxNewspaperMinutes)
		}
		b.NewspaperMinutes = *in.NewspaperMinutes
	}
	for _, f := range []struct {
		dst *bool
		src *bool
	}{{&b.ShowCalendar, in.ShowCalendar}, {&b.ShowPhotos, in.ShowPhotos}, {&b.ShowMap, in.ShowMap}, {&b.ShowTimers, in.ShowTimers}, {&b.ShowNote, in.ShowNote}, {&b.ShowUnassigned, in.ShowUnassigned}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	return in.frontInput.apply(b)
}

// badInput marks a save's validation failure (400, not 500).
type badInput struct{ error }

// newWebhookToken is 32 random bytes, URL-safe.
func newWebhookToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "obs_" + base64.RawURLEncoding.EncodeToString(b)
}

// handleSaveBigScreen saves a bigScreenInput. With generate_webhook_token
// it makes a new webhook token, returned once as new_webhook_token.
func (s *Server) handleSaveBigScreen(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var in bigScreenInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBigScreenBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if in.GenerateWebhookToken && in.VoiceWebhookToken != nil {
		writeError(w, http.StatusBadRequest, "Either set a webhook token or generate one, not both.")
		return
	}
	newToken := ""
	if in.GenerateWebhookToken {
		newToken = newWebhookToken()
		in.VoiceWebhookToken = &newToken
	}
	var prev string
	var err error
	for attempt := 0; ; attempt++ {
		prev = s.db.Version()
		err = s.db.Update(r.Context(), prev, func(c *config.Config) error {
			if err := in.apply(&c.BigScreen); err != nil {
				return badInput{err}
			}
			if err := c.Validate(); err != nil {
				return badInput{errors.New(strings.TrimPrefix(err.Error(), "big screen: "))}
			}
			return nil
		})
		if !errors.Is(err, store.ErrConflict) || attempt == 1 {
			break
		}
	}
	var bad badInput
	if errors.As(err, &bad) {
		writeError(w, http.StatusBadRequest, capitalize(bad.Error())+".")
		return
	}
	if err != nil {
		s.log.Error("save big screen", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the Big Screen settings: "+err.Error())
		return
	}
	cfg := s.db.Get()
	s.log.Info("big screen settings changed", "settings", cfg.BigScreen.String())
	res := s.bigScreenSettings(r, cfg)
	if newToken != "" {
		res["new_webhook_token"] = newToken // shown once, in the Admin panel
	}
	s.big.photo.forget()
	s.big.cal.forget()
	s.big.tandoor.nudge() // a new Tandoor address or token pulls soon
	// Check Donetick now, so the Admin panel can say whether it works.
	s.big.forgetTasks()
	if base, _, _ := bigScreenDonetick(cfg); cfg.BigScreen.Enabled && base != "" {
		if checks := s.checkMemberTokens(r.Context(), base, cfg.BigScreen.Members); len(checks) > 0 {
			res["member_checks"] = checks
		}
	}
	if base, token, _ := bigScreenDonetick(cfg); cfg.BigScreen.Enabled && base != "" && token != "" {
		_, total, err := s.big.tasks.Check(r.Context(), base, token)
		check := map[string]any{"ok": err == nil}
		if err != nil {
			check["error"] = err.Error()
		} else {
			check["tasks"] = total
			s.big.board.Forget()
			board := s.big.board.Get(r.Context(), base, token)
			check["members_ok"], check["history_ok"] = board.MembersErr == nil, board.DoneErr == nil
			if board.MembersErr != nil {
				check["members_error"] = board.MembersErr.Error()
			} else {
				check["members"] = len(board.Members)
			}
			if board.DoneErr != nil {
				check["history_error"] = board.DoneErr.Error()
			}
		}
		res["donetick_check"] = check
	}
	if c := s.checkBeaconCalWrites(r.Context(), cfg.BigScreen); c != nil {
		res["beaconcal_check"] = c
	}
	if c := s.haCheck(r.Context(), cfg.BigScreen); c != nil {
		res["ha_check"] = c
	}
	if !cfg.BigScreen.Enabled {
		// Close open displays' streams: the page now says it's off.
		_, _ = s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "page"})
	} else {
		// The front page's words may have changed.
		_, _ = s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "front"})
	}
	res["previous_version"] = prev
	res["version"] = s.db.Version()
	writeJSON(w, http.StatusOK, res)
}

// checkMemberTokens asks Donetick with each person's own token, so the
// Admin panel can say whose works.
func (s *Server) checkMemberTokens(ctx context.Context, base string, members []config.Member) []map[string]any {
	var out []map[string]any
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, m := range members {
		if m.DonetickToken == "" {
			continue
		}
		wg.Add(1)
		go func(m config.Member) {
			defer wg.Done()
			_, total, err := s.big.cacheFor(base, m.DonetickToken).Check(ctx, base, m.DonetickToken)
			c := map[string]any{"id": m.ID, "name": m.Name, "ok": err == nil}
			if err != nil {
				c["error"] = err.Error()
			} else {
				c["tasks"] = total
			}
			mu.Lock()
			out = append(out, c)
			mu.Unlock()
		}(m)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	return out
}
