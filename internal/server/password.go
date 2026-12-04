package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// SetPasswordSource tells the server where the admin password comes from.
// source returns a description such as "the OUTPOST_ADMIN_PASSWORD_HASH
// environment variable" when it is set outside the app, or "" when it is
// kept in the dashboard database. Only then can it be created on first
// start and changed in the Admin panel.
func (s *Server) SetPasswordSource(source func() string) { s.pwSource = source }

func (s *Server) passwordSource() string {
	if s.pwSource == nil {
		return "the server's configuration"
	}
	return s.pwSource()
}

// setupRequired reports whether the first-run "create a password" screen
// applies: the password belongs in the database and none is set yet.
func (s *Server) setupRequired() bool {
	return s.passwordSource() == "" && s.db.AdminHash() == ""
}

// checkNewPassword validates a password chosen in the browser.
func checkNewPassword(pw string) error {
	switch {
	case utf8.RuneCountInString(pw) < auth.MinNewPasswordLen:
		return fmt.Errorf("Use at least %d characters.", auth.MinNewPasswordLen)
	case len(pw) > auth.MaxPasswordBytes:
		return fmt.Errorf("That password is too long (at most %d bytes).", auth.MaxPasswordBytes)
	}
	return nil
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

// handleSetup creates the admin password on first start and signs the
// caller in. Whoever does this first becomes the admin; once a password
// exists it is refused.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if !s.setupRequired() {
		writeError(w, http.StatusConflict, "An admin password has already been set. Sign in instead.")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if err := checkNewPassword(body.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err == nil {
		err = s.db.SetupAdmin(r.Context(), hash)
	}
	switch {
	case errors.Is(err, store.ErrAdminExists):
		writeError(w, http.StatusConflict, "An admin password has already been set. Sign in instead.")
		return
	case err != nil:
		s.log.Error("create admin password", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the password: "+err.Error())
		return
	}
	s.log.Info("admin password created in the browser", "client", auth.ClientKey(r))
	s.signInAfterPasswordSet(w, r, body.Password)
}

// handleChangePassword replaces the admin password. It needs the current
// one, and signs out every other session.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if src := s.passwordSource(); src != "" {
		writeError(w, http.StatusConflict, "The password is set by "+src+", so change it there.")
		return
	}
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	var tooMany *auth.TooManyAttemptsError
	switch err := s.auth.Check(body.Current, auth.ClientKey(r)); {
	case errors.As(err, &tooMany):
		secs := int(tooMany.RetryAfter.Seconds() + 0.999)
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("Too many wrong passwords. Try again in %d seconds.", secs))
		return
	case err != nil:
		s.log.Warn("password change with a wrong current password", "client", auth.ClientKey(r))
		// Not 401: the session is fine, only the typed password is wrong.
		writeError(w, http.StatusBadRequest, "The current password isn't right.")
		return
	}
	if err := checkNewPassword(body.New); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(body.New)
	if err == nil {
		err = s.db.SetAdminHash(r.Context(), hash)
	}
	if err != nil {
		s.log.Error("change admin password", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the password: "+err.Error())
		return
	}
	s.log.Info("admin password changed; other sessions signed out", "client", auth.ClientKey(r))
	s.signInAfterPasswordSet(w, r, body.New)
}

// signInAfterPasswordSet starts a session with the password just set (a
// new password ends every earlier session, this one included).
func (s *Server) signInAfterPasswordSet(w http.ResponseWriter, r *http.Request, pw string) {
	token, expires, err := s.auth.Login(pw, auth.ClientKey(r))
	if err != nil {
		s.log.Error("sign in after setting the password", "err", err)
		writeJSON(w, http.StatusOK, map[string]bool{"signed_in": false})
		return
	}
	auth.SetCookie(w, r, token, expires)
	writeJSON(w, http.StatusOK, map[string]bool{"signed_in": true})
}
