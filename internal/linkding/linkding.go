// Package linkding searches bookmarks on a Linkding server through its
// REST API: GET <base>/api/bookmarks/?q=…&limit=… with the API token in an
// "Authorization: Token …" header. Results are trimmed to what the
// dashboard's search shows: title, link, description, notes and tags.
package linkding

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// BookmarksPath is the REST API's bookmark list, under the base URL.
	BookmarksPath = "/api/bookmarks/"
	// Timeout bounds one request to Linkding.
	Timeout = 4 * time.Second
	// MaxBody caps how much of an answer is read.
	MaxBody = 2 << 20
	// Limit is how many bookmarks one search returns.
	Limit = 25
	// MaxQueryLen bounds a search's length.
	MaxQueryLen = 200
	// MaxTokenLen bounds an API token's length.
	MaxTokenLen = 512
	// MaxNameLen bounds the display name.
	MaxNameLen = 40

	maxTitleLen = 200
	maxDescLen  = 300
	maxNotesLen = 400
	maxTags     = 12
	maxTagLen   = 40
)

// requestTimeout is Timeout, shortened in tests.
var requestTimeout = Timeout

// Error kinds; errors from Search match them with errors.Is.
var (
	ErrUnauthorized = errors.New("Linkding refused the API token")
	ErrNotFound     = errors.New("no Linkding API at that address")
	ErrBadResponse  = errors.New("Linkding's answer wasn't a bookmark list")
)

// Bookmark is a search result as the dashboard shows it.
type Bookmark struct {
	ID          int64    `json:"id"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Notes       string   `json:"notes,omitempty"`
	Tags        []string `json:"tags"`
}

// Result is one search's answer.
type Result struct {
	Bookmarks []Bookmark
	// Count is how many bookmarks matched in all (Linkding's count).
	Count int
}

// NormalizeURL checks a base URL and trims it: http or https, a host, no
// user name or password, query or fragment, no trailing slash, and no
// pasted API path ("/api/bookmarks", "/api").
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("enter Linkding's address, like https://bookmarks.example.com")
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", errors.New("the address can't contain spaces")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%q isn't a valid URL", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("the address must start with http:// or https://")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", errors.New("the address needs a host name, like https://bookmarks.example.com")
	}
	if u.User != nil {
		return "", errors.New("leave the user name and password out of the address; use the API token field")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", errors.New("the address can't have a ? query or # fragment")
	}
	u.Path = trimAPIPath(u.Path)
	u.RawPath = ""
	return u.String(), nil
}

func trimAPIPath(p string) string {
	p = strings.TrimRight(p, "/")
	for _, suffix := range []string{"/api/bookmarks", "/api"} {
		if strings.HasSuffix(strings.ToLower(p), suffix) {
			return strings.TrimRight(p[:len(p)-len(suffix)], "/")
		}
	}
	return p
}

// CleanToken trims an API token and checks it can go in a header.
func CleanToken(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	t = strings.TrimPrefix(t, "Token ")
	if len(t) > MaxTokenLen || strings.ContainsFunc(t, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", errors.New("that doesn't look like a Linkding API token")
	}
	return t, nil
}

// CleanName trims the display name; "" becomes the default.
func CleanName(raw, def string) (string, error) {
	n := strings.Join(strings.Fields(raw), " ")
	switch {
	case n == "":
		return def, nil
	case utf8.RuneCountInString(n) > MaxNameLen:
		return "", fmt.Errorf("the display name is longer than %d characters", MaxNameLen)
	case strings.ContainsFunc(n, unicode.IsControl):
		return "", errors.New("the display name contains control characters")
	}
	return n, nil
}

// apiBookmark is a bookmark as Linkding's API returns it (the fields used).
type apiBookmark struct {
	ID                 int64    `json:"id"`
	URL                string   `json:"url"`
	Title              string   `json:"title"`
	Description        string   `json:"description"`
	Notes              string   `json:"notes"`
	WebsiteTitle       string   `json:"website_title"`
	WebsiteDescription string   `json:"website_description"`
	TagNames           []string `json:"tag_names"`
}

type apiList struct {
	Count   int            `json:"count"`
	Results *[]apiBookmark `json:"results"`
}

// Search asks Linkding for bookmarks matching q (Linkding's own search
// syntax, so "#tag" works too). The token is only sent in the
// Authorization header, never logged or put in an error.
func Search(ctx context.Context, client *http.Client, base, token, q string, limit int) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	base = strings.TrimRight(base, "/")
	if u, err := url.Parse(base); err == nil {
		u.Path = trimAPIPath(u.Path)
		base = u.String()
	}
	v := url.Values{}
	v.Set("q", q)
	v.Set("limit", fmt.Sprint(limit))
	target := base + BookmarksPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"?"+v.Encode(), nil)
	if err != nil {
		return Result{}, errors.New("the Linkding address isn't usable")
	}
	req.Header.Set("Authorization", "Token "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, explain(req.URL, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Result{}, fmt.Errorf("%w (%s; create one in Linkding under Settings → Integrations → REST API)", ErrUnauthorized, resp.Status)
	case resp.StatusCode == http.StatusNotFound:
		return Result{}, fmt.Errorf("%w: %s answered 404 for %s (the URL should be Linkding's base address, like https://bookmarks.example.com)",
			ErrNotFound, req.URL.Host, BookmarksPath)
	case resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout:
		return Result{}, fmt.Errorf("Linkding answered %s (a reverse proxy couldn't reach Linkding behind it)", resp.Status)
	case resp.StatusCode != http.StatusOK:
		return Result{}, fmt.Errorf("Linkding answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return Result{}, fmt.Errorf("the connection broke while reading Linkding's answer: %v", err)
	}
	if len(body) > MaxBody {
		return Result{}, fmt.Errorf("Linkding's answer was larger than %d MB", MaxBody>>20)
	}
	var list apiList
	if err := json.Unmarshal(body, &list); err != nil || list.Results == nil {
		ct := resp.Header.Get("Content-Type")
		if !strings.Contains(ct, "json") {
			return Result{}, fmt.Errorf("%w (it sent %q, not JSON: is the URL Linkding itself, not a login page?)", ErrBadResponse, ct)
		}
		return Result{}, ErrBadResponse
	}
	out := Result{Count: list.Count, Bookmarks: make([]Bookmark, 0, len(*list.Results))}
	for _, b := range *list.Results {
		if bm, ok := clean(b); ok {
			out.Bookmarks = append(out.Bookmarks, bm)
		}
	}
	return out, nil
}

// clean turns an API bookmark into a result, or drops it when its link
// isn't http or https (nothing else is offered as a link).
func clean(b apiBookmark) (Bookmark, bool) {
	u, err := url.Parse(strings.TrimSpace(b.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Bookmark{}, false
	}
	bm := Bookmark{ID: b.ID, URL: u.String()}
	bm.Title = short(firstText(b.Title, b.WebsiteTitle), maxTitleLen)
	if bm.Title == "" {
		bm.Title = short(u.Host+strings.TrimRight(u.Path, "/"), maxTitleLen)
	}
	bm.Description = short(firstText(b.Description, b.WebsiteDescription), maxDescLen)
	bm.Notes = shortKeepLines(b.Notes, maxNotesLen)
	bm.Tags = []string{}
	for _, t := range b.TagNames {
		if t = short(t, maxTagLen); t != "" && len(bm.Tags) < maxTags {
			bm.Tags = append(bm.Tags, t)
		}
	}
	return bm, true
}

func firstText(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// short collapses white space and control characters and cuts s to n
// characters.
func short(s string, n int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
	return cut(s, n)
}

// shortKeepLines is short, but keeps line breaks (notes are often lists),
// at most three blank-free lines.
func shortKeepLines(s string, n int) string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = short(l, n); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 6 {
		lines = append(lines[:6], "…")
	}
	return cut(strings.Join(lines, "\n"), n)
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// explain turns a failed request into a message saying what to check.
func explain(u *url.URL, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // drop the URL, which has the query
	}
	host := u.Host
	var dnsErr *net.DNSError
	var unknown x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	timeout := errors.Is(err, context.DeadlineExceeded)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		timeout = true
	}
	var opErr *net.OpError
	dialing := errors.As(err, &opErr) && opErr.Op == "dial"
	switch {
	case errors.As(err, &dnsErr):
		return fmt.Errorf("couldn't find the host name %q: check the spelling, or use Linkding's IP address or container name (%v)", u.Hostname(), err)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("%s refused the connection: nothing is listening on that port (%v)", host, err)
	case errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH):
		return fmt.Errorf("no route to %s: Outpost Hub's network can't reach that address (%v)", host, err)
	case errors.As(err, &unknown):
		return fmt.Errorf("Linkding's HTTPS certificate isn't trusted (self-signed or a private CA): mount the CA into the container's /etc/ssl/certs, or use Linkding's http:// address on a shared Docker network (%v)", err)
	case errors.As(err, &hostErr):
		return fmt.Errorf("Linkding's HTTPS certificate is for another host name (%v)", err)
	case strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return fmt.Errorf("%s speaks plain HTTP: change the URL to start with http://", host)
	case timeout && dialing:
		return fmt.Errorf("couldn't open a connection to %s within %s: check Linkding runs on that port and that Outpost Hub's container can reach that network", host, requestTimeout)
	case timeout:
		return fmt.Errorf("Linkding at %s didn't answer within %s", host, requestTimeout)
	}
	return fmt.Errorf("couldn't reach Linkding at %s: %v", host, err)
}
