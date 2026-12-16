package bigscreen

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func testHub() (*Hub, *time.Time) {
	h := NewHub()
	now := time.Unix(1_800_000_000, 0)
	h.now = func() time.Time { return now }
	return h, &now
}

func recv(t *testing.T, ch <-chan []byte) Event {
	t.Helper()
	select {
	case b := <-ch:
		var ev Event
		if err := json.Unmarshal(b, &ev); err != nil {
			t.Fatal(err)
		}
		return ev
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

func TestTimersAndBroadcast(t *testing.T) {
	h, now := testHub()
	ch, snap, cancel, err := h.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if len(snap) != 2 || !strings.Contains(string(snap[0]), `"timers":[]`) || !strings.Contains(string(snap[1]), `"state":"idle"`) {
		t.Fatalf("snapshot %s", snap)
	}

	ev, err := h.Apply(Action{Action: "start_timer", Seconds: 300, Label: "  Pasta \n "})
	if err != nil || ev.Type != "timers" || len(ev.Timers) != 1 || ev.Timers[0].Label != "Pasta" || ev.Timers[0].Seconds != 300 ||
		ev.Timers[0].Ends != now.Add(5*time.Minute).UnixMilli() {
		t.Fatalf("%+v %v", ev, err)
	}
	if got := recv(t, ch); len(got.Timers) != 1 {
		t.Fatalf("broadcast %+v", got)
	}
	h.Apply(Action{Action: "start_timer", Seconds: 60})
	recv(t, ch)
	if ts := h.Timers(); len(ts) != 2 || ts[0].Label != "Timer" {
		t.Fatalf("timers %+v", ts)
	}

	// Cancel by label, case-insensitively.
	if _, err := h.Apply(Action{Action: "cancel_timer", Label: "pasta"}); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, ch); len(got.Timers) != 1 {
		t.Fatalf("after cancel %+v", got)
	}
	// Finished timers linger for a minute, then go.
	*now = now.Add(3 * time.Minute)
	if len(h.Timers()) != 0 {
		t.Fatal("finished timer kept")
	}
	// Cancel everything; the empty list is still sent.
	h.Apply(Action{Action: "start_timer", Seconds: 10})
	recv(t, ch)
	h.Apply(Action{Action: "cancel_timer"})
	if b := string(mustRaw(t, ch)); !strings.Contains(b, `"timers":[]`) {
		t.Fatalf("empty list not sent: %s", b)
	}

	if ev, _ := h.Apply(Action{Action: "announce", Text: "Dinner is ready"}); ev.Seconds != 12 || ev.Text != "Dinner is ready" {
		t.Fatalf("announce %+v", ev)
	}
	recv(t, ch)
	if ev, _ := h.Apply(Action{Action: "refresh"}); ev.Target != "tasks" {
		t.Fatalf("refresh %+v", ev)
	}
	recv(t, ch)
	if ev, _ := h.Apply(Action{Action: "voice_state", State: "Listening"}); ev.State != "listening" {
		t.Fatalf("state %+v", ev)
	}
	recv(t, ch)
	// A new display gets the current state.
	_, snap2, cancel2, _ := h.Subscribe()
	defer cancel2()
	if !strings.Contains(string(snap2[1]), `"listening"`) {
		t.Fatalf("snapshot %s", snap2[1])
	}
}

func mustRaw(t *testing.T, ch <-chan []byte) []byte {
	t.Helper()
	select {
	case b := <-ch:
		return b
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	return nil
}

func TestRejects(t *testing.T) {
	h, _ := testHub()
	for name, a := range map[string]Action{
		"unknown":        {Action: "self_destruct"},
		"no seconds":     {Action: "start_timer"},
		"too long":       {Action: "start_timer", Seconds: 90000},
		"long label":     {Action: "start_timer", Seconds: 5, Label: strings.Repeat("x", 41)},
		"control":        {Action: "announce", Text: "a\x00b"},
		"empty announce": {Action: "announce"},
		"bad target":     {Action: "refresh", Target: "everything"},
		"bad state":      {Action: "voice_state", State: "dancing"},
		"no such timer":  {Action: "cancel_timer", ID: "nope"},
	} {
		if _, err := h.Apply(a); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for i := 0; i < MaxTimers; i++ {
		if _, err := h.Apply(Action{Action: "start_timer", Seconds: 60}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Apply(Action{Action: "start_timer", Seconds: 60}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("11th timer: %v", err)
	}
}

func TestSubscriberLimit(t *testing.T) {
	h, _ := testHub()
	var cancels []func()
	for i := 0; i < MaxSubscribers; i++ {
		_, _, c, err := h.Subscribe()
		if err != nil {
			t.Fatal(err)
		}
		cancels = append(cancels, c)
	}
	if _, _, _, err := h.Subscribe(); !errors.Is(err, ErrTooMany) {
		t.Fatalf("over the limit: %v", err)
	}
	cancels[0]()
	cancels[0]() // twice is fine
	if h.Subscribers() != MaxSubscribers-1 {
		t.Fatalf("%d subscribers", h.Subscribers())
	}
	if _, _, _, err := h.Subscribe(); err != nil {
		t.Fatal(err)
	}
}
