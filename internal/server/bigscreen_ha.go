package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/homeassistant"
	"github.com/novapixel1010/outpost-hub/internal/store"
)

// Home Assistant for the Home Map: a candle pin can be linked to a light
// (its entity_id). Tapping the candle switches the light; the map shows
// the lights' live state. The token stays on this server. When Home
// Assistant isn't set up or can't be reached, candles still work on the
// map alone.

// haLightsTTL is how long one answer from Home Assistant's /api/states is
// used (every display asks for the map).
const haLightsTTL = 5 * time.Second

const haUnconfigured = "Configure Home Assistant URL and token in Big Screen Admin to load lights."

type haCache struct {
	client *http.Client
	mu     sync.Mutex
	key    [32]byte
	at     time.Time
	list   []homeassistant.Light
	err    error
}

func newHACache() *haCache {
	return &haCache{client: &http.Client{Timeout: homeassistant.Timeout}}
}

// haClient returns the client for the saved settings, or false when
// Home Assistant isn't set up.
func (s *Server) haClient(b config.BigScreen) (homeassistant.Client, bool) {
	base, err := homeassistant.NormalizeURL(b.HAURL)
	if err != nil || b.HAToken == "" {
		return homeassistant.Client{}, false
	}
	return homeassistant.Client{HTTP: s.big.ha.client, Base: base, Token: b.HAToken}, true
}

// lights returns Home Assistant's lights, from the cache when fresh (an
// error is remembered for the same time, so an offline Home Assistant
// isn't asked by every display at once).
func (h *haCache) lights(ctx context.Context, c homeassistant.Client, fresh bool) ([]homeassistant.Light, error) {
	key := sha256.Sum256([]byte(c.Base + "\x00" + c.Token))
	h.mu.Lock()
	if !fresh && key == h.key && time.Since(h.at) < haLightsTTL {
		l, err := h.list, h.err
		h.mu.Unlock()
		return l, err
	}
	h.mu.Unlock()
	l, err := c.Lights(ctx)
	if ctx.Err() != nil && err != nil {
		return nil, err // the caller went away: remember nothing
	}
	h.mu.Lock()
	h.key, h.at, h.list, h.err = key, time.Now(), l, err
	h.mu.Unlock()
	return l, err
}

func (h *haCache) forget() {
	h.mu.Lock()
	h.at = time.Time{}
	h.mu.Unlock()
}

// haStates maps each light's entity id to whether it's on, or nil when
// Home Assistant isn't set up, no candle is linked, or it can't be read.
func (s *Server) haStates(ctx context.Context, b config.BigScreen, pins []store.MapPin) map[string]bool {
	linked := false
	for _, p := range pins {
		if p.Kind == store.PinCandle && homeassistant.IsLight(p.EntityID) {
			linked = true
			break
		}
	}
	c, ok := s.haClient(b)
	if !linked || !ok {
		return nil
	}
	lights, err := s.big.ha.lights(ctx, c, false)
	if err != nil {
		return nil
	}
	on := make(map[string]bool, len(lights))
	for _, l := range lights {
		if l.State == "on" || l.State == "off" {
			on[l.EntityID] = l.On()
		}
	}
	return on
}

// syncCandles shows linked candles as their light is: lit when it's on.
func syncCandles(pins []store.MapPin, on map[string]bool) {
	for i, p := range pins {
		if p.Kind != store.PinCandle {
			continue
		}
		if v, ok := on[p.EntityID]; ok {
			pins[i].Lit = v
		}
	}
}

// handleHALights lists Home Assistant's lights for the candle picker in
// Edit Pins and the Admin check (signed in only).
func (s *Server) handleHALights(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, ok := s.haClient(s.db.Get().BigScreen)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false, "lights": []homeassistant.Light{}, "message": haUnconfigured})
		return
	}
	lights, err := s.big.ha.lights(r.Context(), c, r.URL.Query().Get("fresh") == "1")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"configured": true, "lights": []homeassistant.Light{}, "error": capitalize(err.Error()) + "."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"configured": true, "lights": lights})
}

// handleToggleCandle lights or snuffs a candle from the wall ({"lit":
// true|false}, or {} to flip it). A candle linked to a Home Assistant
// light switches that light too; if Home Assistant can't, the map still
// changes and the answer says why ("ha": {"ok": false, "error"}).
func (s *Server) handleToggleCandle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Lit *bool `json:"lit"`
	}
	cfg, ok := s.wallJSON(w, r, 256, &in)
	if !ok {
		return
	}
	b := cfg.BigScreen
	if !b.ShowMap {
		writeError(w, http.StatusNotFound, "The Home Map is turned off.")
		return
	}
	id, ok := pinID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "That isn't a pin.")
		return
	}
	if !s.big.limit.allow("candle "+auth.ClientKey(r), candleGap) {
		writeError(w, http.StatusTooManyRequests, "One moment…")
		return
	}
	cur, err := s.candle(r.Context(), id)
	if err != nil {
		s.candleError(w, err)
		return
	}
	want := !cur.Lit
	if in.Lit == nil {
		// Flip what the map shows, which follows the light when linked.
		if on := s.haStates(r.Context(), b, []store.MapPin{cur}); on != nil {
			if v, ok := on[cur.EntityID]; ok {
				want = !v
			}
		}
	} else {
		want = *in.Lit
	}
	var ha map[string]any
	if c, ok := s.haClient(b); ok && homeassistant.IsLight(cur.EntityID) {
		service := homeassistant.TurnOff
		if want {
			service = homeassistant.TurnOn
		}
		if err := c.Switch(r.Context(), service, cur.EntityID); err != nil {
			s.log.Warn("big screen: switch a Home Assistant light", "entity", cur.EntityID, "err", err)
			ha = map[string]any{"ok": false, "error": "Home Assistant didn't switch the light: " + err.Error() + "."}
		} else {
			ha = map[string]any{"ok": true}
		}
		s.big.ha.forget()
	}
	p, err := s.db.SetCandle(r.Context(), id, want)
	if err != nil {
		s.candleError(w, err)
		return
	}
	s.mapChanged()
	out := map[string]any{"pin": pinJSON(p, s.auth.Authenticated(r))}
	if ha != nil {
		out["ha"] = ha
	}
	writeJSON(w, http.StatusOK, out)
}

// candle reads one candle pin (ErrMapNotFound for another kind).
func (s *Server) candle(ctx context.Context, id int64) (store.MapPin, error) {
	pins, err := s.db.MapPins(ctx)
	if err != nil {
		return store.MapPin{}, err
	}
	for _, p := range pins {
		if p.ID == id {
			if p.Kind != store.PinCandle {
				break
			}
			return p, nil
		}
	}
	return store.MapPin{}, store.ErrMapNotFound
}

func (s *Server) candleError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrMapNotFound) {
		writeError(w, http.StatusNotFound, "That candle isn't on the map any more.")
		return
	}
	s.mapWriteError(w, err)
}

// haCheck is what the Admin save reports about Home Assistant.
func (s *Server) haCheck(ctx context.Context, b config.BigScreen) map[string]any {
	c, ok := s.haClient(b)
	if !ok {
		return nil
	}
	lights, err := s.big.ha.lights(ctx, c, true)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "lights": len(lights)}
}
