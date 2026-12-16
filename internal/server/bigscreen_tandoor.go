package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/bigscreen"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/store"
	"github.com/novapixel1010/outpost-hub/internal/tandoor"
)

// Tandoor Recipes: tonight's supper is pulled from Tandoor's meal plan
// once a day (and on Force Pull in Admin) and cached in SQLite, so the
// wall never waits on Tandoor. See config.BigScreen.TonightSupper for how
// it ranks against tonight's override and the weekly menu.

const (
	// tandoorCheckEvery is how often the daily pull looks at the cache.
	tandoorCheckEvery = 10 * time.Minute
	// tandoorRetryAfter is how long the daily pull waits after a failure.
	tandoorRetryAfter = 30 * time.Minute
)

type tandoorPuller struct {
	client *http.Client
	kick   chan struct{} // a nudge: settings changed, look now
	mu     sync.Mutex    // one pull at a time
	// The daily pull's last failure (the Admin panel shows it).
	stateMu sync.Mutex
	failed  time.Time
	lastErr string
}

func newTandoorPuller() *tandoorPuller {
	return &tandoorPuller{client: &http.Client{Timeout: tandoor.Timeout}, kick: make(chan struct{}, 1)}
}

// nudge asks the daily pull to look now (without waiting for it).
func (p *tandoorPuller) nudge() {
	p.stateMu.Lock()
	p.failed, p.lastErr = time.Time{}, ""
	p.stateMu.Unlock()
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

func (p *tandoorPuller) failure() (time.Time, string) {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.failed, p.lastErr
}

func (p *tandoorPuller) setFailure(err error) {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	if err == nil {
		p.failed, p.lastErr = time.Time{}, ""
		return
	}
	p.failed, p.lastErr = time.Now(), capitalize(err.Error())
}

// Run does the Big Screen's background work until ctx ends: today, the
// daily Tandoor pull. main starts it; tests don't.
func (s *Server) Run(ctx context.Context) {
	tick := time.NewTicker(tandoorCheckEvery)
	defer tick.Stop()
	for {
		s.dailyTandoorPull(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.big.tandoor.kick:
		}
	}
}

// dailyTandoorPull pulls today's supper when Tandoor is set up and the
// cache isn't today's, unless the last try failed less than
// tandoorRetryAfter ago.
func (s *Server) dailyTandoorPull(ctx context.Context) {
	b := s.db.Get().BigScreen
	now := time.Now()
	if !b.Enabled || !b.TandoorSet() || b.TandoorCachedDate == now.Format(config.DateLayout) {
		return
	}
	if failed, _ := s.big.tandoor.failure(); !failed.IsZero() && now.Sub(failed) < tandoorRetryAfter {
		return
	}
	sup, err := s.pullTandoor(ctx)
	s.big.tandoor.setFailure(err)
	if err != nil {
		s.log.Warn("tandoor: couldn't pull tonight's supper", "url", b.TandoorURL, "err", err)
		return
	}
	s.log.Info("tandoor: pulled tonight's supper", "supper", sup.Title, "recipes", len(sup.Recipes), "missing", sup.Missing)
}

func (s *Server) tandoorClient(b config.BigScreen) (tandoor.Client, error) {
	if !b.TandoorSet() {
		return tandoor.Client{}, errors.New("set Tandoor's address and API token first, and save")
	}
	base, err := tandoor.NormalizeURL(b.TandoorURL)
	if err != nil {
		return tandoor.Client{}, err
	}
	return tandoor.Client{HTTP: s.big.tandoor.client, Base: base, Token: b.TandoorToken}, nil
}

// pullTandoor reads today's supper from Tandoor and caches it. A day with
// nothing planned is cached too (as an empty supper), so the daily pull
// doesn't ask again until tomorrow.
func (s *Server) pullTandoor(ctx context.Context) (tandoor.Supper, error) {
	s.big.tandoor.mu.Lock()
	defer s.big.tandoor.mu.Unlock()
	b := s.db.Get().BigScreen
	c, err := s.tandoorClient(b)
	if err != nil {
		return tandoor.Supper{}, err
	}
	now := time.Now()
	sup, err := c.Supper(ctx, now, b.TandoorMealType)
	if err != nil {
		return tandoor.Supper{}, err
	}
	recipes := sup.Recipes
	var js []byte
	for {
		if recipes == nil {
			recipes = []tandoor.Recipe{}
		}
		js, _ = json.Marshal(recipes)
		if len(js) <= config.MaxTandoorRecipesLen || len(recipes) == 0 {
			break
		}
		recipes = recipes[:len(recipes)-1] // too big to keep: the last recipe goes
	}
	sup.Recipes = recipes
	url, token, mealType := b.TandoorURL, b.TandoorToken, b.TandoorMealType
	for attempt := 0; ; attempt++ {
		err = s.db.Update(ctx, s.db.Version(), func(cfg *config.Config) error {
			nb := &cfg.BigScreen
			if nb.TandoorURL != url || nb.TandoorToken != token || nb.TandoorMealType != mealType {
				return errTandoorChanged
			}
			nb.TandoorCachedDate = now.Format(config.DateLayout)
			nb.TandoorCachedSupper = sup.Title
			nb.TandoorCachedRecipes = string(js)
			return cfg.Validate()
		})
		if !errors.Is(err, store.ErrConflict) || attempt == 2 {
			break
		}
	}
	if err != nil {
		if errors.Is(err, errTandoorChanged) {
			return tandoor.Supper{}, err
		}
		return tandoor.Supper{}, errors.New("couldn't save what Tandoor sent: " + err.Error())
	}
	s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "front"})
	return sup, nil
}

var errTandoorChanged = errors.New("the Tandoor settings changed while pulling; try again")

// handleTandoorPull is Admin's Force Pull: pull today's supper from
// Tandoor now and say what came back.
func (s *Server) handleTandoorPull(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if !s.big.limit.allow("tandoor-pull", 2*time.Second) {
		writeError(w, http.StatusTooManyRequests, "Pulling already: wait a moment.")
		return
	}
	if b := s.db.Get().BigScreen; !b.TandoorSet() {
		writeError(w, http.StatusBadRequest, "Set Tandoor's address and API token first, and save.")
		return
	}
	sup, err := s.pullTandoor(r.Context())
	s.big.tandoor.setFailure(err)
	if err != nil {
		s.log.Warn("tandoor: force pull failed", "err", err)
		writeError(w, http.StatusBadGateway, capitalize(err.Error())+".")
		return
	}
	b := s.db.Get().BigScreen
	res := map[string]any{"ok": true, "tandoor": tandoorStatus(b, s.big.tandoor)}
	if sup.Title == "" {
		res["message"] = "No meal planned for today in Tandoor."
	} else {
		res["message"] = "Pulled: " + sup.Title
	}
	if sup.Missing > 0 {
		res["warning"] = "The title is in, but " + recipesWord(sup.Missing) + " didn't load: " + capitalize(sup.FirstErr.Error()) + "."
	}
	writeJSON(w, http.StatusOK, res)
}

// tandoorStatus is the Admin panel's view of the cache (no token).
func tandoorStatus(b config.BigScreen, p *tandoorPuller) map[string]any {
	var names []string
	for _, r := range cachedRecipes(b) {
		names = append(names, r.Name)
	}
	st := map[string]any{
		"date":    b.TandoorCachedDate,
		"supper":  b.TandoorCachedSupper,
		"recipes": names,
		"today":   b.TandoorCachedDate == time.Now().Format(config.DateLayout),
	}
	if failed, msg := p.failure(); !failed.IsZero() {
		st["error"], st["error_at"] = msg, failed.Format(time.RFC3339)
	}
	return st
}

// cachedRecipes reads the cached recipes (none when the JSON is bad).
func cachedRecipes(b config.BigScreen) []tandoor.Recipe {
	if b.TandoorCachedRecipes == "" {
		return nil
	}
	var rs []tandoor.Recipe
	if json.Unmarshal([]byte(b.TandoorCachedRecipes), &rs) != nil {
		return nil
	}
	return rs
}

// supperRecipes are the recipes that go with tonight's supper.
func supperRecipes(b config.BigScreen, sup config.Supper) []tandoor.Recipe {
	if len(sup.Recipes) == 0 {
		return nil
	}
	all := cachedRecipes(b)
	var out []tandoor.Recipe
	for _, i := range sup.Recipes {
		if i >= 0 && i < len(all) && (len(all[i].Ingredients) > 0 || len(all[i].Steps) > 0) {
			out = append(out, all[i])
		}
	}
	return out
}

func recipesWord(n int) string {
	if n == 1 {
		return "1 recipe"
	}
	return strconv.Itoa(n) + " recipes"
}
