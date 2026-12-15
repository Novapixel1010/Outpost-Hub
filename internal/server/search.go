package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/linkding"
)

// searchDeadline bounds how long one search waits for Linkding (the
// search itself finishes in the background for the next ask).
const searchDeadline = linkding.Timeout + 500*time.Millisecond

var errLinkdingIncomplete = errors.New("To turn Linkding search on, enter its URL and an API token.")

// linkdingOn reports whether the search bar asks Linkding.
func linkdingOn(a config.Addons) bool {
	return a.LinkdingEnabled && a.LinkdingURL != "" && a.LinkdingToken != ""
}

// bookmarkSearch is what the page needs to know about Linkding search:
// whether it's on and the label for its results (never the address or
// the token).
type bookmarkSearch struct {
	Name string
}

func bookmarkSearchOf(a config.Addons) *bookmarkSearch {
	if !linkdingOn(a) {
		return nil
	}
	return &bookmarkSearch{Name: firstNonEmpty(a.LinkdingName, config.DefaultLinkdingName)}
}

// searchResponse is GET /api/search's answer. It never carries the token
// or Linkding's address.
type searchResponse struct {
	Query string `json:"query"`
	// Source is the label shown on the results (the Linkding display name).
	Source  string              `json:"source"`
	Count   int                 `json:"count"`
	Results []linkding.Bookmark `json:"results"`
	// Status is "ok", or "error" when Linkding couldn't be asked.
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// handleSearch searches Linkding's bookmarks: GET /api/search?q=…. Like
// the dashboard it's open to everyone who can see the page, but only
// while Linkding search is on; the token stays on the server. An empty q
// returns no results without asking Linkding.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := s.db.Get().Addons
	if !linkdingOn(a) {
		writeError(w, http.StatusNotFound, "Bookmark search is off.")
		return
	}
	q := strings.Join(strings.Fields(r.URL.Query().Get("q")), " ")
	if utf8.RuneCountInString(q) > linkding.MaxQueryLen {
		writeError(w, http.StatusBadRequest, "The search is too long.")
		return
	}
	out := searchResponse{Query: q, Source: firstNonEmpty(a.LinkdingName, config.DefaultLinkdingName), Results: []linkding.Bookmark{}, Status: "ok"}
	if q == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchDeadline)
	defer cancel()
	res, err := s.linkding.Search(ctx, a.LinkdingURL, a.LinkdingToken, q)
	if err != nil {
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			return // the browser gave up on this search (a newer one replaced it)
		}
		out.Status = "error"
		// Visitors get a plain note; the admin sees why (messages never
		// contain the token, but may name internal addresses).
		out.Error = "Couldn’t search " + out.Source + " right now."
		if s.auth.Authenticated(r) {
			out.Error = "Couldn’t search " + out.Source + ": " + err.Error() + "."
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Count = res.Count
	if res.Bookmarks != nil {
		out.Results = res.Bookmarks
	}
	writeJSON(w, http.StatusOK, out)
}
