// Package floorplan cleans a floor plan SVG uploaded for the Big Screen's
// Home Map so it can be drawn inline on the wall display.
//
// Only drawing survives: shapes, groups and text, with their geometry and
// presentation attributes. Scripts, styles, links, images, foreign
// objects, references (url(...), href), ids and classes are dropped, and
// style="" declarations are turned into the matching attributes (the
// page's CSP blocks inline styles). The result is a fresh document written
// from the parsed tokens, never the uploaded bytes.
package floorplan

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	// MaxUpload is the largest SVG accepted.
	MaxUpload = 2 << 20
	// maxElements and maxDepth bound the drawing.
	maxElements = 20000
	maxDepth    = 64
	svgNS       = "http://www.w3.org/2000/svg"
)

// ErrNotSVG is returned for anything that isn't an SVG drawing.
var ErrNotSVG = errors.New("that isn't an SVG drawing")

// The elements kept. Anything else is dropped with everything inside it.
var elements = map[string]bool{
	"svg": true, "g": true, "path": true, "line": true, "polyline": true, "polygon": true,
	"rect": true, "circle": true, "ellipse": true, "text": true, "tspan": true,
	"title": true, "desc": true,
}

// Elements whose character data is kept.
var textual = map[string]bool{"text": true, "tspan": true, "title": true, "desc": true}

// The attributes kept, on any kept element.
var attributes = map[string]bool{
	"x": true, "y": true, "x1": true, "y1": true, "x2": true, "y2": true,
	"cx": true, "cy": true, "r": true, "rx": true, "ry": true,
	"width": true, "height": true, "d": true, "points": true, "transform": true,
	"dx": true, "dy": true, "rotate": true,
	"fill": true, "fill-opacity": true, "fill-rule": true, "opacity": true,
	"stroke": true, "stroke-width": true, "stroke-linecap": true, "stroke-linejoin": true,
	"stroke-dasharray": true, "stroke-dashoffset": true, "stroke-opacity": true, "stroke-miterlimit": true,
	"font-size": true, "font-family": true, "font-weight": true, "font-style": true,
	"text-anchor": true, "dominant-baseline": true, "letter-spacing": true,
	"vector-effect": true, "display": true, "visibility": true,
}

// Attributes kept on the root only.
var rootAttributes = map[string]bool{"viewBox": true, "preserveAspectRatio": true}

// safeValue rejects references and anything that isn't plain drawing.
var unsafeValue = regexp.MustCompile(`(?i)url\s*\(|javascript:|expression\s*\(|[<>]|@import|\\`)

// Plan is a cleaned floor plan.
type Plan struct {
	// SVG is the cleaned document.
	SVG []byte
	// Width and Height are the drawing's size (its viewBox).
	Width, Height float64
}

// Clean parses an uploaded SVG and returns a cleaned copy.
func Clean(data []byte) (Plan, error) {
	if len(data) > MaxUpload {
		return Plan{}, fmt.Errorf("the SVG is larger than %d MB", MaxUpload>>20)
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	// Only the predefined XML entities; a DOCTYPE can't add any.
	dec.Entity = nil

	var out bytes.Buffer
	var plan Plan
	type frame struct {
		name string
		keep bool
	}
	var stack []frame
	count, root := 0, false
	skipping := 0 // depth inside a dropped element

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Plan{}, fmt.Errorf("%w: %v", ErrNotSVG, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) >= maxDepth {
				return Plan{}, errors.New("the SVG is nested too deeply")
			}
			name := t.Name.Local
			ns := t.Name.Space
			keep := skipping == 0 && elements[name] && (ns == "" || ns == svgNS)
			if !root {
				if name != "svg" || !keep {
					return Plan{}, ErrNotSVG
				}
			} else if name == "svg" {
				keep = false // no nested documents
			}
			stack = append(stack, frame{name, keep})
			if !keep {
				skipping++
				continue
			}
			count++
			if count > maxElements {
				return Plan{}, fmt.Errorf("the SVG has more than %d shapes", maxElements)
			}
			attrs := cleanAttrs(t.Attr, !root)
			if !root {
				root = true
				w, h, err := size(t.Attr)
				if err != nil {
					return Plan{}, err
				}
				plan.Width, plan.Height = w, h
				attrs = append([]xml.Attr{
					{Name: xml.Name{Local: "xmlns"}, Value: svgNS},
					{Name: xml.Name{Local: "viewBox"}, Value: fmt.Sprintf("%s %s %s %s", num(minX(t.Attr)), num(minY(t.Attr)), num(w), num(h))},
				}, withoutRootSize(attrs)...)
			}
			out.WriteByte('<')
			out.WriteString(name)
			for _, a := range attrs {
				out.WriteByte(' ')
				out.WriteString(a.Name.Local)
				out.WriteString(`="`)
				_ = xml.EscapeText(&out, []byte(a.Value))
				out.WriteByte('"')
			}
			out.WriteByte('>')
		case xml.EndElement:
			if len(stack) == 0 {
				return Plan{}, ErrNotSVG
			}
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if !f.keep {
				skipping--
				continue
			}
			out.WriteString("</")
			out.WriteString(f.name)
			out.WriteByte('>')
		case xml.CharData:
			if skipping > 0 || len(stack) == 0 || !textual[stack[len(stack)-1].name] {
				continue
			}
			_ = xml.EscapeText(&out, t)
		}
		// Comments, processing instructions and directives are dropped.
	}
	if !root || len(stack) != 0 {
		return Plan{}, ErrNotSVG
	}
	plan.SVG = out.Bytes()
	return plan, nil
}

// cleanAttrs keeps the allowed attributes and turns style="" into them.
func cleanAttrs(in []xml.Attr, nested bool) []xml.Attr {
	seen := map[string]bool{}
	var out []xml.Attr
	add := func(name, value string) {
		value = strings.TrimSpace(value)
		if seen[name] || value == "" || len(value) > 1<<16 || unsafeValue.MatchString(value) {
			return
		}
		if name != "d" && name != "points" && name != "transform" && len(value) > 200 {
			return
		}
		seen[name] = true
		out = append(out, xml.Attr{Name: xml.Name{Local: name}, Value: value})
	}
	// style="" wins over presentation attributes, as in a browser, so it
	// goes first and the attributes fill in what it doesn't set.
	for _, a := range in {
		if a.Name.Space != "" || a.Name.Local != "style" {
			continue
		}
		for _, decl := range strings.Split(a.Value, ";") {
			k, v, ok := strings.Cut(decl, ":")
			if !ok {
				continue
			}
			k = strings.ToLower(strings.TrimSpace(k))
			if attributes[k] && k != "d" && k != "points" && k != "transform" && !geometry[k] {
				add(k, v)
			}
		}
	}
	for _, a := range in {
		if a.Name.Space != "" {
			continue // xlink:href, inkscape:*, sodipodi:*, xml:space, xmlns:*
		}
		n := a.Name.Local
		if attributes[n] || (!nested && rootAttributes[n]) {
			add(n, a.Value)
		}
	}
	return out
}

// geometry attributes can't come from style.
var geometry = map[string]bool{"x": true, "y": true, "x1": true, "y1": true, "x2": true, "y2": true,
	"cx": true, "cy": true, "r": true, "rx": true, "ry": true, "width": true, "height": true, "dx": true, "dy": true, "rotate": true}

// withoutRootSize drops the root's width and height (the wall sizes it)
// and the viewBox, which is written fresh.
func withoutRootSize(attrs []xml.Attr) []xml.Attr {
	out := attrs[:0:0]
	for _, a := range attrs {
		switch a.Name.Local {
		case "width", "height", "viewBox":
			continue
		}
		out = append(out, a)
	}
	return out
}

func attr(attrs []xml.Attr, name string) string {
	for _, a := range attrs {
		if a.Name.Space == "" && a.Name.Local == name {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

func viewBox(attrs []xml.Attr) []float64 {
	f := strings.FieldsFunc(attr(attrs, "viewBox"), func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' })
	if len(f) != 4 {
		return nil
	}
	v := make([]float64, 4)
	for i, s := range f {
		x, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		v[i] = x
	}
	if v[2] <= 0 || v[3] <= 0 {
		return nil
	}
	return v
}

func minX(attrs []xml.Attr) float64 {
	if v := viewBox(attrs); v != nil {
		return v[0]
	}
	return 0
}

func minY(attrs []xml.Attr) float64 {
	if v := viewBox(attrs); v != nil {
		return v[1]
	}
	return 0
}

var lengthRe = regexp.MustCompile(`^([0-9]*\.?[0-9]+(?:[eE][-+]?[0-9]+)?)(px|pt|mm|cm|in)?$`)

// size is the drawing's width and height: its viewBox, else width and height.
func size(attrs []xml.Attr) (float64, float64, error) {
	if v := viewBox(attrs); v != nil {
		return v[2], v[3], nil
	}
	w, okW := length(attr(attrs, "width"))
	h, okH := length(attr(attrs, "height"))
	if !okW || !okH {
		return 0, 0, errors.New("the SVG needs a viewBox (or a width and height) so the map knows its size")
	}
	return w, h, nil
}

func length(s string) (float64, bool) {
	m := lengthRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
