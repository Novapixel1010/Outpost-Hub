package server

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"

	"github.com/novapixel1010/outpost-hub/internal/service"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// The Tabs add-on: top-level tabs above the groups (see config.Tabs).
// Reading and changing them both need the admin session; what visitors
// see is the tab bar on the page itself.

const maxTabsBody = 16 << 10

// handleGetTabs returns the tabs, the default tab for new cards and how
// many cards each tab has.
func (s *Server) handleGetTabs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.dash.Tabs(r.Context()))
}

// handleSaveTabs saves a service.TabsInput: enabled, default_tab and the
// complete list of tabs in order (new ones without an id). With version,
// it fails with 409 if the dashboard changed since.
func (s *Server) handleSaveTabs(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var in service.TabsInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTabsBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	err := s.dash.SaveTabs(r.Context(), in)
	switch {
	case err == nil:
		v := s.dash.Tabs(r.Context())
		s.log.Info("tabs saved", "enabled", v.Enabled, "default_tab", v.DefaultTab, "tabs", len(v.Tabs))
		writeJSON(w, http.StatusOK, v)
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "The dashboard was changed somewhere else after you started editing (in another tab, or by a restore). Reload the page to get the latest version, then make your changes again.")
	case errors.Is(err, service.ErrInvalidTabs):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.log.Error("save tabs", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the tabs: "+err.Error())
	}
}

// tabPanel is one tab's part of the page; while the add-on is off there's
// a single panel with every group and no tab bar.
type tabPanel struct {
	ID     string
	Name   string
	Count  int
	Active bool
	Groups []service.Group
}

// tabPanels splits d into panels; active is the ?tab= the page was asked
// for (the first tab if there's no such tab).
func tabPanels(d service.Dashboard, active string) []tabPanel {
	if d.Tabs == nil {
		return []tabPanel{{Active: true, Groups: d.Groups}}
	}
	found := false
	for _, t := range d.Tabs {
		found = found || t.ID == active
	}
	out := make([]tabPanel, 0, len(d.Tabs))
	for i, t := range d.Tabs {
		out = append(out, tabPanel{ID: t.ID, Name: t.Name, Count: t.Count, Groups: t.Groups,
			Active: t.ID == active || (!found && i == 0)})
	}
	return out
}
