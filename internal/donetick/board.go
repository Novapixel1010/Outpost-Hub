package donetick

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The Big Screen's people board needs two more things from Donetick than
// the task list: who is in the circle (with their points), and which
// chores were done today and by whom. Both use the same secretkey header.
// The token needs the circle:read and chores:read scopes for these, and a
// chores write scope to tick tasks off.
const (
	// MembersPath lists the circle's members.
	MembersPath = "/eapi/v1/circle/members"
	// HistoryPath lists recent completions across the circle.
	HistoryPath = "/api/v1/chores/history"
	// BoardTTL is how long the board's members and history are reused.
	BoardTTL = 30 * time.Second
)

// Member is someone in the Donetick circle.
type Member struct {
	ID   int64
	Name string
	// Points is what they have to spend: earned minus redeemed.
	Points int64
}

// Done is one completion from the history.
type Done struct {
	ChoreID     int64
	Name        string // empty when the history doesn't say
	CompletedBy int64
	At          time.Time
	Points      int64
}

// getJSON GETs base+path with the token and decodes the answer as JSON.
func getJSON(ctx context.Context, client *http.Client, base, path, token string) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("secretkey", token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("Donetick didn't answer within %s", Timeout)
		}
		return nil, fmt.Errorf("couldn't reach Donetick: %v", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("Donetick answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("couldn't read Donetick's answer: %v", err)
	}
	if len(body) > MaxBody {
		return nil, ErrTooLarge
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, ErrBadResponse
	}
	return v, nil
}

// listOf finds the list in a bare or wrapped ({"res": [...]}) answer.
func listOf(v any) ([]any, bool) {
	if l, ok := v.([]any); ok {
		return l, true
	}
	if m, ok := v.(map[string]any); ok {
		for _, k := range []string{"res", "data", "members", "history", "items", "result"} {
			if l, ok := field(m, k).([]any); ok {
				return l, true
			}
		}
	}
	return nil, false
}

// Members reads the circle's active members.
func Members(ctx context.Context, client *http.Client, base, token string) ([]Member, error) {
	v, err := getJSON(ctx, client, base, MembersPath, token)
	if err != nil {
		return nil, err
	}
	list, ok := listOf(v)
	if !ok {
		return nil, errors.New("Donetick's answer wasn't a member list")
	}
	out := make([]Member, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if b, ok := boolOf(field(m, "isActive", "is_active")); ok && !b {
			continue
		}
		id, ok := intOf(field(m, "userId", "user_id", "id"))
		if !ok || id <= 0 {
			continue
		}
		name := cleanName(stringOf(field(m, "displayName", "display_name", "name")))
		if name == "" {
			name = cleanName(stringOf(field(m, "username", "userName")))
		}
		earned, _ := intOf(field(m, "points"))
		spent, _ := intOf(field(m, "pointsRedeemed", "points_redeemed"))
		out = append(out, Member{ID: id, Name: name, Points: earned - spent})
	}
	return out, nil
}

// History reads the circle's completions since since (Donetick is asked
// for whole days back from now).
func History(ctx context.Context, client *http.Client, base, token string, since time.Time) ([]Done, error) {
	days := int(time.Since(since)/(24*time.Hour)) + 1
	v, err := getJSON(ctx, client, base, fmt.Sprintf("%s?limit=%d&members=true", HistoryPath, days), token)
	if err != nil {
		return nil, err
	}
	list, ok := listOf(v)
	if !ok {
		return nil, errors.New("Donetick's answer wasn't a history list")
	}
	var out []Done
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		// 1 is completed; 2 skipped, 0 pending (older versions send none).
		if st, ok := intOf(field(m, "status")); ok && st != 1 {
			continue
		}
		at := parseTime(stringOf(field(m, "performedAt", "performed_at", "completedAt", "completed_at")))
		if at.IsZero() || at.Before(since) {
			continue
		}
		d := Done{At: at, Name: cleanName(stringOf(field(m, "choreName", "chore_name", "name")))}
		d.ChoreID, _ = intOf(field(m, "choreId", "chore_id"))
		d.CompletedBy, _ = intOf(field(m, "completedBy", "completed_by"))
		d.Points, _ = intOf(field(m, "points"))
		out = append(out, d)
	}
	return out, nil
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil && t.Year() > 1 {
			return t
		}
	}
	return time.Time{}
}

// Board is what the people board shows besides the task list. Either
// half can be missing (a token without the scope, an older Donetick):
// its error says why.
type Board struct {
	Members    []Member
	MembersErr error
	Done       []Done
	DoneErr    error
	Since      time.Time
}

// BoardCache keeps the latest Board for one address and token for
// BoardTTL. Today's history starts at local midnight.
type BoardCache struct {
	Client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	key     [32]byte
	board   *Board
	fetched time.Time
}

// NewBoardCache returns a cache that asks Donetick with client.
func NewBoardCache(client *http.Client) *BoardCache {
	return &BoardCache{Client: client, now: time.Now}
}

// Get returns the board, asking Donetick (both halves at once) when the
// cached one is older than BoardTTL or from before midnight.
func (c *BoardCache) Get(ctx context.Context, base, token string) Board {
	key := sha256.Sum256([]byte(base + "\x00" + token))
	now := c.now()
	y, m, d := now.Date()
	since := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.board != nil && c.key == key && now.Sub(c.fetched) < BoardTTL && c.board.Since.Equal(since) {
		return *c.board
	}
	b := Board{Since: since}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		b.Members, b.MembersErr = Members(ctx, c.Client, base, token)
	}()
	go func() {
		defer wg.Done()
		b.Done, b.DoneErr = History(ctx, c.Client, base, token, since)
	}()
	wg.Wait()
	if ctx.Err() == nil {
		c.key, c.board, c.fetched = key, &b, now
	}
	return b
}

// Forget drops the cached board (after a task is ticked off).
func (c *BoardCache) Forget() {
	c.mu.Lock()
	c.board = nil
	c.mu.Unlock()
}
