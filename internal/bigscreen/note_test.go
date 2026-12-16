package bigscreen

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func line(id string) *Stroke {
	return &Stroke{ID: id, P: [][2]int{{0, 0}, {500, 500}, {1000, 1000}}, C: "blue", W: 2}
}

func TestApplyNote(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	s, c := "[]", ""
	apply := func(op NoteOp, at time.Time) bool {
		t.Helper()
		ns, nc, changed, err := ApplyNote(s, c, op, at)
		if err != nil {
			t.Fatalf("%+v: %v", op, err)
		}
		s, c = ns, nc
		return changed
	}
	if !apply(NoteOp{Op: "stroke", Stroke: line("a")}, now) || apply(NoteOp{Op: "stroke", Stroke: line("a")}, now) {
		t.Fatal("a line sent twice is one line")
	}
	apply(NoteOp{Op: "stroke", Stroke: line("b")}, now)
	if n := len(ParseStrokes(s)); n != 2 {
		t.Fatalf("%d lines", n)
	}
	if !apply(NoteOp{Op: "undo", ID: "b"}, now) || apply(NoteOp{Op: "undo", ID: "b"}, now) {
		t.Fatal("undo once")
	}
	if !apply(NoteOp{Op: "clear", ID: "c1"}, now) || s != "[]" || apply(NoteOp{Op: "clear", ID: "c1"}, now) {
		t.Fatalf("clear: %s %s", s, c)
	}
	apply(NoteOp{Op: "stroke", Stroke: line("z")}, now)
	if apply(NoteOp{Op: "unclear", ID: "other"}, now) {
		t.Fatal("unclear of another clear")
	}
	if !apply(NoteOp{Op: "unclear", ID: "c1"}, now.Add(10*time.Second)) || c != "" {
		t.Fatal("unclear")
	}
	if got := ParseStrokes(s); len(got) != 2 || got[0].ID != "a" || got[1].ID != "z" {
		t.Fatalf("after unclear: %+v", got)
	}
	apply(NoteOp{Op: "clear", ID: "c2"}, now)
	if apply(NoteOp{Op: "unclear", ID: "c2"}, now.Add(UnclearFor+time.Second)) {
		t.Fatal("unclear too late")
	}

	for _, bad := range []NoteOp{
		{Op: "stroke"},
		{Op: "stroke", Stroke: &Stroke{ID: "x y", P: [][2]int{{1, 1}}, C: "blue", W: 1}},
		{Op: "stroke", Stroke: &Stroke{ID: "x", P: [][2]int{{1, 1001}}, C: "blue", W: 1}},
		{Op: "stroke", Stroke: &Stroke{ID: "x", P: [][2]int{{1, 1}}, C: "pink", W: 1}},
		{Op: "stroke", Stroke: &Stroke{ID: "x", P: [][2]int{{1, 1}}, C: "erase", W: 4}},
		{Op: "stroke", Stroke: &Stroke{ID: "x", C: "red", W: 1}},
		{Op: "clear"},
		{Op: "scribble"},
	} {
		if _, _, _, err := ApplyNote("[]", "", bad, now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}

	// Full: by lines, and by size.
	s, c = "[]", ""
	for i := 0; i < MaxNoteStrokes; i++ {
		apply(NoteOp{Op: "stroke", Stroke: &Stroke{ID: "l" + strings.Repeat("x", i%3) + itoa(i), P: [][2]int{{1, 1}}, C: "red", W: 1}}, now)
	}
	if _, _, _, err := ApplyNote(s, c, NoteOp{Op: "stroke", Stroke: line("more")}, now); !errors.Is(err, ErrNoteFull) {
		t.Fatalf("401st line: %v", err)
	}
	big := &Stroke{ID: "big", C: "red", W: 1}
	for i := 0; i < MaxStrokePoints; i++ {
		big.P = append(big.P, [2]int{1000, 1000})
	}
	s = "[]"
	var err error
	for i := 0; err == nil && i < 50; i++ {
		b := *big
		b.ID = "big" + itoa(i)
		var ns string
		ns, _, _, err = ApplyNote(s, "", NoteOp{Op: "stroke", Stroke: &b}, now)
		if err == nil {
			s = ns
		}
	}
	if !errors.Is(err, ErrNoteFull) || len(s) > MaxNoteBytes {
		t.Fatalf("size cap: %v %d", err, len(s))
	}
}

func itoa(i int) string {
	const d = "0123456789"
	if i < 10 {
		return d[i : i+1]
	}
	return itoa(i/10) + d[i%10:i%10+1]
}
