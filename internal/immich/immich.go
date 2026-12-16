// Package immich reads albums and photos from an Immich server's API
// (<base>/api/..., with the API key in the x-api-key header) for the Big
// Screen's picture of the day. The key never leaves this server.
package immich

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// Timeout bounds one request to Immich.
	Timeout = 8 * time.Second
	// MaxJSON caps a JSON answer (a big album lists many photos).
	MaxJSON = 32 << 20
	// MaxImage caps a photo's preview.
	MaxImage = 12 << 20
	// searchPage is how many photos one album search asks for.
	searchPage = 1000
)

// Error kinds, for messages in the Admin panel.
var (
	ErrUnauthorized = errors.New("Immich refused the API key (it needs the album.read and asset.view permissions)")
	ErrNotFound     = errors.New("Immich doesn't know that album (or the address isn't Immich)")
	ErrNoPhotos     = errors.New("that album has no photos")
)

// Album is one of the server's albums.
type Album struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Photos int    `json:"photos"`
}

// Photo is a photo in an album.
type Photo struct {
	ID    string
	Taken time.Time // zero when unknown
	Place string    // "City, Country", or ""
}

// Image is a photo's preview, ready to serve.
type Image struct {
	Bytes       []byte
	ContentType string
}

// NormalizeURL checks Immich's address and returns its base, without a
// trailing slash or /api.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if raw == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter Immich's address, like http://immich.lan:2283")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the Immich address can't have a user name, ? query or # fragment")
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// Client talks to one Immich server.
type Client struct {
	HTTP *http.Client
	Base string // as NormalizeURL returns it
	Key  string
}

func (c Client) do(ctx context.Context, method, path string, body any, max int64) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+"/api"+path, rd)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("x-api-key", c.Key)
	req.Header.Set("Accept", "application/json, image/*")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, "", fmt.Errorf("Immich didn't answer within %s", Timeout)
		}
		return nil, "", fmt.Errorf("couldn't reach Immich: %v", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, "", ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest:
		return nil, "", ErrNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, "", fmt.Errorf("Immich answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, "", fmt.Errorf("couldn't read Immich's answer: %v", err)
	}
	if int64(len(b)) > max {
		return nil, "", errors.New("Immich's answer was too large")
	}
	return b, resp.Header.Get("Content-Type"), nil
}

// Albums lists the albums the key can see, by name.
func (c Client) Albums(ctx context.Context) ([]Album, error) {
	b, _, err := c.do(ctx, http.MethodGet, "/albums", nil, MaxJSON)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID         string `json:"id"`
		AlbumName  string `json:"albumName"`
		AssetCount int    `json:"assetCount"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return nil, errors.New("Immich's answer wasn't an album list")
	}
	out := make([]Album, 0, len(raw))
	for _, a := range raw {
		if a.ID == "" {
			continue
		}
		name := strings.TrimSpace(a.AlbumName)
		if utf8.RuneCountInString(name) > 120 {
			name = string([]rune(name)[:120])
		}
		if name == "" {
			name = "Untitled album"
		}
		out = append(out, Album{ID: a.ID, Name: name, Photos: a.AssetCount})
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

type rawAsset struct {
	ID            string `json:"id"`
	Type          string `json:"type"`
	IsTrashed     bool   `json:"isTrashed"`
	FileCreatedAt string `json:"fileCreatedAt"`
	LocalDateTime string `json:"localDateTime"`
	ExifInfo      *struct {
		DateTimeOriginal string `json:"dateTimeOriginal"`
		City             string `json:"city"`
		Country          string `json:"country"`
	} `json:"exifInfo"`
}

func (a rawAsset) photo() Photo {
	p := Photo{ID: a.ID}
	for _, s := range []string{exifDate(a), a.LocalDateTime, a.FileCreatedAt} {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil && t.Year() > 1900 {
			p.Taken = t
			break
		}
	}
	if a.ExifInfo != nil {
		var parts []string
		for _, s := range []string{a.ExifInfo.City, a.ExifInfo.Country} {
			if s = strings.TrimSpace(s); s != "" && len(s) < 80 {
				parts = append(parts, s)
			}
		}
		p.Place = strings.Join(parts, ", ")
	}
	return p
}

func exifDate(a rawAsset) string {
	if a.ExifInfo == nil {
		return ""
	}
	return a.ExifInfo.DateTimeOriginal
}

// Photos lists the album's still photos (not videos), in id order.
func (c Client) Photos(ctx context.Context, album string) ([]Photo, error) {
	if album == "" || strings.ContainsAny(album, "/?#%") {
		return nil, ErrNotFound
	}
	b, _, err := c.do(ctx, http.MethodGet, "/albums/"+url.PathEscape(album), nil, MaxJSON)
	if err != nil {
		return nil, err
	}
	var res struct {
		AssetCount int        `json:"assetCount"`
		Assets     []rawAsset `json:"assets"`
	}
	if json.Unmarshal(b, &res) != nil {
		return nil, errors.New("Immich's answer wasn't an album")
	}
	assets := res.Assets
	if len(assets) == 0 && res.AssetCount > 0 {
		// Newer Immich leaves the photos out of the album: search for them.
		b, _, err := c.do(ctx, http.MethodPost, "/search/metadata",
			map[string]any{"albumIds": []string{album}, "type": "IMAGE", "size": searchPage, "withExif": true}, MaxJSON)
		if err != nil {
			return nil, err
		}
		var found struct {
			Assets struct {
				Items []rawAsset `json:"items"`
			} `json:"assets"`
		}
		if json.Unmarshal(b, &found) != nil {
			return nil, errors.New("Immich's search answer wasn't a photo list")
		}
		assets = found.Assets.Items
	}
	var out []Photo
	for _, a := range assets {
		if a.ID != "" && !a.IsTrashed && (a.Type == "" || a.Type == "IMAGE") {
			out = append(out, a.photo())
		}
	}
	if len(out) == 0 {
		return nil, ErrNoPhotos
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// OfTheDay picks the day's photo: the same one all day, a different one
// each day, from the album's photos.
func OfTheDay(photos []Photo, album, day string) Photo {
	h := fnv.New64a()
	h.Write([]byte(album + "\x00" + day))
	return photos[h.Sum64()%uint64(len(photos))]
}

// YearsAgo is how many years ago p was taken on today's date (month and
// day), or 0 when it wasn't taken on this day in an earlier year.
func YearsAgo(p Photo, today time.Time) int {
	if p.Taken.IsZero() || p.Taken.Month() != today.Month() || p.Taken.Day() != today.Day() {
		return 0
	}
	if n := today.Year() - p.Taken.Year(); n > 0 {
		return n
	}
	return 0
}

// Memory picks a photo taken on this day in an earlier year, the most
// recent year first (several from that year: one per day, like
// OfTheDay). ok is false when the album has none.
func Memory(photos []Photo, album string, today time.Time) (Photo, bool) {
	best := 0
	var pick []Photo
	for _, p := range photos {
		n := YearsAgo(p, today)
		switch {
		case n == 0:
		case best == 0 || n < best:
			best, pick = n, []Photo{p}
		case n == best:
			pick = append(pick, p)
		}
	}
	if len(pick) == 0 {
		return Photo{}, false
	}
	return OfTheDay(pick, album, today.Format("2006-01-02")), true
}

// Preview fetches a photo's preview-sized image.
func (c Client) Preview(ctx context.Context, id string) (Image, error) {
	b, ct, err := c.do(ctx, http.MethodGet, "/assets/"+url.PathEscape(id)+"/thumbnail?size=preview", nil, MaxImage)
	if err != nil {
		return Image{}, err
	}
	mt, _, _ := mime.ParseMediaType(ct)
	switch mt {
	case "image/jpeg", "image/webp", "image/png", "image/avif":
	default:
		if mt = http.DetectContentType(b); mt != "image/jpeg" && mt != "image/png" && mt != "image/webp" {
			return Image{}, errors.New("Immich's preview wasn't a picture")
		}
	}
	return Image{Bytes: b, ContentType: mt}, nil
}
