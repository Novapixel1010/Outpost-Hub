package server

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/service"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// Custom cards: link cards added in Edit mode ("Add card"), kept in
// dashboard.db's custom_cards table next to the Caddy-discovered
// services. Every route here is behind sign-in (see New); moving, hiding
// and reordering them also works through PUT /api/layout, with the key
// "custom/<id>".

const maxCardBody = 64 << 10

type cardResponse struct {
	Card    service.Item `json:"card"`
	Version string       `json:"version"`
}

func (s *Server) handleListCards(w http.ResponseWriter, r *http.Request) {
	cards := s.dash.Cards()
	s.resolveIcons(cards)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards, "version": s.db.Version()})
}

// readCard checks a write request and decodes its card.
func readCard(w http.ResponseWriter, r *http.Request) (service.CardInput, bool) {
	var in service.CardInput
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return in, false
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return in, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCardBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return in, false
	}
	return in, true
}

func (s *Server) handleCreateCard(w http.ResponseWriter, r *http.Request) {
	in, ok := readCard(w, r)
	if !ok {
		return
	}
	id, err := s.dash.CreateCard(r.Context(), in)
	if err != nil {
		s.cardError(w, "add card", err)
		return
	}
	s.log.Info("custom card added", "id", id)
	s.cardSaved(w, http.StatusCreated, id)
}

func (s *Server) handleUpdateCard(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !config.ValidCardID(id) {
		writeError(w, http.StatusNotFound, service.ErrCardNotFound.Error())
		return
	}
	in, ok := readCard(w, r)
	if !ok {
		return
	}
	if err := s.dash.UpdateCard(r.Context(), id, in); err != nil {
		s.cardError(w, "update card", err)
		return
	}
	s.log.Info("custom card saved", "id", id)
	s.cleanupIcons()
	s.cardSaved(w, http.StatusOK, id)
}

func (s *Server) handleDeleteCard(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	id := r.PathValue("id")
	if !config.ValidCardID(id) {
		writeError(w, http.StatusNotFound, service.ErrCardNotFound.Error())
		return
	}
	if err := s.dash.DeleteCard(r.Context(), id, r.URL.Query().Get("version")); err != nil {
		s.cardError(w, "delete card", err)
		return
	}
	s.log.Info("custom card deleted", "id", id)
	s.cleanupIcons()
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "version": s.db.Version()})
}

func (s *Server) cardSaved(w http.ResponseWriter, status int, id string) {
	it, _ := s.dash.CardByID(id)
	items := []service.Item{it}
	s.resolveIcons(items)
	writeJSON(w, status, cardResponse{Card: items[0], Version: s.db.Version()})
}

func (s *Server) cardError(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidCard):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrCardNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "The dashboard was changed somewhere else after you started editing (in another tab, or by a restore). Reload the page to get the latest version, then make your changes again.")
	default:
		s.log.Error(what, "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the card: "+err.Error())
	}
}
