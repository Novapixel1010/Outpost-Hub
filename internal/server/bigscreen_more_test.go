package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// lanSend is send() from a device on the home network.
func lanSend(s http.Handler, method, path, ctype, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return send(onLAN(s), method, path, ctype, body, cookies...)
}

func TestBigScreenTimersFromTheWall(t *testing.T) {
	s, _ := newTestServerStore(t)
	start := func(body string) int {
		return lanSend(s, "POST", "/api/big-screen/timers", "application/json", body).Code
	}
	if c := start(`{"seconds":60}`); c != 404 {
		t.Fatalf("while off: %d", c)
	}
	putBigScreen(s, `{"enabled":true}`)
	if c := send(s, "POST", "/api/big-screen/timers", "application/json", `{"seconds":60}`).Code; c != 403 {
		t.Fatalf("from outside: %d", c)
	}
	if c := lanSend(s, "POST", "/api/big-screen/timers", "text/plain", `{"seconds":60}`).Code; c != 415 {
		t.Fatalf("form post: %d", c)
	}
	if c := start(`{"seconds":600,"label":"Dinner"}`); c != 200 {
		t.Fatalf("start: %d", c)
	}
	if c := start(`{"seconds":60}`); c != 429 {
		t.Fatalf("straight away again: %d", c)
	}
	time.Sleep(timerGap)
	if c := start(`{"seconds":0}`); c != 400 {
		t.Fatalf("zero seconds: %d", c)
	}
	time.Sleep(timerGap)
	start(`{"seconds":120}`)
	timers := s.big.hub.Timers()
	if len(timers) != 2 || timers[0].Label != "Timer" || timers[1].Label != "Dinner" {
		t.Fatalf("timers: %+v", timers)
	}
	if c := lanSend(s, "POST", "/api/big-screen/timers/"+timers[1].ID+"/cancel", "application/json", `{}`).Code; c != 200 {
		t.Fatalf("cancel: %d", c)
	}
	if c := lanSend(s, "POST", "/api/big-screen/timers/nope/cancel", "application/json", `{}`).Code; c != 404 {
		t.Fatalf("cancel unknown: %d", c)
	}
	if len(s.big.hub.Timers()) != 1 {
		t.Fatal("not cancelled")
	}
	putBigScreen(s, `{"show_timers":false}`)
	time.Sleep(timerGap)
	if c := start(`{"seconds":60}`); c != 404 {
		t.Fatalf("timers off: %d", c)
	}
}

func TestBigScreenNote(t *testing.T) {
	s, db := newTestServerStore(t)
	edit := func(body string) (int, map[string]any) {
		rec := lanSend(s, "POST", "/api/big-screen/note", "application/json", body)
		var res map[string]any
		json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	line := `{"op":"stroke","stroke":{"id":"l1","p":[[10,10],[500,600]],"c":"red","w":2}}`
	if c, _ := edit(line); c != 404 {
		t.Fatalf("while off: %d", c)
	}
	putBigScreen(s, `{"enabled":true}`)
	if c := send(s, "POST", "/api/big-screen/note", "application/json", line).Code; c != 403 {
		t.Fatalf("from outside: %d", c)
	}
	if c := send(s, "GET", "/api/big-screen/note", "", "").Code; c != 403 {
		t.Fatalf("read from outside: %d", c)
	}
	req := httptest.NewRequest("POST", "/api/big-screen/note", strings.NewReader(line))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	onLAN(s).ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("cross-origin: %d", rec.Code)
	}

	ch, _, cancel, _ := s.big.hub.Subscribe()
	defer cancel()
	c, res := edit(line)
	if c != 200 || res["rev"].(float64) != 1 || len(res["strokes"].([]any)) != 1 {
		t.Fatalf("line: %d %v", c, res)
	}
	select {
	case msg := <-ch:
		if !strings.Contains(string(msg), `"type":"note"`) || !strings.Contains(string(msg), `"rev":1`) {
			t.Fatalf("event: %s", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no note event")
	}
	if _, res := edit(line); res["rev"].(float64) != 1 {
		t.Fatal("a line sent twice changed the note")
	}
	for _, bad := range []string{`{"op":"stroke","stroke":{"id":"x","p":[[1,2000]],"c":"red","w":1}}`, `{"op":"paint"}`, `{"op":"stroke","extra":1}`} {
		if c, _ := edit(bad); c != 400 {
			t.Errorf("%s: %d", bad, c)
		}
	}
	edit(`{"op":"clear","id":"c1"}`)
	if _, res := edit(`{"op":"unclear","id":"c1"}`); len(res["strokes"].([]any)) != 1 {
		t.Fatalf("unclear: %v", res)
	}
	got := lanSend(s, "GET", "/api/big-screen/note", "", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"l1"`) {
		t.Fatalf("read: %d %s", got.Code, got.Body)
	}

	// A restore keeps the note as it is now.
	backup := get(t, s, "/api/backup").Body.Bytes()
	edit(`{"op":"stroke","stroke":{"id":"after","p":[[1,1]],"c":"gold","w":3}}`)
	if err := db.Restore(context.Background(), bytes.NewReader(backup)); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.Note(context.Background()); !strings.Contains(n.Strokes, `"after"`) || n.Rev != 4 {
		t.Fatalf("after restore: %+v", n)
	}

	putBigScreen(s, `{"show_note":false}`)
	if c, _ := edit(line); c != 404 {
		t.Fatalf("note off: %d", c)
	}
}

func TestBigScreenPhotoOfTheDay(t *testing.T) {
	s, _ := newTestServerStore(t)
	var previews atomic.Int32
	jpeg := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{7}, 100)...)
	im := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "immich-key-1" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.URL.Path == "/api/albums":
			w.Write([]byte(`[{"id":"alb-1","albumName":"Family","assetCount":1}]`))
		case r.URL.Path == "/api/albums/alb-1":
			w.Write([]byte(`{"assetCount":1,"assets":[{"id":"ph-1","type":"IMAGE","exifInfo":{"dateTimeOriginal":"2019-03-12T10:00:00Z","city":"Lisbon","country":"Portugal"}}]}`))
		case r.URL.Path == "/api/assets/ph-1/thumbnail":
			previews.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(jpeg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer im.Close()
	putBigScreen(s, `{"enabled":true}`)
	var meta map[string]any
	photo := func(cookies ...*http.Cookie) int {
		meta = nil
		rec := lanSend(s, "GET", "/api/big-screen/photo", "", "", cookies...)
		json.Unmarshal(rec.Body.Bytes(), &meta)
		return rec.Code
	}
	if photo(); meta["status"] != "unconfigured" {
		t.Fatalf("unconfigured: %v", meta)
	}
	// Albums for the Admin panel: admin only, typed values or saved ones.
	if c := send(s, "POST", "/api/big-screen/immich/albums", "application/json", `{}`).Code; c != 401 {
		t.Fatalf("albums anonymously: %d", c)
	}
	rec := send(s, "POST", "/api/big-screen/immich/albums", "application/json", `{"immich_url":"`+im.URL+`/api","immich_token":"immich-key-1"}`, signedIn())
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"alb-1"`) || !strings.Contains(rec.Body.String(), `"Family"`) {
		t.Fatalf("albums: %d %s", rec.Code, rec.Body)
	}
	if rec := send(s, "POST", "/api/big-screen/immich/albums", "application/json", `{"immich_url":"`+im.URL+`","immich_token":"nope"}`, signedIn()); rec.Code != 502 {
		t.Fatalf("wrong key: %d", rec.Code)
	}
	putBigScreen(s, `{"immich_url":"`+im.URL+`","immich_token":"immich-key-1","immich_album":"alb-1"}`)
	if c := photo(); c != 200 || meta["status"] != "ok" || meta["taken"] != "2019-03-12" || meta["place"] != "Lisbon, Portugal" {
		t.Fatalf("photo: %d %v", c, meta)
	}
	if strings.Contains(lanSend(s, "GET", "/api/big-screen/photo", "", "").Body.String(), "immich-key-1") {
		t.Fatal("key in the answer")
	}
	img := lanSend(s, "GET", meta["url"].(string), "", "")
	if img.Code != 200 || img.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(img.Body.Bytes(), jpeg) {
		t.Fatalf("image: %d %s", img.Code, img.Header())
	}
	lanSend(s, "GET", meta["url"].(string), "", "")
	if previews.Load() != 1 {
		t.Fatalf("asked Immich %d times", previews.Load())
	}
	if c := send(s, "GET", "/api/big-screen/photo/image", "", "").Code; c != 403 {
		t.Fatalf("image from outside: %d", c)
	}
	// A broken album: the reason only for the admin.
	putBigScreen(s, `{"immich_album":"gone"}`)
	if photo(); meta["status"] != "error" || meta["error"] != nil {
		t.Fatalf("anonymous error: %v", meta)
	}
	if photo(signedIn()); meta["status"] != "error" || meta["error"] == nil {
		t.Fatalf("admin error: %v", meta)
	}
}
