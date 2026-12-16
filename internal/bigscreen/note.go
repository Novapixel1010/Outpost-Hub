package bigscreen

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The Note is the family's handwritten note on the wall: lines drawn with
// a finger, kept until someone clears it. A line is a list of points from
// 0 to 1000 across and down the sheet (so any size of screen draws it the
// same), with its pen: one of NoteInks or the eraser, and a width.
//
// Every change names what it's about (a line's id, a clear's id), so a
// change the wall sends twice (a retry after a lost answer) happens once.
const (
	MaxNoteStrokes  = 400
	MaxStrokePoints = 2000
	// MaxNoteBytes caps the note's JSON, so nobody can fill the database
	// from the wall.
	MaxNoteBytes = 160 << 10
	// UnclearFor is how long after a clear the wall can bring the note back.
	UnclearFor = 60 * time.Second
	// NoteEraser is the eraser's pen: it rubs out the ink drawn before it.
	NoteEraser   = "erase"
	maxNoteID    = 64
	maxNoteCoord = 1000
)

// NoteInks are the pens' colours, by name.
var NoteInks = []string{"black", "blue", "red", "green", "gold"}

// Stroke is one line of the note.
type Stroke struct {
	ID string   `json:"id"`
	P  [][2]int `json:"p"`
	C  string   `json:"c"`
	W  int      `json:"w"`
}

// Cleared is the last cleared note, while it can be brought back.
type Cleared struct {
	Op      string    `json:"op"`
	At      time.Time `json:"at"`
	Strokes []Stroke  `json:"strokes"`
}

// ErrNoteFull says the note can't take another line.
var ErrNoteFull = errors.New("the note is full: clear it to write more")

// NoteOp is a change the wall sends.
type NoteOp struct {
	Op     string  `json:"op"` // "stroke", "undo", "clear" or "unclear"
	Stroke *Stroke `json:"stroke,omitempty"`
	ID     string  `json:"id,omitempty"` // undo: the line; clear, unclear: the clear
}

func validNoteID(id string) bool {
	if id == "" || len(id) > maxNoteID {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// CheckStroke reports what's wrong with a line, if anything.
func CheckStroke(s Stroke) error {
	if !validNoteID(s.ID) {
		return fmt.Errorf("a line needs an id of up to %d letters, digits, - or _", maxNoteID)
	}
	if len(s.P) == 0 || len(s.P) > MaxStrokePoints {
		return fmt.Errorf("a line has 1 to %d points", MaxStrokePoints)
	}
	for _, p := range s.P {
		if p[0] < 0 || p[0] > maxNoteCoord || p[1] < 0 || p[1] > maxNoteCoord {
			return fmt.Errorf("a line's points go from 0 to %d", maxNoteCoord)
		}
	}
	ok := s.C == NoteEraser
	for _, ink := range NoteInks {
		ok = ok || s.C == ink
	}
	if !ok {
		return fmt.Errorf("unknown pen %q", s.C)
	}
	if s.W < 1 || s.W > 3 {
		return errors.New("a line's width is 1, 2 or 3")
	}
	return nil
}

// ParseStrokes reads stored lines; a stored line that isn't one is left out.
func ParseStrokes(raw string) []Stroke {
	var all []Stroke
	if json.Unmarshal([]byte(raw), &all) != nil {
		return []Stroke{}
	}
	out := all[:0]
	for _, s := range all {
		if CheckStroke(s) == nil {
			out = append(out, s)
		}
	}
	return out
}

func parseCleared(raw string) *Cleared {
	if raw == "" {
		return nil
	}
	var c Cleared
	if json.Unmarshal([]byte(raw), &c) != nil {
		return nil
	}
	c.Strokes = ParseStrokes(mustJSON(c.Strokes))
	return &c
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ApplyNote applies op to the stored note (strokes and cleared as JSON),
// returning the new JSON and whether anything changed. A malformed op is
// an ErrInvalid error; a full note is ErrNoteFull.
func ApplyNote(strokesJSON, clearedJSON string, op NoteOp, now time.Time) (string, string, bool, error) {
	strokes := ParseStrokes(strokesJSON)
	cleared := parseCleared(clearedJSON)
	has := func(id string) int {
		for i, s := range strokes {
			if s.ID == id {
				return i
			}
		}
		return -1
	}
	switch op.Op {
	case "stroke":
		if op.Stroke == nil {
			return "", "", false, invalid("a stroke op needs a stroke")
		}
		if err := CheckStroke(*op.Stroke); err != nil {
			return "", "", false, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if has(op.Stroke.ID) >= 0 {
			return strokesJSON, clearedJSON, false, nil // sent twice
		}
		if len(strokes) >= MaxNoteStrokes {
			return "", "", false, ErrNoteFull
		}
		strokes = append(strokes, *op.Stroke)
		out := mustJSON(strokes)
		if len(out) > MaxNoteBytes {
			return "", "", false, ErrNoteFull
		}
		return out, clearedJSON, true, nil
	case "undo":
		i := has(op.ID)
		if i < 0 {
			return strokesJSON, clearedJSON, false, nil // gone already
		}
		strokes = append(strokes[:i], strokes[i+1:]...)
		return mustJSON(strokes), clearedJSON, true, nil
	case "clear":
		if !validNoteID(op.ID) {
			return "", "", false, invalid("a clear needs an id")
		}
		if cleared != nil && cleared.Op == op.ID {
			return strokesJSON, clearedJSON, false, nil // sent twice
		}
		if len(strokes) == 0 {
			return strokesJSON, clearedJSON, false, nil
		}
		c := Cleared{Op: op.ID, At: now.UTC(), Strokes: strokes}
		return "[]", mustJSON(c), true, nil
	case "unclear":
		if cleared == nil || cleared.Op != op.ID || now.Sub(cleared.At) > UnclearFor {
			return strokesJSON, clearedJSON, false, nil // too late, or done already
		}
		// Lines written since the clear stay, on top.
		back := append(cleared.Strokes, strokes...)
		if len(back) > MaxNoteStrokes {
			back = back[:MaxNoteStrokes]
		}
		return mustJSON(back), "", true, nil
	}
	return "", "", false, invalid("unknown note op %q", op.Op)
}
