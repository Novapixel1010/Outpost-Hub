package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/bigscreen"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/donetick"
)

// Each person's Donetick list and completions use their own token; the
// household token (optional) only reads. Ticking a chore off, or adding an
// event, asks for the person's 4-digit PIN, checked here against its
// bcrypt hash: three wrong tries rest the pad for pinLockout.
const (
	pinTries   = 3
	pinLockout = 10 * time.Second
	// pinCost is bcrypt's cost for PIN hashes.
	pinCost = bcrypt.DefaultCost
)

var pinPattern = regexp.MustCompile(`^[0-9]{4}$`)

// hashPIN returns the bcrypt hash of a 4-digit PIN.
func hashPIN(pin string) (string, error) {
	if !pinPattern.MatchString(pin) {
		return "", errors.New("a PIN is 4 digits, 0000 to 9999")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pin), pinCost)
	return string(h), err
}

// pinGuard counts wrong PINs per person and rests the pad after pinTries.
type pinGuard struct {
	mu  sync.Mutex
	m   map[string]*pinState
	now func() time.Time
}

type pinState struct {
	fails int
	until time.Time
}

// pinResult is a PIN check's outcome.
type pinResult struct {
	OK    bool
	Left  int           // tries left before the pad rests (wrong PIN)
	Retry time.Duration // > 0: resting, try again after this long
}

// check compares pin with m's hash, counting wrong ones. The lock is held
// through the bcrypt comparison so tries can't race past the limit.
func (g *pinGuard) check(m config.Member, pin string) pinResult {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now
	if g.now != nil {
		now = g.now
	}
	if g.m == nil {
		g.m = map[string]*pinState{}
	}
	st := g.m[m.ID]
	if st == nil {
		st = &pinState{}
		g.m[m.ID] = st
	}
	if t := now(); t.Before(st.until) {
		return pinResult{Retry: st.until.Sub(t)}
	}
	if m.PinHash != "" && pinPattern.MatchString(pin) && bcrypt.CompareHashAndPassword([]byte(m.PinHash), []byte(pin)) == nil {
		delete(g.m, m.ID)
		return pinResult{OK: true}
	}
	st.fails++
	if st.fails >= pinTries {
		st.fails, st.until = 0, now().Add(pinLockout)
		return pinResult{Retry: pinLockout}
	}
	return pinResult{Left: pinTries - st.fails}
}

// writePinRefusal answers a failed PIN check: 429 while the pad rests,
// 403 for a wrong PIN.
func writePinRefusal(w http.ResponseWriter, res pinResult) {
	if res.Retry > 0 {
		secs := int(math.Ceil(res.Retry.Seconds()))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error": fmt.Sprintf("Too many wrong PINs. Try again in %ds.", secs), "code": "locked", "retry_in": secs,
		})
		return
	}
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error": "That PIN isn't right.", "code": "wrong_pin", "attempts_left": res.Left,
	})
}

// memberByID finds a roster member.
func memberByID(b config.BigScreen, id string) (config.Member, bool) {
	for _, m := range b.Members {
		if m.ID == id {
			return m, true
		}
	}
	return config.Member{}, false
}

// verifyPIN runs the checks every PIN-gated request shares, answering
// and returning false when one fails.
func (s *Server) verifyPIN(w http.ResponseWriter, b config.BigScreen, memberID, pin string) (config.Member, bool) {
	m, ok := memberByID(b, memberID)
	if !ok {
		writeError(w, http.StatusNotFound, "There's no one with that id on the roster.")
		return m, false
	}
	if !m.HasPIN() {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": m.Name + " doesn't have a PIN yet. Set one in Admin → Big Screen → General & Roster.", "code": "no_pin",
		})
		return m, false
	}
	if !pinPattern.MatchString(pin) {
		writeError(w, http.StatusBadRequest, "A PIN is 4 digits.")
		return m, false
	}
	if res := s.big.pins.check(m, pin); !res.OK {
		if res.Retry > 0 {
			s.log.Warn("big screen: PIN pad resting after wrong PINs", "member", m.ID)
		}
		writePinRefusal(w, res)
		return m, false
	}
	return m, true
}

// wallJSON is the start of every JSON POST from the wall display: the
// same origin, JSON, the Big Screen on and the device trusted. It decodes
// the body into v (unknown fields refused).
func (s *Server) wallJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) (config.Config, bool) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return config.Config{}, false
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return config.Config{}, false
	}
	cfg := s.db.Get()
	if !cfg.BigScreen.Enabled {
		writeError(w, http.StatusNotFound, "The Big Screen is turned off.")
		return cfg, false
	}
	if !s.wallAllowed(r, cfg.BigScreen, true) {
		writeError(w, http.StatusForbidden, wallRefused)
		return cfg, false
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return cfg, false
	}
	return cfg, true
}

// handleBigScreenPIN checks a PIN on its own (the Add Event flow's first
// step), counting wrong ones like every other PIN check.
func (s *Server) handleBigScreenPIN(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Member string `json:"member_id"`
		PIN    string `json:"pin"`
	}
	cfg, ok := s.wallJSON(w, r, 1<<10, &in)
	if !ok {
		return
	}
	if _, ok := s.verifyPIN(w, cfg.BigScreen, in.Member, in.PIN); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- Per-person task lists ----------------------------------------------

// cacheFor returns the task cache for one address and token.
func (b *bigScreen) cacheFor(base, token string) *donetick.Cache {
	key := sha256.Sum256([]byte(base + "\x00" + token))
	b.cachesMu.Lock()
	defer b.cachesMu.Unlock()
	if b.caches == nil || len(b.caches) > 4*config.MaxMembers {
		b.caches = map[[32]byte]*donetick.Cache{}
	}
	c := b.caches[key]
	if c == nil {
		c = donetick.NewCache(b.tasks.Client)
		c.Limit, c.MaxAge, c.OnError = b.tasks.Limit, b.tasks.MaxAge, b.tasks.OnError
		b.caches[key] = c
	}
	return c
}

// forgetTasks drops every cached list and board (after a completion).
func (b *bigScreen) forgetTasks() {
	b.cachesMu.Lock()
	for _, c := range b.caches {
		c.Forget()
	}
	b.cachesMu.Unlock()
	b.tasks.Forget()
	b.board.Forget()
}

// taskList is one token's answer.
type taskList struct {
	member string // roster id; "" for the household token
	tasks  []donetick.Task
	err    error
	ok     bool
}

// familyTasks asks Donetick with every person's token (and the household
// token, when there is one) at once.
func (s *Server) familyTasks(ctx context.Context, base, household string, members []config.Member) []taskList {
	var lists []taskList
	if household != "" {
		lists = append(lists, taskList{})
	}
	for _, m := range members {
		if m.DonetickToken != "" {
			lists = append(lists, taskList{member: m.ID})
		}
	}
	tokens := map[string]string{"": household}
	for _, m := range members {
		tokens[m.ID] = m.DonetickToken
	}
	var wg sync.WaitGroup
	for i := range lists {
		wg.Add(1)
		go func(l *taskList) {
			defer wg.Done()
			l.tasks, l.err, l.ok = s.big.cacheFor(base, tokens[l.member]).Top(ctx, base, tokens[l.member], bigScreenTaskWait)
		}(&lists[i])
	}
	wg.Wait()
	return lists
}

// bigScreenTask is one chore on the wall.
type bigScreenTask struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Due      string `json:"due,omitempty"` // RFC 3339
	DueLabel string `json:"due_label,omitempty"`
	Overdue  bool   `json:"overdue"`
	Priority int    `json:"priority,omitempty"`
	// Who is the roster member it's assigned to ("" when no one is, or
	// they aren't on the roster), with their id and colour.
	Who      string `json:"who,omitempty"`
	WhoID    string `json:"who_id,omitempty"`
	WhoColor string `json:"who_color,omitempty"`
	// Members are the roster ids who can tick it off (with their PIN): the
	// people it's assigned to in Donetick, or everyone when no one is.
	Members []string `json:"members"`
}

// handleBigScreenTasks lists Donetick tasks for ?member= (a roster id, or
// "all"/nothing for everyone). status is "ok", "unconfigured" (no token
// at all), "no_token" (the person has none), "loading" or "error"; error
// details are only for the signed-in admin.
func (s *Server) handleBigScreenTasks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cfg := s.db.Get()
	b := cfg.BigScreen
	if !b.Enabled {
		writeError(w, http.StatusNotFound, "The Big Screen is turned off.")
		return
	}
	if !s.wallAllowed(r, b, true) {
		writeError(w, http.StatusForbidden, wallRefused)
		return
	}
	var member *config.Member
	if id := r.URL.Query().Get("member"); id != "" && id != "all" {
		m, ok := memberByID(b, id)
		if !ok {
			writeError(w, http.StatusNotFound, "There's no one with that id on the roster.")
			return
		}
		member = &m
	}
	admin := s.auth.Authenticated(r)
	res := map[string]any{"member": "all", "tasks": []bigScreenTask{}}
	if member != nil {
		res["member"] = member.ID
	}
	base, household, _ := bigScreenDonetick(cfg)
	lists := s.familyTasks(r.Context(), base, household, b.Members)
	if base == "" || len(lists) == 0 {
		res["status"] = "unconfigured"
		writeJSON(w, http.StatusOK, res)
		return
	}

	// Everyone's chores: the union of what each token sees.
	byID := map[int64]donetick.Task{}
	var errs []string
	good, waiting := 0, 0
	var own *taskList
	for i := range lists {
		l := &lists[i]
		if member != nil && l.member == member.ID {
			own = l
		}
		switch {
		case l.err != nil:
			who := "the household token"
			if m, ok := memberByID(b, l.member); ok {
				who = m.Name + "'s token"
			}
			errs = append(errs, who+": "+l.err.Error())
			continue
		case !l.ok:
			waiting++
			continue
		}
		good++
		for _, t := range l.tasks {
			if b.ShowUnassigned || !unassigned(t) {
				byID[t.ID] = t
			}
		}
	}
	if admin && len(errs) > 0 {
		res["error"] = strings.Join(errs, "; ")
	}
	if good == 0 {
		if waiting > 0 {
			res["status"] = "loading"
		} else {
			res["status"] = "error"
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	all := make([]donetick.Task, 0, len(byID))
	for _, t := range byID {
		all = append(all, t)
	}

	// The people board's circle data: the household token when there is
	// one, else the first person's own token (it only reads).
	boardToken := household
	if boardToken == "" {
		for _, m := range b.Members {
			if m.DonetickToken != "" {
				boardToken = m.DonetickToken
				break
			}
		}
	}
	now := time.Now()
	board := s.big.board.Get(r.Context(), base, boardToken)
	res["people"] = bigScreenPeople(b.Members, all, board, now)
	res["done_today"] = len(board.Done)
	if admin {
		var notes []string
		if board.MembersErr != nil {
			notes = append(notes, "points: "+board.MembersErr.Error()+" (Donetick needs a Plus account for this)")
		}
		if board.DoneErr != nil {
			notes = append(notes, "done today: "+board.DoneErr.Error())
		}
		if len(notes) > 0 {
			res["board_error"] = strings.Join(notes, "; ")
		}
	}

	// One person's list comes from their own token only.
	picked := all
	if member != nil {
		switch {
		case member.DonetickToken == "":
			res["status"] = "no_token"
			res["message"] = member.Name + " doesn't have a Donetick token yet. Add one in Admin → Big Screen → General & Roster."
			writeJSON(w, http.StatusOK, res)
			return
		case own == nil || own.err != nil:
			res["status"] = "error"
			writeJSON(w, http.StatusOK, res)
			return
		case !own.ok:
			res["status"] = "loading"
			writeJSON(w, http.StatusOK, res)
			return
		}
		picked = nil
		for _, t := range own.tasks {
			if onListOf(t, member.DonetickUserID, b.ShowUnassigned) {
				picked = append(picked, t)
			}
		}
	}
	who := map[int64]config.Member{}
	for _, m := range b.Members {
		if m.DonetickUserID > 0 {
			who[m.DonetickUserID] = m
		}
	}
	// Soonest first: overdue chores at the top, undated ones last.
	sort.SliceStable(picked, func(i, j int) bool {
		a, b := picked[i], picked[j]
		if a.Due.IsZero() != b.Due.IsZero() {
			return !a.Due.IsZero()
		}
		if !a.Due.Equal(b.Due) {
			return a.Due.Before(b.Due)
		}
		return a.ID < b.ID
	})
	res["total"] = len(picked)
	if len(picked) > bigScreenTasksShown {
		picked = picked[:bigScreenTasksShown]
	}
	out := make([]bigScreenTask, 0, len(picked))
	for _, t := range picked {
		it := bigScreenTask{ID: t.ID, Name: t.Name, Priority: t.Priority, Members: whoCan(t, b.Members)}
		if !t.Due.IsZero() {
			due := t.Due.In(now.Location())
			it.Due, it.Overdue, it.DueLabel = due.Format(time.RFC3339), due.Before(now), dueLabel(due, now)
		}
		if m, ok := who[t.AssignedTo]; ok && t.AssignedTo != 0 {
			it.Who, it.WhoID, it.WhoColor = m.Name, m.ID, m.Color
		}
		out = append(out, it)
	}
	res["status"], res["tasks"] = "ok", out
	writeJSON(w, http.StatusOK, res)
}

// handleBigScreenComplete ticks a chore off from the wall:
// {"member_id", "chore_id", "pin"}. The PIN is checked first (three wrong
// ones rest the pad), then the chore must be assigned to that person in
// Donetick (or to no one), and Donetick is told with that person's token,
// so it credits them.
func (s *Server) handleBigScreenComplete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Member string `json:"member_id"`
		Chore  int64  `json:"chore_id"`
		PIN    string `json:"pin"`
	}
	cfg, ok := s.wallJSON(w, r, 1<<10, &in)
	if !ok {
		return
	}
	if in.Chore <= 0 {
		writeError(w, http.StatusBadRequest, "That isn't a task id.")
		return
	}
	base, _, _ := bigScreenDonetick(cfg)
	if base == "" {
		writeError(w, http.StatusConflict, "Donetick isn't set up for the Big Screen.")
		return
	}
	m, ok := memberByID(cfg.BigScreen, in.Member)
	if ok && m.DonetickToken == "" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": m.Name + " doesn't have a Donetick token yet. Add one in Admin → Big Screen → General & Roster.", "code": "no_token",
		})
		return
	}
	if m, ok = s.verifyPIN(w, cfg.BigScreen, in.Member, in.PIN); !ok {
		return
	}
	chore, found := s.findChore(r.Context(), cfg, base, m, in.Chore)
	if !found {
		writeError(w, http.StatusNotFound, "That task isn't on Donetick's list any more.")
		return
	}
	if !mayComplete(chore, m) {
		writeError(w, http.StatusForbidden, "That task is assigned to someone else in Donetick.")
		return
	}
	if !s.big.limit.allow("complete "+auth.ClientKey(r), completeGap) {
		writeError(w, http.StatusTooManyRequests, "One moment…")
		return
	}
	// No completedBy: the token's own account is the one credited.
	if err := donetick.Complete(r.Context(), s.big.tasks.Client, base, m.DonetickToken, in.Chore, 0); err != nil {
		s.log.Warn("big screen: couldn't complete a task", "url", base, "task", in.Chore, "member", m.ID, "err", err)
		var refused *donetick.RefusedError
		if errors.As(err, &refused) {
			writeError(w, http.StatusConflict, refused.Friendly(m.Name))
			return
		}
		msg := "Donetick didn't take that. Try again in a moment."
		if s.auth.Authenticated(r) {
			msg += " (" + err.Error() + ")"
		}
		writeError(w, http.StatusBadGateway, msg)
		return
	}
	s.log.Info("big screen: task completed", "task", in.Chore, "member", m.ID)
	s.big.forgetTasks()
	// Other displays reload their list too.
	_, _ = s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "tasks"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": in.Chore, "member": m.ID})
}

// findChore looks the chore up in m's own list first, then in what the
// other tokens see.
func (s *Server) findChore(ctx context.Context, cfg config.Config, base string, m config.Member, id int64) (donetick.Task, bool) {
	if tasks, _, ok := s.big.cacheFor(base, m.DonetickToken).Top(ctx, base, m.DonetickToken, bigScreenTaskWait); ok {
		for _, t := range tasks {
			if t.ID == id {
				return t, true
			}
		}
	}
	_, household, _ := bigScreenDonetick(cfg)
	for _, l := range s.familyTasks(ctx, base, household, cfg.BigScreen.Members) {
		for _, t := range l.tasks {
			if t.ID == id {
				return t, true
			}
		}
	}
	return donetick.Task{}, false
}

// handleDonetickMembers lists the Donetick circle's members for the roster's
// account picker (signed-in admin only): {"donetick_url", "donetick_token"}
// as typed in the Admin panel, either blank for the saved ones. Only ids and
// names come back; no token does.
func (s *Server) handleDonetickMembers(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL   string `json:"donetick_url"`
		Token string `json:"donetick_token"`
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
	cfg := s.db.Get()
	savedBase, savedToken, _ := bigScreenDonetick(cfg)
	raw := strings.TrimSpace(in.URL)
	if raw == "" {
		raw = savedBase
	}
	if raw == "" {
		writeError(w, http.StatusBadRequest, "Set the Donetick address first (Donetick tab).")
		return
	}
	base, err := donetick.NormalizeURL(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Donetick address: "+err.Error())
		return
	}
	// Any token reads the circle: the typed one, the household one, or
	// the first person's own.
	token := strings.TrimSpace(in.Token)
	if token == "" {
		token = savedToken
	}
	for _, m := range cfg.BigScreen.Members {
		if token != "" {
			break
		}
		token = m.DonetickToken
	}
	if token == "" {
		writeError(w, http.StatusBadRequest, "Add a Donetick token first (the household token, or someone's own), then load the accounts.")
		return
	}
	list, err := donetick.Members(r.Context(), s.big.tasks.Client, base, token)
	if err != nil {
		msg := capitalize(err.Error()) + "."
		if errors.Is(err, donetick.ErrUnauthorized) {
			msg = "Donetick wouldn't list the circle's members for that token. Listing them needs a Donetick Plus account; without one, type each person's user id instead."
		}
		writeError(w, http.StatusBadGateway, msg)
		return
	}
	type account struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	out := make([]account, 0, len(list))
	for _, m := range list {
		out = append(out, account{ID: m.ID, Name: m.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": out})
}
