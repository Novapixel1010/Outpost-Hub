package donetick

import (
	"context"
	"crypto/sha256"
	"net/http"
	"sync"
	"time"
)

const (
	// TTL is how long a good answer is used before asking again.
	TTL = 60 * time.Second
	// ErrorTTL is how long a failure is remembered before trying again.
	ErrorTTL = 20 * time.Second
	// TopN is how many tasks the dashboard shows.
	TopN = 3
)

// Cache keeps the latest top tasks per Donetick address and token. A
// page load never waits for Donetick for long: it gets the cached answer
// (even a stale one, while a refresh runs in the background), and only
// the very first load waits up to wait for a fresh one.
type Cache struct {
	Client *http.Client
	// OnError is told about failed refreshes (without the token).
	OnError func(base string, err error)
	// Limit is how many tasks are kept (in Top's order); 0 means TopN.
	Limit int
	// MaxAge is how long a good answer is used; 0 means TTL.
	MaxAge time.Duration
	// now is time.Now, replaceable in tests.
	now func() time.Time

	mu      sync.RWMutex
	key     [32]byte
	have    bool
	tasks   []Task
	err     error
	fetched time.Time
	pending chan struct{} // closed when the running refresh finishes
}

// NewCache returns a cache that asks Donetick with client.
func NewCache(client *http.Client) *Cache {
	return &Cache{Client: client, now: time.Now}
}

func cacheKey(base, token string) [32]byte {
	return sha256.Sum256([]byte(base + "\x00" + token))
}

// Top returns the top tasks for base and token, waiting at most wait for
// a refresh when nothing usable is cached. ok is false when there's
// nothing to show yet; err is the last failure, if the latest attempt
// failed.
func (c *Cache) Top(ctx context.Context, base, token string, wait time.Duration) (tasks []Task, err error, ok bool) {
	key := cacheKey(base, token)
	c.mu.RLock()
	same := c.have && c.key == key
	tasks, err, fetched, pending := c.tasks, c.err, c.fetched, c.pending
	c.mu.RUnlock()

	ttl := c.maxAge()
	if err != nil {
		ttl = ErrorTTL
	}
	if same && c.now().Sub(fetched) < ttl {
		return tasks, err, err == nil
	}
	if !same || pending == nil {
		pending = c.refresh(base, token, key)
	}
	if same && err == nil {
		return tasks, nil, true // stale but good: show it, refresh behind
	}
	// Nothing usable for these settings yet: wait a little.
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-pending:
	case <-t.C:
		return nil, nil, false
	case <-ctx.Done():
		return nil, nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.have || c.key != key {
		return nil, nil, false
	}
	return c.tasks, c.err, c.err == nil
}

// Check asks Donetick now, bypassing the cache, and stores the answer.
// Used when the settings are saved, to report problems straight away.
func (c *Cache) Check(ctx context.Context, base, token string) ([]Task, int, error) {
	all, err := Fetch(ctx, c.Client, base, token)
	top := Top(all, c.limit())
	c.store(cacheKey(base, token), top, err)
	if err != nil {
		return nil, 0, err
	}
	return top, len(all), nil
}

// Forget drops the cached answer (when the add-on is turned off).
func (c *Cache) Forget() {
	c.mu.Lock()
	c.have, c.tasks, c.err = false, nil, nil
	c.mu.Unlock()
}

// refresh starts one background fetch for key, unless one is running.
func (c *Cache) refresh(base, token string, key [32]byte) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending != nil {
		return c.pending
	}
	done := make(chan struct{})
	c.pending = done
	go func() {
		defer func() {
			c.mu.Lock()
			c.pending = nil
			c.mu.Unlock()
			close(done)
		}()
		// Not tied to the page request: a slow Donetick finishes in the
		// background and the next load gets the answer.
		all, err := Fetch(context.Background(), c.Client, base, token)
		if err != nil && c.OnError != nil {
			c.OnError(base, err)
		}
		c.store(key, Top(all, c.limit()), err)
	}()
	return done
}

func (c *Cache) limit() int {
	if c.Limit > 0 {
		return c.Limit
	}
	return TopN
}

func (c *Cache) maxAge() time.Duration {
	if c.MaxAge > 0 {
		return c.MaxAge
	}
	return TTL
}

func (c *Cache) store(key [32]byte, top []Task, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil && c.have && c.key == key && c.err == nil {
		// Keep showing the last good list through a hiccup, but stop
		// asking for a while.
		c.fetched = c.now().Add(ErrorTTL - c.maxAge())
		return
	}
	c.key, c.have, c.tasks, c.err, c.fetched = key, true, top, err, c.now()
}
