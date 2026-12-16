package linkding

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// TTL is how long a search's answer is reused.
	TTL = 30 * time.Second
	// ErrorTTL is how long a failure is remembered before asking again.
	ErrorTTL = 10 * time.Second
	// MaxEntries bounds how many searches are kept.
	MaxEntries = 128
)

type entry struct {
	res     Result
	err     error
	fetched time.Time
	pending chan struct{} // closed when the running search finishes
}

// Cache keeps recent searches, so typing (and many viewers searching
// alike) doesn't ask Linkding again for each. At most one search per
// query runs at a time; everyone asking waits for it.
type Cache struct {
	Client *http.Client
	// OnError is told about failed searches (without the token).
	OnError func(base string, err error)
	now     func() time.Time

	mu      sync.RWMutex
	entries map[[32]byte]*entry
}

// NewCache returns a cache that asks Linkding with client.
func NewCache(client *http.Client) *Cache {
	return &Cache{Client: client, now: time.Now, entries: map[[32]byte]*entry{}}
}

func keyOf(base, token, q string) [32]byte {
	return sha256.Sum256([]byte(base + "\x00" + token + "\x00" + strings.ToLower(q)))
}

// Search returns the bookmarks matching q, from the cache while fresh.
func (c *Cache) Search(ctx context.Context, base, token, q string) (Result, error) {
	k := keyOf(base, token, q)
	c.mu.RLock()
	e := c.entries[k]
	if e != nil && !e.fetched.IsZero() {
		ttl := TTL
		if e.err != nil {
			ttl = ErrorTTL
		}
		if c.now().Sub(e.fetched) < ttl {
			res, err := e.res, e.err
			c.mu.RUnlock()
			return res, err
		}
	}
	c.mu.RUnlock()

	done := c.start(base, token, q, k)
	select {
	case <-done:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if e := c.entries[k]; e != nil {
		return e.res, e.err
	}
	return Result{}, context.Canceled
}

// Check asks Linkding now, bypassing the cache, for the newest bookmark:
// used when the settings are saved. It returns how many bookmarks there
// are in all.
func (c *Cache) Check(ctx context.Context, base, token string) (int, error) {
	res, err := Search(ctx, c.Client, base, token, "", 1)
	return res.Count, err
}

// Forget drops everything cached (when the settings change).
func (c *Cache) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if e.pending == nil {
			delete(c.entries, k)
		}
	}
}

func (c *Cache) start(base, token, q string, k [32]byte) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[k]
	if e == nil {
		c.evictLocked()
		e = &entry{}
		c.entries[k] = e
	}
	if e.pending != nil {
		return e.pending
	}
	done := make(chan struct{})
	e.pending = done
	go func() {
		// Not tied to one request: a viewer who types on still leaves the
		// answer for the next one asking.
		res, err := Search(context.Background(), c.Client, base, token, q, Limit)
		if err != nil && c.OnError != nil {
			c.OnError(base, err)
		}
		c.mu.Lock()
		e.res, e.err, e.fetched, e.pending = res, err, c.now(), nil
		c.mu.Unlock()
		close(done)
	}()
	return done
}

func (c *Cache) evictLocked() {
	for len(c.entries) >= MaxEntries {
		var oldest [32]byte
		var at time.Time
		found := false
		for k, e := range c.entries {
			if e.pending == nil && (!found || e.fetched.Before(at)) {
				oldest, at, found = k, e.fetched, true
			}
		}
		if !found {
			return
		}
		delete(c.entries, oldest)
	}
}
