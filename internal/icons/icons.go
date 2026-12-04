// Package icons processes uploaded service icons and stores them as small
// PNG files in a data directory, served at /icons/<file>.
//
// Uploaded images are decoded (PNG, JPEG, GIF or WebP), scaled down to fit
// MaxSize×MaxSize keeping their aspect ratio and transparency, and
// re-encoded as PNG. Files are named <slug>-<content hash>.png, so a new
// upload gets a new URL and every file can be cached forever.
package icons

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	// Decoders registered with image.Decode.
	_ "image/gif"
	_ "image/jpeg"

	"github.com/novapixel1010/outpost-hub/internal/config"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// MaxSize is the width and height icons are scaled down to fit.
	MaxSize = 96
	// MaxUploadBytes caps the size of an uploaded file.
	MaxUploadBytes = 5 << 20
	// MaxSourcePixels caps decoded size, so a small file declaring huge
	// dimensions (a "decompression bomb") is refused before allocation.
	MaxSourcePixels = 4096 * 4096
	// URLPrefix is where icons are served.
	URLPrefix = "/icons/"
)

var (
	// ErrUnsupported means the data isn't a PNG, JPEG, GIF or WebP image.
	ErrUnsupported = errors.New("unsupported image format: use PNG, WebP, JPG or GIF")
	// ErrInvalid means the image is corrupt or has unusable dimensions.
	ErrInvalid = errors.New("invalid image")
)

// Supported is the set of image.DecodeConfig format names accepted.
var Supported = map[string]bool{"png": true, "jpeg": true, "gif": true, "webp": true}

// Result describes a processed icon.
type Result struct {
	PNG           []byte
	Format        string // source format
	SrcW, SrcH    int
	Width, Height int
}

// Process decodes an uploaded image and returns it as a PNG no larger
// than MaxSize×MaxSize. Smaller images keep their size; nothing is
// scaled up.
func Process(data []byte) (Result, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		if errors.Is(err, image.ErrFormat) {
			return Result{}, ErrUnsupported
		}
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if !Supported[format] {
		return Result{}, ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return Result{}, fmt.Errorf("%w: empty image", ErrInvalid)
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxSourcePixels {
		return Result{}, fmt.Errorf("%w: %d×%d is too large (at most %d megapixels)",
			ErrInvalid, cfg.Width, cfg.Height, MaxSourcePixels/1_000_000)
	}

	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	b := src.Bounds()
	w, h := fit(b.Dx(), b.Dy(), MaxSize)

	// Encoding an opaque image.RGBA writes RGB, so only icons that need
	// transparency pay for an alpha channel.
	//
	// image.RGBA is premultiplied, so resampling blends transparent
	// pixels correctly instead of bleeding their (often black) colour
	// into the edges of a logo.
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == b.Dx() && h == b.Dy() {
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		return Result{}, err
	}
	return Result{PNG: buf.Bytes(), Format: format, SrcW: b.Dx(), SrcH: b.Dy(), Width: w, Height: h}, nil
}

// fit scales w×h down to fit max×max, keeping the aspect ratio.
func fit(w, h, max int) (int, int) {
	if w <= max && h <= max {
		return w, h
	}
	if w >= h {
		return max, clampMin1(h * max / w)
	}
	return clampMin1(w * max / h), max
}

func clampMin1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

var (
	nonSlug = regexp.MustCompile(`[^a-z0-9_-]+`)
	// Names of files this package writes: <slug>-<12 hex>.png
	managedName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}-[0-9a-f]{12}\.png$`)
	// Names that may be served. Hand-placed files are allowed, but only a
	// single plain segment: no dots before the extension, so no "..",
	// no dotfiles and no slashes.
	servableName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}\.(png|webp|jpg|jpeg|gif|svg|ico)$`)
)

// Slug turns a hint such as a hostname into a safe file-name stem.
func Slug(hint string) string {
	s := nonSlug.ReplaceAllString(strings.ToLower(hint), "-")
	s = strings.Trim(s, "-_")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-_")
	}
	if s == "" {
		return "icon"
	}
	return s
}

// IsManaged reports whether ref ("/icons/<file>") names a file written by
// Save, the only kind of icon reference Edit mode may store.
func IsManaged(ref string) bool {
	name, ok := strings.CutPrefix(ref, URLPrefix)
	return ok && managedName.MatchString(name)
}

// ValidName reports whether name may be served from the icon directory.
func ValidName(name string) bool { return servableName.MatchString(name) }

// Store keeps icon files in a directory.
type Store struct {
	dir string
	mu  sync.Mutex // serializes writes and cleanup
}

// NewStore returns a store for dir. The directory is created on first save.
func NewStore(dir string) *Store { return &Store{dir: dir} }

// Dir returns the directory icons are stored in.
func (s *Store) Dir() string { return s.dir }

// Save writes a processed PNG and returns its reference ("/icons/<file>").
// Names include a hash of the content, so saving the same image twice is
// a no-op and a changed image always gets a new URL.
func (s *Store) Save(slug string, pngData []byte) (string, error) {
	sum := sha256.Sum256(pngData)
	name := Slug(slug) + "-" + hex.EncodeToString(sum[:6]) + ".png"
	if !managedName.MatchString(name) {
		return "", fmt.Errorf("bad icon name %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(s.dir, name)
	if _, err := os.Stat(path); err == nil {
		// Same content already stored; refresh its age so cleanup keeps it.
		now := time.Now()
		_ = os.Chtimes(path, now, now)
		return URLPrefix + name, nil
	}
	if err := config.WriteFileAtomic(path, pngData, 0o644); err != nil {
		return "", err
	}
	return URLPrefix + name, nil
}

// Exists reports whether a reference returned by Save is on disk.
func (s *Store) Exists(ref string) bool {
	if !IsManaged(ref) {
		return false
	}
	fi, err := os.Stat(filepath.Join(s.dir, strings.TrimPrefix(ref, URLPrefix)))
	return err == nil && fi.Mode().IsRegular()
}

// Open opens a servable icon by file name, refusing anything that could
// leave the icon directory.
func (s *Store) Open(name string) (*os.File, fs.FileInfo, error) {
	if !ValidName(name) {
		return nil, nil, fs.ErrNotExist
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, nil, fs.ErrNotExist
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, nil, fs.ErrNotExist
	}
	return f, fi, nil
}

// Cleanup removes icons written by Save that no reference in keep uses
// and that are older than minAge. The age check protects uploads made in
// an edit session that hasn't been saved yet. Hand-placed files are never
// touched.
func (s *Store) Cleanup(keep map[string]bool, minAge time.Duration) (removed int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-minAge)
	for _, e := range entries {
		name := e.Name()
		if !managedName.MatchString(name) || keep[URLPrefix+name] {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.ModTime().After(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(s.dir, name)) == nil {
			removed++
		}
	}
	return removed, nil
}
