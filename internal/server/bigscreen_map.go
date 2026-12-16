package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/bigscreen"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/floorplan"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// The Home Map: floor plans uploaded in Admin, drawn on the wall as an
// inked map, with pins (candles, presence, media) placed by a signed-in
// admin. Reading the map and lighting a candle are the wall's (trusted
// network, same origin); everything that changes the map needs a session.

const candleGap = 300 * time.Millisecond

type mapFloorJSON struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	// V changes when the drawing does (the SVG's URL carries it).
	V    int64 `json:"v"`
	Pins int   `json:"pins"`
}

type mapPinJSON struct {
	ID       int64   `json:"id"`
	FloorID  string  `json:"floor_id"`
	Label    string  `json:"label"`
	Kind     string  `json:"kind"`
	EntityID string  `json:"entity_id,omitempty"` // for the signed-in admin only
	X        float64 `json:"x_pct"`
	Y        float64 `json:"y_pct"`
	Lit      bool    `json:"lit"`
}

func pinJSON(p store.MapPin, admin bool) mapPinJSON {
	out := mapPinJSON{ID: p.ID, FloorID: p.FloorID, Label: p.Label, Kind: p.Kind, X: p.X, Y: p.Y, Lit: p.Lit}
	if admin {
		out.EntityID = p.EntityID
	}
	return out
}

// mapReady answers for the wall: the Big Screen and its map are on, and
// the request comes from the trusted network (or the admin).
func (s *Server) mapReady(w http.ResponseWriter, r *http.Request) (config.BigScreen, bool) {
	b := s.db.Get().BigScreen
	switch {
	case !b.Enabled:
		writeError(w, http.StatusNotFound, "The Big Screen is turned off.")
	case !b.ShowMap:
		writeError(w, http.StatusNotFound, "The Home Map is turned off.")
	case !s.wallAllowed(r, b, true):
		writeError(w, http.StatusForbidden, wallRefused)
	default:
		return b, true
	}
	return b, false
}

func (s *Server) mapFloorsJSON(r *http.Request) ([]mapFloorJSON, []store.MapPin, error) {
	floors, err := s.db.MapFloors(r.Context())
	if err != nil {
		return nil, nil, err
	}
	pins, err := s.db.MapPins(r.Context())
	if err != nil {
		return nil, nil, err
	}
	count := map[string]int{}
	for _, p := range pins {
		count[p.FloorID]++
	}
	out := make([]mapFloorJSON, 0, len(floors))
	for _, f := range floors {
		out = append(out, mapFloorJSON{ID: f.ID, Name: f.Name, Width: f.Width, Height: f.Height, V: f.Updated.UnixMilli(), Pins: count[f.ID]})
	}
	return out, pins, nil
}

// handleBigScreenMap is the wall's map: the floors (their drawings come
// from …/floors/{id}/svg) and every pin. Entity ids go to the admin only.
func (s *Server) handleBigScreenMap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := s.mapReady(w, r); !ok {
		return
	}
	admin := s.auth.Authenticated(r)
	floors, pins, err := s.mapFloorsJSON(r)
	if err != nil {
		s.log.Error("big screen: read the map", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't read the map.")
		return
	}
	out := make([]mapPinJSON, 0, len(pins))
	for _, p := range pins {
		out = append(out, pinJSON(p, admin))
	}
	writeJSON(w, http.StatusOK, map[string]any{"floors": floors, "pins": out, "signed_in": admin})
}

// handleBigScreenFloorSVG serves a floor's cleaned drawing. Opened on its
// own it can't run anything (it has nothing to run, and the CSP sandboxes it).
func (s *Server) handleBigScreenFloorSVG(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.mapReady(w, r); !ok {
		return
	}
	svg, updated, err := s.db.MapFloorSVG(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrMapNotFound) {
		writeError(w, http.StatusNotFound, "There's no floor with that id.")
		return
	}
	if err != nil {
		s.log.Error("big screen: read a floor", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't read the floor.")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, max-age=300")
	http.ServeContent(w, r, "floor.svg", updated, strings.NewReader(string(svg)))
}

// --- Admin: floors --------------------------------------------------------

// handleMapFloors lists the floors for the Admin panel.
func (s *Server) handleMapFloors(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	floors, _, err := s.mapFloorsJSON(r)
	if err != nil {
		s.log.Error("big screen: read the map", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't read the map.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"floors": floors, "max_floors": store.MaxMapFloors, "max_bytes": floorplan.MaxUpload})
}

// floorForm reads a floor upload (multipart: name, and the SVG as svg).
// The file is optional when replacing (rename only).
func floorForm(w http.ResponseWriter, r *http.Request, needFile bool) (name *string, plan *floorplan.Plan, sort *int, err error) {
	if err := checkSameOrigin(r); err != nil {
		return nil, nil, nil, &httpError{http.StatusForbidden, err.Error()}
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "multipart/form-data" {
		return nil, nil, nil, &httpError{http.StatusUnsupportedMediaType, "expected multipart/form-data"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, floorplan.MaxUpload+64<<10)
	if err := r.ParseMultipartForm(floorplan.MaxUpload + 64<<10); err != nil {
		return nil, nil, nil, &httpError{http.StatusRequestEntityTooLarge, fmt.Sprintf("The SVG can be at most %d MB.", floorplan.MaxUpload>>20)}
	}
	if v, ok := r.MultipartForm.Value["name"]; ok && len(v) > 0 {
		name = &v[0]
	}
	if v, ok := r.MultipartForm.Value["sort"]; ok && len(v) > 0 {
		n, err := strconv.Atoi(v[0])
		if err != nil || n < 0 || n > 1000 {
			return nil, nil, nil, &httpError{http.StatusBadRequest, "The floor's order is a number from 0."}
		}
		sort = &n
	}
	f, _, ferr := r.FormFile("svg")
	switch {
	case errors.Is(ferr, http.ErrMissingFile):
		if needFile {
			return nil, nil, nil, &httpError{http.StatusBadRequest, "Choose the floor's SVG file."}
		}
	case ferr != nil:
		return nil, nil, nil, &httpError{http.StatusBadRequest, "Couldn't read the upload."}
	default:
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, floorplan.MaxUpload+1))
		if err != nil {
			return nil, nil, nil, &httpError{http.StatusBadRequest, "Couldn't read the upload."}
		}
		p, err := floorplan.Clean(data)
		if err != nil {
			return nil, nil, nil, &httpError{http.StatusBadRequest, capitalize(err.Error()) + "."}
		}
		plan = &p
	}
	return name, plan, sort, nil
}

type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

// mapWriteError answers a failed map change.
func (s *Server) mapWriteError(w http.ResponseWriter, err error) {
	var he *httpError
	var bad *store.MapInputError
	switch {
	case errors.As(err, &he):
		writeError(w, he.status, he.msg)
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, capitalize(bad.Error())+".")
	case errors.Is(err, store.ErrMapNotFound):
		writeError(w, http.StatusNotFound, "That isn't on the map any more.")
	default:
		s.log.Error("big screen: save the map", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't save the map.")
	}
}

func (s *Server) mapChanged() {
	_, _ = s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "map"})
}

// handleAddMapFloor adds a floor: multipart name + svg.
func (s *Server) handleAddMapFloor(w http.ResponseWriter, r *http.Request) {
	name, plan, _, err := floorForm(w, r, true)
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	n := ""
	if name != nil {
		n = *name
	}
	f, err := s.db.AddMapFloor(r.Context(), n, *plan)
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	s.log.Info("big screen: floor added", "floor", f.ID)
	s.mapChanged()
	writeJSON(w, http.StatusCreated, map[string]any{"floor": mapFloorJSON{ID: f.ID, Name: f.Name, Width: f.Width, Height: f.Height, V: f.Updated.UnixMilli()}})
}

// handleUpdateMapFloor renames a floor or replaces its SVG; its pins stay.
func (s *Server) handleUpdateMapFloor(w http.ResponseWriter, r *http.Request) {
	name, plan, sort, err := floorForm(w, r, false)
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	f, err := s.db.UpdateMapFloor(r.Context(), r.PathValue("id"), name, plan, sort)
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	s.log.Info("big screen: floor changed", "floor", f.ID, "new_svg", plan != nil)
	s.mapChanged()
	writeJSON(w, http.StatusOK, map[string]any{"floor": mapFloorJSON{ID: f.ID, Name: f.Name, Width: f.Width, Height: f.Height, V: f.Updated.UnixMilli()}})
}

// handleDeleteMapFloor removes a floor and its pins.
func (s *Server) handleDeleteMapFloor(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.db.DeleteMapFloor(r.Context(), r.PathValue("id")); err != nil {
		s.mapWriteError(w, err)
		return
	}
	s.log.Info("big screen: floor removed", "floor", r.PathValue("id"))
	s.mapChanged()
	w.WriteHeader(http.StatusNoContent)
}

// --- Admin: pins ----------------------------------------------------------

type pinInput struct {
	FloorID  string   `json:"floor_id"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	EntityID string   `json:"entity_id"`
	X        *float64 `json:"x_pct"`
	Y        *float64 `json:"y_pct"`
}

func readPinInput(w http.ResponseWriter, r *http.Request) (pinInput, error) {
	var in pinInput
	if err := checkSameOrigin(r); err != nil {
		return in, &httpError{http.StatusForbidden, err.Error()}
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		return in, &httpError{http.StatusUnsupportedMediaType, "expected application/json"}
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, &httpError{http.StatusBadRequest, "invalid request: " + err.Error()}
	}
	if in.X == nil || in.Y == nil {
		return in, &httpError{http.StatusBadRequest, "A pin needs x_pct and y_pct."}
	}
	return in, nil
}

func pinID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// handleAddMapPin places a pin (signed in).
func (s *Server) handleAddMapPin(w http.ResponseWriter, r *http.Request) {
	in, err := readPinInput(w, r)
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	p, err := s.db.AddMapPin(r.Context(), store.MapPin{FloorID: in.FloorID, Label: in.Label, Kind: in.Kind, EntityID: in.EntityID, X: *in.X, Y: *in.Y})
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	s.mapChanged()
	writeJSON(w, http.StatusCreated, map[string]any{"pin": pinJSON(p, true)})
}

// handleUpdateMapPin moves or edits a pin (signed in); it stays on its floor.
func (s *Server) handleUpdateMapPin(w http.ResponseWriter, r *http.Request) {
	id, ok := pinID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "That isn't on the map any more.")
		return
	}
	in, err := readPinInput(w, r)
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	p, err := s.db.UpdateMapPin(r.Context(), store.MapPin{ID: id, Label: in.Label, Kind: in.Kind, EntityID: in.EntityID, X: *in.X, Y: *in.Y})
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	s.mapChanged()
	writeJSON(w, http.StatusOK, map[string]any{"pin": pinJSON(p, true)})
}

// handleDeleteMapPin removes a pin (signed in).
func (s *Server) handleDeleteMapPin(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	id, ok := pinID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "That isn't on the map any more.")
		return
	}
	if err := s.db.DeleteMapPin(r.Context(), id); err != nil {
		s.mapWriteError(w, err)
		return
	}
	s.mapChanged()
	w.WriteHeader(http.StatusNoContent)
}

// handleLightCandle lights or snuffs a candle from the wall: {"lit": bool}.
// Anyone at the wall may (no session); it changes nothing but the candle.
func (s *Server) handleLightCandle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Lit *bool `json:"lit"`
	}
	cfg, ok := s.wallJSON(w, r, 256, &in)
	if !ok {
		return
	}
	if !cfg.BigScreen.ShowMap {
		writeError(w, http.StatusNotFound, "The Home Map is turned off.")
		return
	}
	id, ok := pinID(r)
	if !ok || in.Lit == nil {
		writeError(w, http.StatusBadRequest, "Say whether the candle is lit.")
		return
	}
	if !s.big.limit.allow("candle "+auth.ClientKey(r), candleGap) {
		writeError(w, http.StatusTooManyRequests, "One moment…")
		return
	}
	p, err := s.db.SetCandle(r.Context(), id, *in.Lit)
	if errors.Is(err, store.ErrMapNotFound) {
		writeError(w, http.StatusNotFound, "That candle isn't on the map any more.")
		return
	}
	if err != nil {
		s.mapWriteError(w, err)
		return
	}
	s.mapChanged()
	writeJSON(w, http.StatusOK, map[string]any{"pin": pinJSON(p, s.auth.Authenticated(r))})
}
