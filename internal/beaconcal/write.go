package beaconcal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Writing events. BeaconCal API keys are read-only unless an administrator
// gives them write access ("Read & Write" in BeaconCal's Admin → API Keys);
// a write key can then create and delete single events on its calendars,
// and BeaconCal writes them through to the CalDAV server.

// CalendarsPath lists the calendars a key may use.
const CalendarsPath = "/api/v1/calendars"

// ErrReadOnlyKey is a write with a key that only has read access.
var ErrReadOnlyKey = errors.New("the BeaconCal API key is read-only")

// WriteError is BeaconCal refusing a write. Message is BeaconCal's own
// explanation (never the key).
type WriteError struct {
	Status  int
	Code    string // BeaconCal's error code, like "read_only_key" or "invalid_argument"
	Message string
}

func (e *WriteError) Error() string {
	switch {
	case e.Code == "read_only_key":
		return "the BeaconCal API key is read-only: in BeaconCal, open Admin → API Keys and give it Read & Write access"
	case e.Status == http.StatusUnauthorized:
		return "BeaconCal refused the API key"
	case e.Status == http.StatusForbidden:
		return "the BeaconCal API key isn't allowed to write to that calendar"
	case e.Status == http.StatusMethodNotAllowed:
		return "this BeaconCal doesn't accept new events yet: update it to a version with API write access"
	case e.Message != "":
		return "BeaconCal: " + e.Message
	}
	return fmt.Sprintf("BeaconCal answered %d", e.Status)
}

// Is makes errors.Is(err, ErrReadOnlyKey) work.
func (e *WriteError) Is(target error) bool {
	return target == ErrReadOnlyKey && e.Code == "read_only_key"
}

// BadInput is whether BeaconCal turned down what was sent (400), rather
// than the key or the connection.
func (e *WriteError) BadInput() bool { return e.Status == http.StatusBadRequest }

// NewEvent is an event to create. Timed events have RFC 3339 Start and
// End; all-day events have YYYY-MM-DD dates with End exclusive.
type NewEvent struct {
	CalendarID  int64  `json:"calendar_id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	AllDay      bool   `json:"all_day"`
	Start       string `json:"start"`
	End         string `json:"end"`
}

// Calendar is a calendar the key may use.
type Calendar struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// Access is what a key may do.
type Access string

const (
	AccessWrite       Access = "write"       // it can create and delete events
	AccessRead        Access = "read"        // read-only key
	AccessUnsupported Access = "unsupported" // BeaconCal too old for writes
)

func call(ctx context.Context, client *http.Client, method, url, key string, body any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return errors.New("the BeaconCal address isn't usable")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("BeaconCal didn't answer in time")
		}
		return errors.New("couldn't reach BeaconCal")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody))
	if err != nil {
		return errors.New("the connection broke while reading BeaconCal's answer")
	}
	if resp.StatusCode >= 300 {
		var b struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &b)
		return &WriteError{Status: resp.StatusCode, Code: b.Error.Code, Message: apiMessage(raw)}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return errors.New("BeaconCal's answer wasn't what was expected")
		}
	}
	return nil
}

// CreateEvent adds an event; BeaconCal writes it to the CalDAV server
// first and answers with the stored event.
func CreateEvent(ctx context.Context, client *http.Client, base, key string, ev NewEvent) (Event, error) {
	var out struct {
		Event *Event `json:"event"`
	}
	if err := call(ctx, client, http.MethodPost, TrimAPIPath(base)+EventsPath, key, ev, &out); err != nil {
		return Event{}, err
	}
	if out.Event == nil || out.Event.ID <= 0 {
		return Event{}, errors.New("BeaconCal's answer had no event in it")
	}
	return *out.Event, nil
}

// DeleteEvent removes an event (and its copy on the CalDAV server).
func DeleteEvent(ctx context.Context, client *http.Client, base, key string, id int64) error {
	return call(ctx, client, http.MethodDelete, TrimAPIPath(base)+EventsPath+"/"+strconv.FormatInt(id, 10), key, nil, nil)
}

// Calendars lists the calendars the key was granted.
func Calendars(ctx context.Context, client *http.Client, base, key string) ([]Calendar, error) {
	var out struct {
		Calendars []Calendar `json:"calendars"`
	}
	if err := call(ctx, client, http.MethodGet, TrimAPIPath(base)+CalendarsPath, key, nil, &out); err != nil {
		return nil, err
	}
	return out.Calendars, nil
}

// CheckAccess finds out whether key may write, without changing anything:
// it asks to delete event 0, which a write key gets a 400 for (no such
// id), a read-only key 403 read_only_key, and a BeaconCal without write
// support 405.
func CheckAccess(ctx context.Context, client *http.Client, base, key string) (Access, error) {
	err := DeleteEvent(ctx, client, base, key, 0)
	var we *WriteError
	switch {
	case err == nil:
		return AccessWrite, nil // not expected, but it took the request
	case !errors.As(err, &we):
		return "", err
	case we.Code == "read_only_key":
		return AccessRead, nil
	case we.Status == http.StatusBadRequest || we.Status == http.StatusNotFound:
		return AccessWrite, nil
	case we.Status == http.StatusMethodNotAllowed:
		return AccessUnsupported, nil
	}
	return "", err
}

// Timestamp formats t the way BeaconCal's write API takes it.
func Timestamp(t time.Time) string { return t.Format(time.RFC3339) }
