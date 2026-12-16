// Package bigscreen holds the /big-screen wall display's live state: the
// timers and announcements a voice assistant pushes through the webhook,
// the assistant's state (idle, listening, thinking, speaking), and the
// subscribers (open wall displays, over Server-Sent Events) they're
// broadcast to. It's all in memory: a restart clears running timers.
package bigscreen

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits on what the webhook may push.
const (
	MaxTimers      = 10
	MaxTimerLen    = 24 * time.Hour
	MaxLabelLen    = 40
	MaxAnnounceLen = 280
	// DefaultAnnounce is how long an announcement shows without "seconds".
	DefaultAnnounce = 12 * time.Second
	MaxAnnounce     = 5 * time.Minute
	// MaxSubscribers bounds open wall displays (each holds a connection).
	MaxSubscribers = 32
	// FinishedKeep is how long a finished timer stays listed, so a display
	// that connects just after still shows it ringing.
	FinishedKeep = time.Minute
)

// Voice assistant states.
var VoiceStates = []string{"idle", "listening", "thinking", "speaking"}

// Action is a webhook request, e.g. {"action": "start_timer", "seconds":
// 300, "label": "Pasta"}.
type Action struct {
	Action string `json:"action"`
	// start_timer: Seconds and Label; cancel_timer: ID or Label (neither
	// cancels every timer).
	Seconds float64 `json:"seconds,omitempty"`
	Label   string  `json:"label,omitempty"`
	ID      string  `json:"id,omitempty"`
	// announce: Text, shown for Seconds (DefaultAnnounce when 0).
	Text string `json:"text,omitempty"`
	// refresh: Target is "tasks" (default), "calendar", "map", "front"
	// (the front page's words) or "page".
	Target string `json:"target,omitempty"`
	// voice_state: State is one of VoiceStates.
	State string `json:"state,omitempty"`
}

// Timer is a running (or just finished) countdown.
type Timer struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Seconds int    `json:"seconds"` // its full length
	// Ends is when it rings, in Unix milliseconds.
	Ends int64 `json:"ends"`
}

// Event is what wall displays are sent; Type says which fields are set.
type Event struct {
	Type string `json:"type"` // "timers", "announce", "refresh" or "voice_state"
	// Now is the server's clock (Unix ms), so displays can correct for
	// their own clock being off.
	Now     int64   `json:"now"`
	Timers  []Timer `json:"timers,omitempty"` // with Type "timers" it's always there, even empty
	Text    string  `json:"text,omitempty"`
	Seconds int     `json:"seconds,omitempty"`
	Target  string  `json:"target,omitempty"`
	State   string  `json:"state,omitempty"`
	// Rev is The Note's new revision, with Type "note".
	Rev int64 `json:"rev,omitempty"`
}

// ErrInvalid wraps problems with an Action.
var ErrInvalid = errors.New("invalid action")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// ErrTooMany means MaxSubscribers displays are already connected.
var ErrTooMany = errors.New("too many wall displays are connected")

// Hub is the live state and its subscribers. The zero value is not
// usable; call NewHub.
type Hub struct {
	now func() time.Time

	mu     sync.Mutex
	subs   map[chan []byte]struct{}
	timers map[string]Timer
	state  string
}

// NewHub returns an empty hub.
func NewHub() *Hub {
	return &Hub{now: time.Now, subs: map[chan []byte]struct{}{}, timers: map[string]Timer{}, state: "idle"}
}

// Subscribe adds a display. It gets the current timers and voice state
// first (in snapshot), then every event on ch. cancel removes it.
func (h *Hub) Subscribe() (ch <-chan []byte, snapshot [][]byte, cancel func(), err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= MaxSubscribers {
		return nil, nil, nil, ErrTooMany
	}
	c := make(chan []byte, 16)
	h.subs[c] = struct{}{}
	now := h.now()
	snapshot = [][]byte{
		encode(Event{Type: "timers", Now: now.UnixMilli(), Timers: h.timersLocked(now)}),
		encode(Event{Type: "voice_state", Now: now.UnixMilli(), State: h.state}),
	}
	var once sync.Once
	return c, snapshot, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, c)
			h.mu.Unlock()
		})
	}, nil
}

// Subscribers is how many displays are connected.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Timers lists the timers, soonest first.
func (h *Hub) Timers() []Timer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.timersLocked(h.now())
}

// Apply validates a and broadcasts what it does. It returns the event
// sent.
func (h *Hub) Apply(a Action) (Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	ev := Event{Now: now.UnixMilli()}
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "start_timer", "timer":
		d := time.Duration(a.Seconds * float64(time.Second))
		if d < time.Second || d > MaxTimerLen {
			return ev, invalid("seconds must be between 1 and %d", int(MaxTimerLen/time.Second))
		}
		label, err := cleanText("label", a.Label, MaxLabelLen)
		if err != nil {
			return ev, err
		}
		if label == "" {
			label = "Timer"
		}
		live := h.timersLocked(now)
		running := 0
		for _, t := range live {
			if t.Ends > now.UnixMilli() {
				running++
			}
		}
		if running >= MaxTimers {
			return ev, invalid("there are already %d timers running", MaxTimers)
		}
		t := Timer{ID: newID(), Label: label, Seconds: int(d.Round(time.Second) / time.Second), Ends: now.Add(d).UnixMilli()}
		h.timers[t.ID] = t
		ev.Type, ev.Timers = "timers", h.timersLocked(now)
	case "cancel_timer", "stop_timer":
		id := strings.TrimSpace(a.ID)
		label := strings.TrimSpace(a.Label)
		n := 0
		for k, t := range h.timers {
			if (id == "" && label == "") || t.ID == id || (id == "" && strings.EqualFold(t.Label, label)) {
				delete(h.timers, k)
				n++
			}
		}
		if n == 0 && (id != "" || label != "") {
			return ev, invalid("there's no such timer")
		}
		ev.Type, ev.Timers = "timers", h.timersLocked(now)
	case "announce":
		text, err := cleanText("text", a.Text, MaxAnnounceLen)
		if err != nil {
			return ev, err
		}
		if text == "" {
			return ev, invalid("an announcement needs text")
		}
		d := DefaultAnnounce
		if a.Seconds != 0 {
			d = time.Duration(a.Seconds * float64(time.Second))
			if d < time.Second || d > MaxAnnounce {
				return ev, invalid("an announcement shows for 1 to %d seconds", int(MaxAnnounce/time.Second))
			}
		}
		ev.Type, ev.Text, ev.Seconds = "announce", text, int(d.Round(time.Second)/time.Second)
	case "refresh":
		target := strings.ToLower(strings.TrimSpace(a.Target))
		if target == "" {
			target = "tasks"
		}
		if target != "tasks" && target != "page" && target != "calendar" && target != "map" && target != "front" {
			return ev, invalid("refresh target must be \"tasks\", \"calendar\", \"map\", \"front\" or \"page\"")
		}
		ev.Type, ev.Target = "refresh", target
	case "voice_state", "state":
		state := strings.ToLower(strings.TrimSpace(a.State))
		if !validState(state) {
			return ev, invalid("state must be one of %s", strings.Join(VoiceStates, ", "))
		}
		h.state = state
		ev.Type, ev.State = "voice_state", state
	default:
		return ev, invalid("unknown action %q (use start_timer, cancel_timer, announce, refresh, voice_state, tonight_supper or notice)", a.Action)
	}
	h.broadcastLocked(encode(ev))
	return ev, nil
}

func validState(s string) bool {
	for _, v := range VoiceStates {
		if s == v {
			return true
		}
	}
	return false
}

// timersLocked drops long-finished timers and lists the rest.
func (h *Hub) timersLocked(now time.Time) []Timer {
	cut := now.Add(-FinishedKeep).UnixMilli()
	out := make([]Timer, 0, len(h.timers))
	for k, t := range h.timers {
		if t.Ends < cut {
			delete(h.timers, k)
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Ends != out[j].Ends {
			return out[i].Ends < out[j].Ends
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// NoteChanged tells every display The Note is now at revision rev, so
// they read it again.
func (h *Hub) NoteChanged(rev int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastLocked(encode(Event{Type: "note", Now: h.now().UnixMilli(), Rev: rev}))
}

// broadcastLocked sends msg to every display; one that isn't keeping up
// misses it rather than holding everyone else up.
func (h *Hub) broadcastLocked(msg []byte) {
	for c := range h.subs {
		select {
		case c <- msg:
		default:
		}
	}
}

// encode turns ev into JSON. An empty timer list is still sent (as []),
// so displays clear theirs.
func encode(ev Event) []byte {
	if ev.Type != "timers" {
		b, _ := json.Marshal(ev)
		return b
	}
	type timers Event // without the omitempty on Timers
	b, _ := json.Marshal(struct {
		timers
		Timers []Timer `json:"timers"`
	}{timers(ev), append([]Timer{}, ev.Timers...)})
	return b
}

func cleanText(what, s string, max int) (string, error) {
	s = strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
	if strings.ContainsFunc(s, unicode.IsControl) {
		return "", invalid("the %s contains control characters", what)
	}
	if utf8.RuneCountInString(s) > max {
		return "", invalid("the %s is longer than %d characters", what, max)
	}
	return s, nil
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
