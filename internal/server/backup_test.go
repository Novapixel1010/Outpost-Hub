package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func restoreReq(h http.Handler, field string, data io.Reader, hdr map[string]string) *httptest.ResponseRecorder {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		part, _ := mw.CreateFormFile(field, "backup.db")
		_, err := io.Copy(part, data)
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	req := httptest.NewRequest(http.MethodPost, "/api/restore", pr)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	signIn(req)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func setTitle(t *testing.T, h http.Handler, title string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"title":"`+title+`"}`))
	req.Header.Set("Content-Type", "application/json")
	signIn(req)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("set title: %d %s", rec.Code, rec.Body)
	}
}

func tempFiles(dir string) []string {
	var out []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestBackupDownloadAndRestore(t *testing.T) {
	s, db := newTestServerStore(t)
	setTitle(t, s, "Backed up")

	rec := get(t, s, "/api/backup")
	if rec.Code != 200 {
		t.Fatalf("backup: %d %s", rec.Code, rec.Body)
	}
	h := rec.Header()
	if !strings.HasPrefix(h.Get("Content-Disposition"), `attachment; filename="outpost-hub-backup-`) ||
		h.Get("Content-Type") != "application/vnd.sqlite3" || h.Get("Cache-Control") != "no-store" ||
		h.Get("Content-Length") != itoa(rec.Body.Len()) {
		t.Fatalf("headers %v", h)
	}
	snap := rec.Body.Bytes()
	if !bytes.HasPrefix(snap, []byte("SQLite format 3\x00")) {
		t.Fatal("not a SQLite file")
	}
	if l := tempFiles(db.Dir()); len(l) != 0 {
		t.Fatalf("temporary files left: %v", l)
	}

	// Change things, and start an edit session that the restore will end.
	setTitle(t, s, "Changed")
	oldVersion := editorOf(t, s).Version

	rec = restoreReq(s, "file", bytes.NewReader(snap), map[string]string{"Sec-Fetch-Site": "same-origin"})
	if rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	var res map[string]any
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res["title"] != "Backed up" || res["status"] != "restored" {
		t.Fatalf("response %v", res)
	}
	if !strings.Contains(getAnon(s, "/").Body.String(), "<title>Backed up</title>") {
		t.Fatal("dashboard not using the restored data")
	}
	if r := putLayout(s, `{"version":"`+oldVersion+`"}`, nil); r.Code != http.StatusConflict {
		t.Fatalf("edit session from before the restore: %d", r.Code)
	}
	if l := tempFiles(db.Dir()); len(l) != 0 {
		t.Fatalf("temporary files left: %v", l)
	}
}

func TestRestoreRejectsBadUploads(t *testing.T) {
	s, db := newTestServerStore(t)
	setTitle(t, s, "Live")
	before := db.Version()

	cases := []struct {
		name   string
		field  string
		data   io.Reader
		hdr    map[string]string
		status int
		msg    string
	}{
		{"not sqlite", "file", strings.NewReader("definitely not a database"), nil, 400, "isn't a SQLite database"},
		{"empty", "file", strings.NewReader(""), nil, 400, "isn't a SQLite database"},
		{"header only", "file", strings.NewReader("SQLite format 3\x00" + strings.Repeat("\x00", 200)), nil, 400, "Nothing was changed"},
		{"wrong field", "upload", strings.NewReader("x"), nil, 400, "No backup file"},
		{"too big", "file", io.LimitReader(zeros{}, MaxRestoreBytes+128<<10), nil, 413, "too big"},
		{"cross site", "file", strings.NewReader("x"), map[string]string{"Sec-Fetch-Site": "cross-site"}, 403, "cross-site"},
	}
	for _, c := range cases {
		rec := restoreReq(s, c.field, c.data, c.hdr)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
		if db.Version() != before || db.Get().Title != "Live" {
			t.Fatalf("%s: dashboard changed", c.name)
		}
		if _, err := os.Stat(db.Path() + ".pre-restore"); err == nil {
			t.Fatalf("%s: live database was swapped", c.name)
		}
		if l := tempFiles(db.Dir()); len(l) != 0 {
			t.Fatalf("%s: temporary files left: %v", c.name, l)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestMissingUploadedIconFallsBackToLetter(t *testing.T) {
	s := newTestServer(t)
	if got := s.iconURL("/icons/gone-0123456789ab.png"); got != "" {
		t.Fatalf("missing uploaded icon resolved to %q", got)
	}
	if got := s.iconURL("/static/icons/outpost.svg"); got == "" {
		t.Fatal("other site-relative icons must still work")
	}
}
