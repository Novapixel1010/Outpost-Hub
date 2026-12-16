package floorplan

import (
	"errors"
	"strings"
	"testing"
)

func TestCleanKeepsDrawing(t *testing.T) {
	in := `<?xml version="1.0"?>
<!-- Inkscape -->
<svg xmlns="http://www.w3.org/2000/svg" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape"
  width="800px" height="600px" viewBox="0 0 400 300" inkscape:version="1.3" id="svg1" class="x">
  <title>Ground floor &amp; garden</title>
  <g inkscape:label="walls" style="stroke:#222;stroke-width:3;fill:none" fill="red">
    <path d="M10 10 H390 V290 H10 Z"/>
    <line x1="200" y1="10" x2="200" y2="290" stroke="blue"/>
  </g>
  <text x="100" y="150" style="font-size:18px">Kitchen</text>
</svg>`
	p, err := Clean([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	got := string(p.SVG)
	if p.Width != 400 || p.Height != 300 {
		t.Errorf("size %vx%v", p.Width, p.Height)
	}
	for _, want := range []string{`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 300">`, `<title>Ground floor &amp; garden</title>`,
		`<g stroke="#222" stroke-width="3" fill="none">`, `<path d="M10 10 H390 V290 H10 Z">`, `stroke="blue"`, `font-size="18px"`, `>Kitchen</text>`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	for _, bad := range []string{"inkscape", " id=", "class=", `width="800px"`, "style=", "<!--", `fill="red"`} {
		if strings.Contains(got, bad) {
			t.Errorf("kept %q:\n%s", bad, got)
		}
	}
}

func TestCleanDropsActiveContent(t *testing.T) {
	in := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10" onload="alert(1)">
  <script>alert(1)</script>
  <style>path{fill:red}</style>
  <foreignObject><div xmlns="http://www.w3.org/1999/xhtml"><img src="x" onerror="alert(1)"/></div></foreignObject>
  <a href="javascript:alert(1)"><rect width="5" height="5"/></a>
  <image xlink:href="https://evil.example/x.png"/>
  <use xlink:href="#p"/>
  <rect width="5" height="5" fill="url(#g)" onclick="alert(1)" stroke="url(https://evil.example)"/>
  <circle r="2" style="fill:url(#g);stroke:black;behavior:url(x)"/>
  <svg><rect width="1" height="1"/></svg>
  <text>hello <tspan>there</tspan><script>no</script></text>
</svg>`
	p, err := Clean([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ToLower(string(p.SVG))
	for _, bad := range []string{"script", "alert", "onload", "onclick", "onerror", "style", "foreignobject", "<a", "href", "<image", "<use", "url(", "evil", "behavior", "<div"} {
		if strings.Contains(got, bad) {
			t.Errorf("kept %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, `<circle stroke="black" r="2">`) || !strings.Contains(got, "hello <tspan>there</tspan>") || strings.Count(got, "<svg") != 1 {
		t.Errorf("lost drawing:\n%s", got)
	}
}

func TestCleanRefuses(t *testing.T) {
	for name, in := range map[string]string{
		"html":      `<html><body>hi</body></html>`,
		"not xml":   `hello`,
		"no size":   `<svg xmlns="http://www.w3.org/2000/svg"><rect/></svg>`,
		"entity":    `<!DOCTYPE svg [<!ENTITY x "boom">]><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><text>&x;</text></svg>`,
		"unclosed":  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><g>`,
		"zero size": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 0 10"/>`,
		"too big":   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1">` + strings.Repeat(" ", MaxUpload) + `</svg>`,
	} {
		if _, err := Clean([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Clean([]byte(`<p/>`)); !errors.Is(err, ErrNotSVG) {
		t.Errorf("not svg: %v", err)
	}
	// width and height alone size it
	p, err := Clean([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80mm"><rect width="1" height="1"/></svg>`))
	if err != nil || p.Width != 120 || p.Height != 80 || !strings.Contains(string(p.SVG), `viewBox="0 0 120 80"`) {
		t.Errorf("width/height: %v %+v %s", err, p, p.SVG)
	}
}
