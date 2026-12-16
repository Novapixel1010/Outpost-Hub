// Package donetick reads tasks ("chores") from a Donetick server's
// external API, GET <base>/eapi/v1/chore with the "secretkey" header, and
// picks the most important few to show on the dashboard.
//
// The API's JSON has changed between Donetick versions, so parsing is
// lenient: field names are matched case-insensitively and in camelCase
// or snake_case, numbers may arrive as strings, and the list may be bare
// or wrapped in {"res": [...]}.
package donetick

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// ChorePath is the external API's chore list, under the base URL.
	ChorePath = "/eapi/v1/chore"
	// Timeout bounds one request to Donetick.
	Timeout = 4 * time.Second
	// MaxBody caps how much of a response is read.
	MaxBody = 2 << 20
	// MaxNameLen caps a task name as shown.
	MaxNameLen = 120
)

// Task is a chore as the dashboard shows it.
type Task struct {
	ID   int64
	Name string
	// Due is the next due date; zero when the task has none.
	Due time.Time
	// Priority is 1 (highest) to 4; 0 means none.
	Priority int
	// AssignedTo is the Donetick user id the task is assigned to (0 when
	// none), and Assignees everyone who takes turns at it.
	AssignedTo int64
	Assignees  []int64
}

// For reports whether the task is the Donetick user uid's: assigned to
// them, or (with no one assigned) one they take turns at.
func (t Task) For(uid int64) bool {
	if t.AssignedTo != 0 {
		return t.AssignedTo == uid
	}
	for _, a := range t.Assignees {
		if a == uid {
			return true
		}
	}
	return false
}

// Error kinds, for messages in the Admin panel.
var (
	ErrUnauthorized = errors.New("Donetick refused the API token")
	ErrNotFound     = errors.New("no Donetick API at that address (check the URL and that the external API is on)")
	ErrTooLarge     = errors.New("Donetick's answer was too large")
	ErrBadResponse  = errors.New("Donetick's answer wasn't a task list")
)

// NormalizeURL checks a base URL and trims it: http or https, a host, no
// user name or password, query or fragment, and no trailing slash.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("enter Donetick's address, like https://donetick.example.com")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%q isn't a valid URL", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("the address must start with http:// or https://")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("the address needs a host name, like https://donetick.example.com")
	}
	if u.User != nil {
		return "", errors.New("leave the user name and password out of the address; use the API token field")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", errors.New("the address can't have a ? query or # fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// Fetch reads every chore from base (as NormalizeURL returns it). The
// token is only ever sent in the secretkey header, never logged or put in
// an error.
func Fetch(ctx context.Context, client *http.Client, base, token string) ([]Task, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+ChorePath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("secretkey", token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the repeated URL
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
	return Parse(body)
}

// Complete marks the chore id done: POST <base>/eapi/v1/chore/<id>/complete
// with the secretkey header, as Fetch. A completedBy above 0 credits that
// Donetick user (and their points); otherwise the token's owner.
func Complete(ctx context.Context, client *http.Client, base, token string, id, completedBy int64) error {
	if id <= 0 {
		return errors.New("that task has no id")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	u := fmt.Sprintf("%s%s/%d/complete", base, ChorePath, id)
	if completedBy > 0 {
		u += fmt.Sprintf("?completedBy=%d", completedBy)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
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
			return fmt.Errorf("Donetick didn't answer within %s", Timeout)
		}
		return fmt.Errorf("couldn't reach Donetick: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound:
		return errors.New("Donetick doesn't know that task any more")
	case resp.StatusCode == http.StatusBadRequest:
		return &RefusedError{Message: errorMessage(body)}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("Donetick answered %s", resp.Status)
	}
	return nil
}

// RefusedError is Donetick turning a completion down (400), such as
// "User is not assigned to chore" or "Chore is out of completion window".
type RefusedError struct{ Message string }

func (e *RefusedError) Error() string {
	if e.Message == "" {
		return "Donetick refused it"
	}
	return "Donetick refused it: " + e.Message
}

// Friendly says why, in words for the wall, for the person named who.
func (e *RefusedError) Friendly(who string) string {
	m := strings.ToLower(e.Message)
	switch {
	case strings.Contains(m, "not assigned"):
		return "Donetick says " + who + " isn't assigned to that task."
	case strings.Contains(m, "completion window"):
		return "It's too early to tick that off. Donetick will allow it closer to when it's due."
	case e.Message != "":
		return "Donetick didn't take that: " + e.Message
	}
	return "Donetick didn't take that."
}

// errorMessage pulls the message out of a Donetick error body
// ({"error": "..."} or {"message": "..."}), keeping it short.
func errorMessage(body []byte) string {
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil {
		return ""
	}
	for _, k := range []string{"error", "message", "msg"} {
		if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
			v = strings.TrimSpace(v)
			if len(v) > 160 {
				v = v[:160]
			}
			return v
		}
	}
	return ""
}

// Parse reads a chore list, keeping the active, unfinished ones.
func Parse(body []byte) ([]Task, error) {
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, ErrBadResponse
	}
	list, ok := raw.([]any)
	if !ok {
		obj, isObj := raw.(map[string]any)
		if !isObj {
			return nil, ErrBadResponse
		}
		for _, k := range []string{"res", "data", "chores", "items", "result"} {
			if l, ok2 := field(obj, k).([]any); ok2 {
				list, ok = l, true
				break
			}
		}
		if !ok {
			return nil, ErrBadResponse
		}
	}
	tasks := make([]Task, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if b, ok := boolOf(field(m, "isActive", "is_active", "active")); ok && !b {
			continue
		}
		if b, ok := boolOf(field(m, "isCompleted", "is_completed", "completed", "isArchived", "is_archived", "archived", "isDeleted", "deleted")); ok && b {
			continue
		}
		name := cleanName(stringOf(field(m, "name", "title")))
		if name == "" {
			continue
		}
		t := Task{Name: name}
		t.ID, _ = intOf(field(m, "id", "choreId", "chore_id"))
		if p, ok := intOf(field(m, "priority")); ok && p >= 1 && p <= 4 {
			t.Priority = int(p)
		} else if s := strings.TrimPrefix(strings.ToUpper(stringOf(field(m, "priority"))), "P"); s != "" {
			if p, err := strconv.Atoi(s); err == nil && p >= 1 && p <= 4 {
				t.Priority = p
			}
		}
		if s := stringOf(field(m, "nextDueDate", "next_due_date", "dueDate", "due_date", "due")); s != "" {
			for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
				if d, err := time.Parse(layout, s); err == nil && d.Year() > 1 {
					t.Due = d
					break
				}
			}
		}
		t.AssignedTo, _ = intOf(field(m, "assignedTo", "assigned_to", "assignee", "assigneeId", "assignee_id"))
		if list, ok := field(m, "assignees").([]any); ok {
			for _, a := range list {
				var id int64
				var ok bool
				if am, isMap := a.(map[string]any); isMap {
					id, ok = intOf(field(am, "userId", "user_id", "id"))
				} else {
					id, ok = intOf(a)
				}
				if ok && id > 0 {
					t.Assignees = append(t.Assignees, id)
				}
			}
		}
		tasks = append(tasks, t)
	}
	return tasks, nil
}

// Top sorts tasks into the order the dashboard shows them and returns at
// most n: prioritised tasks first (P1 before P2, …), then by due date
// (earliest, including overdue, first; no due date last), then by name
// and ID so the order never jumps around.
func Top(tasks []Task, n int) []Task {
	out := append([]Task(nil), tasks...)
	rank := func(p int) int {
		if p == 0 {
			return 99
		}
		return p
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ra, rb := rank(a.Priority), rank(b.Priority); ra != rb {
			return ra < rb
		}
		if a.Due.IsZero() != b.Due.IsZero() {
			return !a.Due.IsZero()
		}
		if !a.Due.Equal(b.Due) {
			return a.Due.Before(b.Due)
		}
		if la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name); la != lb {
			return la < lb
		}
		return a.ID < b.ID
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// field looks up the first of keys present in m, ignoring case and
// underscores.
func field(m map[string]any, keys ...string) any {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	for mk, v := range m {
		for _, k := range keys {
			if v != nil && norm(mk) == norm(k) {
				return v
			}
		}
	}
	return nil
}

func stringOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func intOf(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), x == float64(int64(x))
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	}
	return 0, false
}

func boolOf(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case float64:
		return x != 0, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		return b, err == nil
	}
	return false, false
}

func cleanName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > MaxNameLen {
		s = strings.TrimSpace(string(r[:MaxNameLen-1])) + "…"
	}
	return s
}
