package icons

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func encodePNG(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func decode(t *testing.T, data []byte) image.Image {
	t.Helper()
	m, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("output is not a PNG: %v", err)
	}
	return m
}

// A red disc on a transparent background.
func logo(w, h int) *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx, cy, r := w/2, h/2, min(w, h)/2-2
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
				m.SetNRGBA(x, y, color.NRGBA{R: 255, A: 255})
			}
		}
	}
	return m
}

func TestDownscalesKeepingAspectAndAlpha(t *testing.T) {
	res, err := Process(encodePNG(t, logo(800, 400)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 96 || res.Height != 48 || res.SrcW != 800 || res.Format != "png" {
		t.Fatalf("got %+v", res)
	}
	m := decode(t, res.PNG)
	if b := m.Bounds(); b.Dx() != 96 || b.Dy() != 48 {
		t.Fatalf("bounds %v", b)
	}
	// Corners stay fully transparent.
	if _, _, _, a := m.At(0, 0).RGBA(); a != 0 {
		t.Errorf("corner alpha %d, want 0", a)
	}
	// Edge pixels are blended in alpha only: no dark fringe.
	fringe := 0
	for y := 0; y < 48; y++ {
		for x := 0; x < 96; x++ {
			c := color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
			if c.A > 0 && c.A < 255 {
				fringe++
				if c.R < 200 || c.G > 40 || c.B > 40 {
					t.Fatalf("edge pixel (%d,%d) = %v, colour should stay red", x, y, c)
				}
			}
		}
	}
	if fringe == 0 {
		t.Error("expected anti-aliased edge pixels")
	}
	if len(res.PNG) > 8<<10 {
		t.Errorf("icon is %d bytes, expected a few KB", len(res.PNG))
	}
}

func TestTallImage(t *testing.T) {
	res, err := Process(encodePNG(t, logo(150, 600)))
	if err != nil || res.Width != 24 || res.Height != 96 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestSmallImageNotUpscaled(t *testing.T) {
	src := logo(40, 32)
	res, err := Process(encodePNG(t, src))
	if err != nil {
		t.Fatal(err)
	}
	m := decode(t, res.PNG)
	if m.Bounds().Dx() != 40 || m.Bounds().Dy() != 32 {
		t.Fatalf("small image resized to %v", m.Bounds())
	}
	for _, p := range []image.Point{{0, 0}, {20, 16}, {5, 16}} {
		want := src.NRGBAAt(p.X, p.Y)
		if got := color.NRGBAModel.Convert(m.At(p.X, p.Y)); got != want {
			t.Errorf("pixel %v = %v, want %v", p, got, want)
		}
	}
}

func TestOtherFormats(t *testing.T) {
	rgb := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for i := range rgb.Pix {
		rgb.Pix[i] = 200
	}
	var jb, gb bytes.Buffer
	jpeg.Encode(&jb, rgb, nil)
	gif.Encode(&gb, logo(120, 120), nil)
	// 1×1 lossy WebP.
	webp, _ := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	for name, data := range map[string][]byte{"jpeg": jb.Bytes(), "gif": gb.Bytes(), "webp": webp} {
		res, err := Process(data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if res.Format != name || res.Width > 96 || res.Height > 96 {
			t.Errorf("%s: %+v", name, res)
		}
		decode(t, res.PNG)
	}
}

func TestRejects(t *testing.T) {
	good := encodePNG(t, logo(10, 10))
	cases := map[string]struct {
		data []byte
		want error
	}{
		"text":        {[]byte("hello, not an image"), ErrUnsupported},
		"html":        {[]byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"), ErrUnsupported},
		"empty":       {nil, ErrUnsupported},
		"truncated":   {good[:len(good)/2], ErrInvalid},
		"bad header":  {append(append([]byte{}, good[:16]...), 0, 0, 0), ErrInvalid},
		"huge (bomb)": {pngHeader(20000, 20000), ErrInvalid},
	}
	for name, c := range cases {
		if _, err := Process(c.data); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

// pngHeader builds a PNG signature and IHDR declaring w×h with no pixel
// data, like a decompression bomb would.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8-bit RGBA
	binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(chunk)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

func TestSlugAndNames(t *testing.T) {
	for in, want := range map[string]string{
		"Plex.Home.Arpa":        "plex-home-arpa",
		"../../etc/passwd":      "etc-passwd",
		".hidden":               "hidden",
		"":                      "icon",
		"///":                   "icon",
		"Ünïcode Name":          "n-code-name",
		strings.Repeat("a", 90): strings.Repeat("a", 40),
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
	for name, ok := range map[string]bool{
		"plex.png": true, "plex-0123456789ab.png": true, "logo.svg": true,
		"..": false, "../config.toml": false, ".hidden.png": false, "a/b.png": false,
		"a..png": false, "plex.PNG": false, "plex.png.exe": false, "config.toml": false, "": false,
	} {
		if ValidName(name) != ok {
			t.Errorf("ValidName(%q) = %v", name, !ok)
		}
	}
	for ref, ok := range map[string]bool{
		"/icons/plex-0123456789ab.png": true,
		"/icons/plex.png":              false, // hand-placed, not from an upload
		"/icons/../x-0123456789ab.png": false,
		"https://x/plex.png":           false,
		"plex":                         false,
	} {
		if IsManaged(ref) != ok {
			t.Errorf("IsManaged(%q) = %v", ref, !ok)
		}
	}
}

func TestStoreSaveOpenCleanup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "icons") // created on first save
	s := NewStore(dir)
	data := encodePNG(t, logo(20, 20))

	ref, err := s.Save("Plex.home.arpa", data)
	if err != nil {
		t.Fatal(err)
	}
	if !IsManaged(ref) || !strings.HasPrefix(ref, "/icons/plex-home-arpa-") || !s.Exists(ref) {
		t.Fatalf("ref %q", ref)
	}
	again, _ := s.Save("plex.home.arpa", data)
	if again != ref {
		t.Errorf("same content should reuse the file: %q vs %q", again, ref)
	}
	other, _ := s.Save("plex.home.arpa", encodePNG(t, logo(21, 21)))
	if other == ref {
		t.Error("new content needs a new name so caches refresh")
	}

	f, fi, err := s.Open(strings.TrimPrefix(ref, URLPrefix))
	if err != nil || fi.Size() != int64(len(data)) {
		t.Fatalf("open: %v", err)
	}
	f.Close()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}

	// Nothing outside the directory can be opened.
	secret := filepath.Join(filepath.Dir(dir), "secret.png")
	os.WriteFile(secret, data, 0o644)
	os.Symlink(secret, filepath.Join(dir, "link.png"))
	for _, name := range []string{"../secret.png", "link.png", "..", ""} {
		if f, _, err := s.Open(name); err == nil {
			f.Close()
			t.Errorf("Open(%q) should fail", name)
		}
	}
	if _, _, err := s.Open("missing.png"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}

	// Cleanup keeps referenced and recent files and hand-placed ones.
	hand := filepath.Join(dir, "hand.png")
	os.WriteFile(hand, data, 0o644)
	old := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{hand, filepath.Join(dir, strings.TrimPrefix(ref, URLPrefix))} {
		os.Chtimes(p, old, old)
	}
	n, err := s.Cleanup(map[string]bool{}, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("removed %d, err %v", n, err)
	}
	if s.Exists(ref) || !s.Exists(other) {
		t.Error("cleanup should remove only the old unreferenced upload")
	}
	if _, err := os.Stat(hand); err != nil {
		t.Error("hand-placed file removed")
	}
	if n, err := NewStore(filepath.Join(dir, "nope")).Cleanup(nil, 0); n != 0 || err != nil {
		t.Errorf("missing dir: %d %v", n, err)
	}
}
