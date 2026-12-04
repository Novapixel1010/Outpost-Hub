package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/caddy"
)

// CaddyClient is the discovery client, as far as the Admin panel needs it.
type CaddyClient interface {
	SetTarget(addr string) error
	Target() string
	Refresh(ctx context.Context) caddy.Status
}

// SetCaddy connects the Admin panel's Caddy settings to the discovery
// client.
func (s *Server) SetCaddy(c CaddyClient) { s.caddy = c }

// probeTimeout bounds a connection check from the Admin panel.
const probeTimeout = 6 * time.Second

// applyCaddyTarget points discovery at the saved address and fetches
// from it right away, so the dashboard shows the new hosts on its next
// load.
func (s *Server) applyCaddyTarget(ctx context.Context) caddy.Status {
	addr := s.db.Get().CaddyAdminURL
	if s.caddy == nil {
		return caddy.Status{Endpoint: addr, Error: "discovery isn't running", CheckedAt: time.Now()}
	}
	if err := s.caddy.SetTarget(addr); err != nil {
		return caddy.Status{Endpoint: addr, Error: err.Error(), CheckedAt: time.Now()}
	}
	return s.refreshCaddy(ctx)
}

func (s *Server) refreshCaddy(ctx context.Context) caddy.Status {
	if s.caddy.Target() == "" {
		return caddy.Status{Error: "No Caddy admin address is set.", CheckedAt: time.Now()}
	}
	// Detached from the request so a closed panel doesn't leave a half
	// update, but bounded.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
	defer cancel()
	return s.caddy.Refresh(ctx)
}

// handleCaddyStatus checks the saved address now (refreshing the
// dashboard's host list as a side effect) and reports the result.
func (s *Server) handleCaddyStatus(w http.ResponseWriter, r *http.Request) {
	if s.caddy == nil {
		writeError(w, http.StatusNotFound, "Caddy discovery isn't enabled.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.refreshCaddy(r.Context()))
}

// handleCaddyTest checks an address typed in the Admin panel without
// saving it. Only GET requests are sent to it.
func (s *Server) handleCaddyTest(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var body struct {
		CaddyAdminURL string `json:"caddy_admin_url"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if _, err := caddy.ParseTarget(body.CaddyAdminURL); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, caddy.Probe(ctx, body.CaddyAdminURL))
}
