package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/bigscreen"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/immich"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// The Big Screen's own timers (started from its timer sheet), The Note,
// and the picture of the day from Immich.

const (
	maxNoteBody   = 256 << 10
	timerGap      = 700 * time.Millisecond
	photoRetry    = 5 * time.Minute
	photoMetaWait = 10 * time.Second
)

// wallPost checks a write from the wall display: same origin, JSON, the
// Big Screen on, and a trusted network (or the signed-in admin).
func (s *Server) wallPost(w http.ResponseWriter, r *http.Request) (config.BigScreen, bool) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return config.BigScreen{}, false
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return config.BigScreen{}, false
	}
	return s.wallGet(w, r)
}

// wallGet checks a read from the wall display: the Big Screen on, and a
// trusted network (or the signed-in admin).
func (s *Server) wallGet(w http.ResponseWriter, r *http.Request) (config.BigScreen, bool) {
	b := s.db.Get().BigScreen
	if !b.Enabled {
		writeError(w, http.StatusNotFound, "The Big Screen is turned off.")
		return b, false
	}
	if !s.wallAllowed(r, b, true) {
		writeError(w, http.StatusForbidden, wallRefused)
		return b, false
	}
	return b, true
}

// --- Timers ----------------------------------------------------------------

// handleBigScreenTimerStart starts a timer from the wall's timer sheet:
// {"seconds": 600, "label": "Dinner"}.
func (s *Server) handleBigScreenTimerStart(w http.ResponseWriter, r *http.Request) {
	b, ok := s.wallPost(w, r)
	if !ok {
		return
	}
	if !b.ShowTimers {
		writeError(w, http.StatusNotFound, "Timers are turned off for the Big Screen.")
		return
	}
	var in struct {
		Seconds float64 `json:"seconds"`
		Label   string  `json:"label"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if !s.big.limit.allow("timer "+auth.ClientKey(r), timerGap) {
		writeError(w, http.StatusTooManyRequests, "One moment…")
		return
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = "Timer"
	}
	ev, err := s.big.hub.Apply(bigscreen.Action{Action: "start_timer", Seconds: in.Seconds, Label: label})
	if err != nil {
		writeError(w, http.StatusBadRequest, capitalize(strings.TrimPrefix(err.Error(), "invalid action: "))+".")
		return
	}
	s.log.Info("big screen: timer started on the wall", "seconds", int(in.Seconds))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "timers": ev.Timers})
}

// handleBigScreenTimerCancel cancels one timer by id.
func (s *Server) handleBigScreenTimerCancel(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.wallPost(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	known := false
	for _, t := range s.big.hub.Timers() {
		known = known || t.ID == id
	}
	if !known {
		writeError(w, http.StatusNotFound, "That timer has finished already.")
		return
	}
	ev, err := s.big.hub.Apply(bigscreen.Action{Action: "cancel_timer", ID: id})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "timers": ev.Timers})
}

// --- The Note ----------------------------------------------------------------

func noteJSON(n store.NoteRow) map[string]any {
	res := map[string]any{"strokes": bigscreen.ParseStrokes(n.Strokes), "rev": n.Rev}
	if !n.UpdatedAt.IsZero() {
		res["updated_at"] = n.UpdatedAt.Format(time.RFC3339)
	}
	return res
}

// handleBigScreenNote returns The Note.
func (s *Server) handleBigScreenNote(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b, ok := s.wallGet(w, r)
	if !ok {
		return
	}
	if !b.ShowNote {
		writeError(w, http.StatusNotFound, "The Note is turned off.")
		return
	}
	n, err := s.db.Note(r.Context())
	if err != nil {
		s.log.Error("big screen: read the note", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't read the note.")
		return
	}
	writeJSON(w, http.StatusOK, noteJSON(n))
}

// handleBigScreenNoteEdit applies one change from the wall: a line, an
// undo, a clear or bringing a clear back (see bigscreen.NoteOp).
func (s *Server) handleBigScreenNoteEdit(w http.ResponseWriter, r *http.Request) {
	b, ok := s.wallPost(w, r)
	if !ok {
		return
	}
	if !b.ShowNote {
		writeError(w, http.StatusNotFound, "The Note is turned off.")
		return
	}
	var op bigscreen.NoteOp
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxNoteBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&op); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	n, err := s.db.UpdateNote(r.Context(), func(n *store.NoteRow) (bool, error) {
		strokes, cleared, changed, err := bigscreen.ApplyNote(n.Strokes, n.Cleared, op, time.Now())
		if err != nil || !changed {
			return false, err
		}
		n.Strokes, n.Cleared = strokes, cleared
		return true, nil
	})
	switch {
	case errors.Is(err, bigscreen.ErrNoteFull):
		writeError(w, http.StatusRequestEntityTooLarge, capitalize(err.Error())+".")
		return
	case errors.Is(err, bigscreen.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		s.log.Error("big screen: save the note", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the note.")
		return
	}
	s.big.hub.NoteChanged(n.Rev)
	writeJSON(w, http.StatusOK, noteJSON(n))
}

// --- The picture of the day (Immich) --------------------------------------------

// photoOfDay keeps the day's photo from the chosen Immich album.
type photoOfDay struct {
	client *http.Client

	mu    sync.Mutex
	key   [32]byte
	photo immich.Photo
	img   immich.Image
	err   error
	at    time.Time
}

func newPhotoOfDay() *photoOfDay {
	return &photoOfDay{client: &http.Client{Timeout: immich.Timeout}}
}

// immichClient returns the client for the saved Immich settings, or false
// when they're incomplete.
func (p *photoOfDay) immichClient(b config.BigScreen) (immich.Client, bool) {
	base, err := immich.NormalizeURL(b.ImmichURL)
	if err != nil || b.ImmichToken == "" || b.ImmichAlbum == "" {
		return immich.Client{}, false
	}
	return immich.Client{HTTP: p.client, Base: base, Key: b.ImmichToken}, true
}

// get returns today's photo, asking Immich at most once a day (after a
// failure, again after photoRetry).
func (p *photoOfDay) get(ctx context.Context, c immich.Client, album string, now time.Time) (immich.Photo, immich.Image, error) {
	day := now.Format("2006-01-02")
	key := sha256.Sum256([]byte(c.Base + "\x00" + c.Key + "\x00" + album + "\x00" + day))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.key == key && (p.err == nil || now.Sub(p.at) < photoRetry) {
		return p.photo, p.img, p.err
	}
	photos, err := c.Photos(ctx, album)
	var photo immich.Photo
	var img immich.Image
	if err == nil {
		// A photo from this day in an earlier year, else the day's pick.
		var ok bool
		if photo, ok = immich.Memory(photos, album, now); !ok {
			photo = immich.OfTheDay(photos, album, day)
		}
		img, err = c.Preview(ctx, photo.ID)
	}
	if ctx.Err() != nil {
		return photo, img, err // the page went away: don't remember it
	}
	p.key, p.photo, p.img, p.err, p.at = key, photo, img, err, now
	return photo, img, err
}

func (p *photoOfDay) forget() {
	p.mu.Lock()
	p.key = [32]byte{}
	p.mu.Unlock()
}

// handleBigScreenPhoto says what today's photo is: {"status": "ok",
// "url", "taken", "place"}, "unconfigured" or "error" (with the reason
// for the signed-in admin only).
func (s *Server) handleBigScreenPhoto(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b, ok := s.wallGet(w, r)
	if !ok {
		return
	}
	c, ok := s.big.photo.immichClient(b)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"status": "unconfigured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), photoMetaWait)
	defer cancel()
	now := time.Now()
	photo, _, err := s.big.photo.get(ctx, c, b.ImmichAlbum, now)
	if err != nil {
		s.log.Warn("big screen: picture of the day", "url", c.Base, "err", err)
		res := map[string]any{"status": "error"}
		if s.auth.Authenticated(r) {
			res["error"] = err.Error()
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	res := map[string]any{"status": "ok", "url": "/api/big-screen/photo/image?day=" + now.Format("2006-01-02")}
	if !photo.Taken.IsZero() {
		res["taken"] = photo.Taken.Format("2006-01-02")
	}
	if photo.Place != "" {
		res["place"] = photo.Place
	}
	if n := immich.YearsAgo(photo, now); n > 0 {
		res["years_ago"] = n
	}
	writeJSON(w, http.StatusOK, res)
}

// handleBigScreenPhotoImage serves today's photo (Immich's preview size).
func (s *Server) handleBigScreenPhotoImage(w http.ResponseWriter, r *http.Request) {
	b, ok := s.wallGet(w, r)
	if !ok {
		return
	}
	c, ok := s.big.photo.immichClient(b)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), photoMetaWait)
	defer cancel()
	_, img, err := s.big.photo.get(ctx, c, b.ImmichAlbum, time.Now())
	if err != nil {
		http.Error(w, "No picture today.", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", img.ContentType)
	h.Set("Content-Length", fmt.Sprint(len(img.Bytes)))
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(img.Bytes)
}

// handleImmichAlbums lists Immich's albums for the Admin panel's album
// menu, with the address and key typed in the form (a blank key uses
// the saved one). Admin session only.
func (s *Server) handleImmichAlbums(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var in struct {
		URL   string `json:"immich_url"`
		Token string `json:"immich_token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	saved := s.db.Get().BigScreen
	if strings.TrimSpace(in.URL) == "" {
		in.URL = saved.ImmichURL
	}
	if in.Token == "" {
		in.Token = saved.ImmichToken
	}
	base, err := immich.NormalizeURL(in.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	if in.Token == "" {
		writeError(w, http.StatusBadRequest, "Enter Immich's API key first.")
		return
	}
	albums, err := immich.Client{HTTP: s.big.photo.client, Base: base, Key: in.Token}.Albums(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, capitalize(err.Error())+".")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums})
}
