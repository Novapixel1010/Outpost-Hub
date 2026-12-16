package beaconcal

import (
	"context"
	"crypto/sha256"
	"net/http"
	"sync"
	"time"
)

const (
	// TTL is how long a month's events are used before asking again.
	TTL = 45 * time.Second
	// ErrorTTL is how long a failure is remembered before trying again.
	ErrorTTL = 15 * time.Second
	// MaxEntries bounds how many months (per address, key and time zone)
	// are kept.
	MaxEntries = 48
)

// Result is a month's events as the calendar shows them.
type Result struct {
	Days      map[string][]DayEvent
	Truncated bool
	// Err is the latest failure. Days still holds the last good answer,
	// if there was one.
	Err error
}

type cacheKey [32]byte

type entry struct {
	days      map[string][]DayEvent
	truncated bool
	err       error
	fetched   time.Time
	pending   chan struct{} // closed when the running fetch finishes
}

// Cache keeps recently asked-for months, so opening the calendar again
// (or many viewers opening it) doesn't ask BeaconCal each time. At most
// one fetch per month runs at a time; everyone asking waits for it.
type Cache struct {
	Client *http.Client
	// OnError is told about failed fetches (without the key).
	OnError func(base string, err error)
	// now is time.Now, replaceable in tests.
	now func() time.Time

	mu      sync.RWMutex
	entries map[cacheKey]*entry
}

// NewCache returns a cache that asks BeaconCal with client.
func NewCache(client *http.Client) *Cache {
	return &Cache{Client: client, now: time.Now, entries: map[cacheKey]*entry{}}
}

func keyOf(base, key string, monthStart time.Time) cacheKey {
	return sha256.Sum256([]byte(base + "\x00" + key + "\x00" + monthStart.Format(time.RFC3339) + "\x00" + monthStart.Location().String()))
}

// Month returns the events of the month starting at monthStart (as Month
// returns it), from the cache while it's fresh.
func (c *Cache) Month(ctx context.Context, base, key string, monthStart time.Time) Result {
	k := keyOf(base, key, monthStart)
	c.mu.RLock()
	e := c.entries[k]
	var res Result
	fresh := false
	if e != nil && !e.fetched.IsZero() {
		ttl := TTL
		if e.err != nil {
			ttl = ErrorTTL
		}
		fresh = c.now().Sub(e.fetched) < ttl
		res = Result{Days: e.days, Truncated: e.truncated, Err: e.err}
	}
	c.mu.RUnlock()
	if fresh {
		return res
	}

	done := c.fetch(base, key, monthStart, k)
	select {
	case <-done:
	case <-ctx.Done():
		return Result{Days: res.Days, Truncated: res.Truncated, Err: ctx.Err()}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if e := c.entries[k]; e != nil {
		return Result{Days: e.days, Truncated: e.truncated, Err: e.err}
	}
	return Result{Err: res.Err}
}

// Check asks BeaconCal for the month starting at monthStart now, bypassing
// the cache, and stores the answer. Used when the settings are saved, to
// report problems straight away. It returns how many days have events.
func (c *Cache) Check(ctx context.Context, base, key string, monthStart time.Time) (int, error) {
	_, end := Month(monthStart.Year(), monthStart.Month(), monthStart.Location())
	events, truncated, err := Fetch(ctx, c.Client, base, key, monthStart, end)
	k := keyOf(base, key, monthStart)
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[k]
	if e == nil {
		c.evictLocked()
		e = &entry{}
		c.entries[k] = e
	}
	c.storeLocked(e, events, truncated, err, monthStart)
	if err != nil {
		return 0, err
	}
	return len(e.days), nil
}

// Forget drops everything cached (when the settings change or calendar
// sync is turned off).
func (c *Cache) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if e.pending == nil {
			delete(c.entries, k)
		} else {
			e.fetched = time.Time{} // let the running fetch finish, then refetch
			e.days = nil
		}
	}
}

// fetch starts one fetch for k, unless one is running, and returns a
// channel closed when it finishes.
func (c *Cache) fetch(base, key string, monthStart time.Time, k cacheKey) chan struct{} {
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
		// Not tied to one request: a slow BeaconCal finishes in the
		// background for everyone waiting, and for the next ask.
		_, end := Month(monthStart.Year(), monthStart.Month(), monthStart.Location())
		events, truncated, err := Fetch(context.Background(), c.Client, base, key, monthStart, end)
		if err != nil && c.OnError != nil {
			c.OnError(base, err)
		}
		c.mu.Lock()
		c.storeLocked(e, events, truncated, err, monthStart)
		e.pending = nil
		c.mu.Unlock()
		close(done)
	}()
	return done
}

func (c *Cache) storeLocked(e *entry, events []Event, truncated bool, err error, monthStart time.Time) {
	e.fetched, e.err = c.now(), err
	if err != nil {
		return // keep the last good days, if any, through a hiccup
	}
	e.days, e.truncated = Days(events, monthStart), truncated
}

// evictLocked makes room for one more entry, dropping the oldest finished
// ones.
func (c *Cache) evictLocked() {
	for len(c.entries) >= MaxEntries {
		var oldest cacheKey
		var at time.Time
		found := false
		for k, e := range c.entries {
			if e.pending != nil {
				continue
			}
			if !found || e.fetched.Before(at) {
				oldest, at, found = k, e.fetched, true
			}
		}
		if !found {
			return
		}
		delete(c.entries, oldest)
	}
}
