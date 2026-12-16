package immich

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://immich:2283":            "http://immich:2283",
		"http://immich:2283/":           "http://immich:2283",
		"http://immich:2283/api":        "http://immich:2283",
		"https://h.example/photos/api/": "https://h.example/photos",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "immich:2283", "ftp://x", "http://u:p@x", "http://x/?a=1"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestClient(t *testing.T) {
	jpeg := append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 64)...)
	newer := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "key" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.URL.Path == "/api/albums":
			w.Write([]byte(`[{"id":"b2","albumName":"zoo","assetCount":2},{"id":"a1","albumName":"Family","assetCount":3},{"id":""}]`))
		case r.URL.Path == "/api/albums/a1" && !newer:
			w.Write([]byte(`{"assetCount":3,"assets":[
				{"id":"p2","type":"IMAGE","exifInfo":{"dateTimeOriginal":"2019-03-12T10:00:00.000Z","city":"Lisbon","country":"Portugal"}},
				{"id":"p1","type":"IMAGE","localDateTime":"2020-07-01T09:00:00.000Z"},
				{"id":"v1","type":"VIDEO"}]}`))
		case r.URL.Path == "/api/albums/a1":
			w.Write([]byte(`{"assetCount":2,"assets":[]}`))
		case r.URL.Path == "/api/search/metadata" && r.Method == "POST":
			w.Write([]byte(`{"assets":{"items":[{"id":"s1","type":"IMAGE"}]}}`))
		case r.URL.Path == "/api/albums/empty":
			w.Write([]byte(`{"assetCount":0,"assets":[]}`))
		case strings.HasPrefix(r.URL.Path, "/api/assets/") && r.URL.Query().Get("size") == "preview":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(jpeg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := Client{HTTP: srv.Client(), Base: srv.URL, Key: "key"}
	ctx := context.Background()
	albums, err := c.Albums(ctx)
	if err != nil || len(albums) != 2 || albums[0].Name != "Family" || albums[0].Photos != 3 {
		t.Fatalf("albums: %+v %v", albums, err)
	}
	photos, err := c.Photos(ctx, "a1")
	if err != nil || len(photos) != 2 || photos[0].ID != "p1" || photos[1].Place != "Lisbon, Portugal" || photos[1].Taken.Year() != 2019 || photos[0].Taken.Year() != 2020 {
		t.Fatalf("photos: %+v %v", photos, err)
	}
	if a, b := OfTheDay(photos, "a1", "2026-12-16"), OfTheDay(photos, "a1", "2026-12-16"); a.ID != b.ID {
		t.Fatal("not the same all day")
	}
	seen := map[string]bool{}
	for _, d := range []string{"2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05", "2026-12-06"} {
		seen[OfTheDay(photos, "a1", d).ID] = true
	}
	if len(seen) != 2 {
		t.Fatal("days don't vary")
	}
	newer = true
	if photos, err := c.Photos(ctx, "a1"); err != nil || len(photos) != 1 || photos[0].ID != "s1" {
		t.Fatalf("newer Immich: %+v %v", photos, err)
	}
	if _, err := c.Photos(ctx, "empty"); !errors.Is(err, ErrNoPhotos) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := c.Photos(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := c.Photos(ctx, "../users"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("path: %v", err)
	}
	img, err := c.Preview(ctx, "p1")
	if err != nil || img.ContentType != "image/jpeg" || len(img.Bytes) != len(jpeg) {
		t.Fatalf("preview: %v", err)
	}
	c.Key = "wrong"
	if _, err := c.Albums(ctx); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("wrong key: %v", err)
	}
}

func TestMemory(t *testing.T) {
	d := func(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }
	today := d("2026-12-16")
	photos := []Photo{
		{ID: "a", Taken: d("2026-12-16")}, // today: not a memory
		{ID: "b", Taken: d("2023-12-16")},
		{ID: "c", Taken: d("2025-12-16")},
		{ID: "d", Taken: d("2025-12-15")},
	}
	p, ok := Memory(photos, "alb", today)
	if !ok || p.ID != "c" || YearsAgo(p, today) != 1 {
		t.Fatalf("memory: %+v %v", p, ok)
	}
	if _, ok := Memory(photos[3:], "alb", today); ok {
		t.Fatal("found a memory on another day")
	}
}
