package donetick

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://donetick.example.com/":   "https://donetick.example.com",
		"  http://donetick:2021  ":        "http://donetick:2021",
		"https://example.com/donetick///": "https://example.com/donetick",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "donetick:2021", "ftp://x", "https://", "https://u:p@x", "https://x/?a=1", "https://x/#f", "javascript:alert(1)", "/relative"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

const sample = `[
  {"id": 4, "name": "Water plants", "nextDueDate": "2026-12-09T08:00:00Z", "priority": 0, "isActive": true},
  {"id": 2, "name": "Pay rent", "nextDueDate": "2026-12-01T00:00:00Z", "priority": 1, "isActive": true},
  {"id": 7, "name": "Old chore", "nextDueDate": "2026-11-01T00:00:00Z", "priority": 1, "isActive": false},
  {"id": 3, "name": "Take out trash", "nextDueDate": "2026-12-04T19:00:00Z", "priority": 2, "isActive": true},
  {"id": 9, "name": "  Clean   gutters ", "nextDueDate": null, "priority": 1},
  {"id": 5, "name": "Vacuum", "next_due_date": "2026-12-03", "priority": "P2", "is_active": "true"},
  {"id": 6, "name": "", "priority": 1},
  "junk",
  {"ID": "8", "Name": "Laundry", "NextDueDate": "2026-12-02T10:00:00Z"},
  {"id": 10, "name": "Done", "isCompleted": true, "priority": 1}
]`

func TestParseAndTop(t *testing.T) {
	tasks, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 6 {
		t.Fatalf("kept %d: %+v", len(tasks), tasks)
	}
	var names []string
	for _, tk := range Top(tasks, 10) {
		names = append(names, tk.Name)
	}
	want := "Pay rent|Clean gutters|Vacuum|Take out trash|Laundry|Water plants"
	if strings.Join(names, "|") != want {
		t.Fatalf("order: %s", strings.Join(names, "|"))
	}
	top := Top(tasks, 3)
	if len(top) != 3 || top[0].ID != 2 || top[0].Priority != 1 || !top[0].Due.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("top: %+v", top)
	}
	// Ties break on name, then ID; the input order doesn't matter.
	a := []Task{{ID: 2, Name: "b"}, {ID: 1, Name: "b"}, {ID: 3, Name: "A"}}
	if got := Top(a, 3); got[0].ID != 3 || got[1].ID != 1 || got[2].ID != 2 {
		t.Fatalf("ties: %+v", got)
	}
	// Wrapped lists and bad answers.
	if l, err := Parse([]byte(`{"res": [{"id":1,"name":"x"}]}`)); err != nil || len(l) != 1 {
		t.Fatalf("wrapped: %v %v", l, err)
	}
	for _, bad := range []string{`<html>`, `{"error":"nope"}`, `42`, ``} {
		if _, err := Parse([]byte(bad)); !errors.Is(err, ErrBadResponse) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	long := strings.Repeat("x", 300)
	if l, _ := Parse([]byte(`[{"name":"` + long + `"}]`)); len([]rune(l[0].Name)) != MaxNameLen {
		t.Fatalf("long name: %d", len([]rune(l[0].Name)))
	}
}

func TestFetch(t *testing.T) {
	var gotKey, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath = r.Header.Get("secretkey"), r.URL.Path
		switch r.Header.Get("secretkey") {
		case "good":
			w.Write([]byte(sample))
		case "big":
			w.Write([]byte("[" + strings.Repeat(`{"name":"x"},`, MaxBody/10) + `{"name":"x"}]`))
		case "html":
			w.Write([]byte("<html>login</html>"))
		case "500":
			http.Error(w, "boom", 500)
		default:
			http.Error(w, "unauthorized", 401)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	tasks, err := Fetch(ctx, srv.Client(), srv.URL+"/sub", "good")
	if err != nil || len(tasks) != 6 || gotKey != "good" || gotPath != "/sub/eapi/v1/chore" {
		t.Fatalf("good: %d %v %q %q", len(tasks), err, gotKey, gotPath)
	}
	for token, want := range map[string]error{"wrong": ErrUnauthorized, "big": ErrTooLarge, "html": ErrBadResponse} {
		if _, err := Fetch(ctx, srv.Client(), srv.URL, token); !errors.Is(err, want) {
			t.Errorf("%s: %v", token, err)
		}
	}
	if _, err := Fetch(ctx, srv.Client(), srv.URL, "500"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("500: %v", err)
	}
	// The token never shows up in an error.
	for _, base := range []string{srv.URL, "http://127.0.0.1:1"} {
		if _, err := Fetch(ctx, srv.Client(), base, "s3cr3t-token"); err == nil || strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: %v", base, err)
		}
	}
	nf := httptest.NewServer(http.NotFoundHandler())
	defer nf.Close()
	if _, err := Fetch(ctx, nf.Client(), nf.URL, "good"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v", err)
	}
}

// fakeDonetick counts requests and can be slowed down or broken.
type fakeDonetick struct {
	calls atomic.Int32
	mu    sync.Mutex
	delay time.Duration
	fail  bool
	body  string
}

func (f *fakeDonetick) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	f.mu.Lock()
	delay, fail, body := f.delay, f.fail, f.body
	f.mu.Unlock()
	time.Sleep(delay)
	if fail {
		http.Error(w, "down", 503)
		return
	}
	w.Write([]byte(body))
}

func (f *fakeDonetick) set(fn func(*fakeDonetick)) { f.mu.Lock(); fn(f); f.mu.Unlock() }

func TestCache(t *testing.T) {
	fd := &fakeDonetick{body: sample}
	srv := httptest.NewServer(fd)
	defer srv.Close()
	c := NewCache(srv.Client())
	now := time.Now()
	c.now = func() time.Time { return now }
	var logged atomic.Int32
	c.OnError = func(string, error) { logged.Add(1) }
	ctx := context.Background()

	// First load waits for the answer; later ones within the TTL use it.
	tasks, err, ok := c.Top(ctx, srv.URL, "k", 2*time.Second)
	if !ok || err != nil || len(tasks) != TopN || tasks[0].Name != "Pay rent" {
		t.Fatalf("first: %v %v %+v", ok, err, tasks)
	}
	for i := 0; i < 20; i++ {
		c.Top(ctx, srv.URL, "k", time.Second)
	}
	if n := fd.calls.Load(); n != 1 {
		t.Fatalf("%d requests within the TTL", n)
	}

	// Stale: answered at once from the cache while one refresh runs.
	now = now.Add(TTL + time.Second)
	fd.set(func(f *fakeDonetick) { f.delay = 300 * time.Millisecond; f.body = `[{"id":1,"name":"New"}]` })
	start := time.Now()
	for i := 0; i < 5; i++ {
		if tasks, _, ok := c.Top(ctx, srv.URL, "k", time.Second); !ok || tasks[0].Name != "Pay rent" {
			t.Fatal("stale list not served")
		}
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("a stale load waited for Donetick")
	}
	waitFor(t, func() bool {
		_, _, ok := c.Top(ctx, srv.URL, "k", 0)
		c.mu.RLock()
		defer c.mu.RUnlock()
		return ok && c.tasks[0].Name == "New"
	})
	if n := fd.calls.Load(); n != 2 {
		t.Fatalf("%d requests after one refresh", n)
	}

	// Donetick goes down: the last good list stays up.
	now = now.Add(TTL + time.Second)
	fd.set(func(f *fakeDonetick) { f.delay = 0; f.fail = true })
	c.Top(ctx, srv.URL, "k", 0)
	waitFor(t, func() bool { return logged.Load() == 1 })
	if tasks, _, ok := c.Top(ctx, srv.URL, "k", 0); !ok || tasks[0].Name != "New" {
		t.Fatal("good list dropped on an error")
	}

	// New settings: nothing to show until it answers; a failure is kept
	// (and not retried) for ErrorTTL.
	calls := fd.calls.Load()
	if _, err, ok := c.Top(ctx, srv.URL, "other", 2*time.Second); ok || err == nil {
		t.Fatalf("failing settings: %v %v", ok, err)
	}
	c.Top(ctx, srv.URL, "other", time.Second)
	if fd.calls.Load() != calls+1 {
		t.Fatal("a failure was retried within ErrorTTL")
	}

	// A slow first answer doesn't hold up the page.
	fd.set(func(f *fakeDonetick) { f.fail = false; f.delay = 500 * time.Millisecond })
	start = time.Now()
	if _, _, ok := c.Top(ctx, srv.URL, "third", 50*time.Millisecond); ok {
		t.Fatal("slow answer reported ready")
	}
	if time.Since(start) > 300*time.Millisecond {
		t.Fatal("waited past the deadline")
	}
	waitFor(t, func() bool { _, _, ok := c.Top(ctx, srv.URL, "third", 0); return ok })

	// Check bypasses the cache; Forget clears it.
	top, total, err := c.Check(ctx, srv.URL, "fourth")
	if err != nil || total != 1 || len(top) != 1 {
		t.Fatalf("check: %v %d %v", top, total, err)
	}
	c.Forget()
	c.mu.RLock()
	have := c.have
	c.mu.RUnlock()
	if have {
		t.Fatal("not forgotten")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func TestAssignees(t *testing.T) {
	tasks, err := Parse([]byte(`[
		{"id": 1, "name": "Dishes", "assignedTo": 7},
		{"id": 2, "name": "Bins", "assigned_to": "8", "assignees": [{"userId": 7}, {"userId": 8}]},
		{"id": 3, "name": "Plants", "assignees": [{"userId": 9}, 10]},
		{"id": 4, "name": "Anyone"}
	]`))
	if err != nil || len(tasks) != 4 {
		t.Fatalf("%v %+v", err, tasks)
	}
	if tasks[0].AssignedTo != 7 || tasks[1].AssignedTo != 8 || len(tasks[1].Assignees) != 2 || len(tasks[2].Assignees) != 2 || tasks[2].Assignees[1] != 10 {
		t.Fatalf("%+v", tasks)
	}
	for _, c := range []struct {
		task int
		uid  int64
		want bool
	}{{0, 7, true}, {0, 8, false}, {1, 7, false}, {1, 8, true}, {2, 10, true}, {2, 7, false}, {3, 7, false}} {
		if got := tasks[c.task].For(c.uid); got != c.want {
			t.Errorf("task %d for %d: %v", c.task, c.uid, got)
		}
	}
}

func TestComplete(t *testing.T) {
	var gotPath, gotKey, gotMethod string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey, gotMethod = r.URL.Path, r.Header.Get("secretkey"), r.Method
		w.WriteHeader(status)
		w.Write([]byte(`{"res":{}}`))
	}))
	defer srv.Close()
	if err := Complete(context.Background(), srv.Client(), srv.URL, "tok", 42, 0); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/eapi/v1/chore/42/complete" || gotKey != "tok" {
		t.Fatalf("%s %s %q", gotMethod, gotPath, gotKey)
	}
	status = http.StatusUnauthorized
	if err := Complete(context.Background(), srv.Client(), srv.URL, "tok", 42, 0); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401: %v", err)
	}
	if err := Complete(context.Background(), srv.Client(), srv.URL, "tok", 0, 0); err == nil {
		t.Fatal("id 0 accepted")
	}
}

func TestBoard(t *testing.T) {
	now := time.Now()
	today := now.Add(-time.Minute).UTC().Format(time.RFC3339)
	yesterday := now.Add(-26 * time.Hour).UTC().Format(time.RFC3339)
	var mu sync.Mutex
	var gotQuery, gotComplete string
	var calls atomic.Int32
	var membersStatus atomic.Int32
	membersStatus.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("secretkey") != "tok" {
			w.WriteHeader(401)
			return
		}
		calls.Add(1)
		switch r.URL.Path {
		case MembersPath:
			w.WriteHeader(int(membersStatus.Load()))
			w.Write([]byte(`{"res":[
				{"userId":1,"displayName":"Mum","points":"40","pointsRedeemed":10,"isActive":true},
				{"userId":2,"displayName":"","username":"sam","points":5},
				{"userId":3,"displayName":"Gone","isActive":false}]}`))
		case HistoryPath:
			mu.Lock()
			gotQuery = r.URL.RawQuery
			mu.Unlock()
			w.Write([]byte(`{"res":[
				{"choreId":7,"completedBy":1,"performedAt":"` + today + `","status":1,"points":3},
				{"choreId":8,"completedBy":2,"performedAt":"` + today + `","status":2},
				{"choreId":9,"completedBy":2,"performedAt":"` + yesterday + `","status":1},
				{"choreId":10,"completedBy":2,"performedAt":"` + today + `"}]}`))
		case "/eapi/v1/chore/7/complete":
			gotComplete = r.URL.RawQuery
		}
	}))
	defer srv.Close()

	c := NewBoardCache(srv.Client())
	b := c.Get(context.Background(), srv.URL, "tok")
	if b.MembersErr != nil || b.DoneErr != nil {
		t.Fatal(b.MembersErr, b.DoneErr)
	}
	if len(b.Members) != 2 || b.Members[0] != (Member{1, "Mum", 30}) || b.Members[1] != (Member{2, "sam", 5}) {
		t.Fatalf("members: %+v", b.Members)
	}
	if len(b.Done) != 2 || b.Done[0].ChoreID != 7 || b.Done[0].CompletedBy != 1 || b.Done[1].ChoreID != 10 {
		t.Fatalf("done: %+v", b.Done)
	}
	mu.Lock()
	q := gotQuery
	mu.Unlock()
	if q != "limit=1&members=true" {
		t.Fatalf("query %q", q)
	}
	c.Get(context.Background(), srv.URL, "tok")
	if calls.Load() != 2 {
		t.Fatalf("not cached: %d calls", calls.Load())
	}
	c.Forget()
	membersStatus.Store(http.StatusForbidden) // a token without circle:read
	b = c.Get(context.Background(), srv.URL, "tok")
	if !errors.Is(b.MembersErr, ErrUnauthorized) || b.DoneErr != nil || len(b.Done) != 2 {
		t.Fatalf("half a board: %+v", b)
	}
	if b := c.Get(context.Background(), srv.URL, "wrong"); b.MembersErr == nil || b.DoneErr == nil {
		t.Fatal("wrong token cached as the right one")
	}

	if err := Complete(context.Background(), srv.Client(), srv.URL, "tok", 7, 2); err != nil || gotComplete != "completedBy=2" {
		t.Fatalf("completedBy: %v %q", err, gotComplete)
	}
}

func TestCompleteRefused(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":"User is not assigned to chore"}`:     "Ada isn't assigned",
		`{"error":"Chore is out of completion window"}`: "too early",
		`{"message":"Something else"}`:                  "didn't take that: Something else",
		`not json`:                                      "Donetick didn't take that.",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(body))
		}))
		err := Complete(context.Background(), srv.Client(), srv.URL, "tok", 7, 0)
		srv.Close()
		var refused *RefusedError
		if !errors.As(err, &refused) || !strings.Contains(refused.Friendly("Ada"), want) {
			t.Errorf("%s: %v", body, err)
		}
	}
}
