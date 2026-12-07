package beaconcal

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

// Stages of a request to BeaconCal, as FetchError.Stage names them.
const (
	StageRequest = "request"  // building the request (a bad address)
	StageDNS     = "dns"      // looking up the host name
	StageConnect = "connect"  // opening the TCP connection
	StageTLS     = "tls"      // the HTTPS handshake and certificate check
	StageWait    = "response" // waiting for BeaconCal to answer
	StageStatus  = "status"   // BeaconCal answered with an error status
	StageRead    = "read"     // reading the answer
	StageParse   = "parse"    // the answer wasn't an event list
)

// FetchError says why asking BeaconCal failed: the step that failed, a
// message with what to check (shown in the Admin panel), and details for
// the log. It never contains the API key.
type FetchError struct {
	// Msg is the explanation shown to the admin.
	Msg string
	// Stage is the step that failed (StageDNS, StageConnect, …).
	Stage string
	// URL is the address asked, without the query.
	URL string
	// Addr is the IP address and port connected to (or tried), if known.
	Addr string
	// Status is BeaconCal's HTTP status, if it answered.
	Status int
	// Elapsed is how long the attempt took.
	Elapsed time.Duration
	// Steps lists what happened, in order ("dns 2ms → 10.17.1.3", …).
	Steps []string
	// Cause is the underlying error, if any.
	Cause error

	kind error // ErrUnauthorized etc., for errors.Is
}

func (e *FetchError) Error() string { return e.Msg }

// Unwrap lets errors.Is match the error kinds and the cause.
func (e *FetchError) Unwrap() []error {
	var out []error
	if e.kind != nil {
		out = append(out, e.kind)
	}
	if e.Cause != nil {
		out = append(out, e.Cause)
	}
	return out
}

// LogAttrs returns slog key/value pairs describing err: for a FetchError
// the stage, address, timing and cause; otherwise just the error.
func LogAttrs(err error) []any {
	var fe *FetchError
	if !errors.As(err, &fe) {
		return []any{"err", err}
	}
	attrs := []any{"err", fe.Msg, "stage", fe.Stage, "request", "GET " + fe.URL, "elapsed", fe.Elapsed.Round(time.Millisecond).String()}
	if fe.Addr != "" {
		attrs = append(attrs, "addr", fe.Addr)
	}
	if fe.Status != 0 {
		attrs = append(attrs, "status", fe.Status)
	}
	if len(fe.Steps) > 0 {
		attrs = append(attrs, "steps", strings.Join(fe.Steps, "; "))
	}
	if fe.Cause != nil {
		attrs = append(attrs, "cause", fe.Cause.Error())
	}
	return attrs
}

// trace records what happened during one request (httptrace callbacks
// can run on other goroutines, hence the lock).
type trace struct {
	mu     sync.Mutex
	began  time.Time
	steps  []string
	status int
	events int

	dnsStarted, dnsDone bool
	dnsErr              error
	addr                string // last address a connection was tried to
	connected           bool
	tlsStarted, tlsDone bool
	tlsErr              error
}

func (t *trace) since() string { return time.Since(t.began).Round(time.Millisecond).String() }

func (t *trace) step(format string, args ...any) {
	t.steps = append(t.steps, fmt.Sprintf(format, args...)+" @"+t.since())
}

func (t *trace) clientTrace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		DNSStart: func(i httptrace.DNSStartInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.dnsStarted = true
			t.step("dns lookup %s", i.Host)
		},
		DNSDone: func(i httptrace.DNSDoneInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.dnsDone, t.dnsErr = true, i.Err
			if i.Err != nil {
				t.step("dns failed: %v", i.Err)
				return
			}
			ips := make([]string, 0, len(i.Addrs))
			for _, a := range i.Addrs {
				ips = append(ips, a.IP.String())
			}
			t.step("dns → %s", strings.Join(ips, ","))
		},
		ConnectStart: func(network, addr string) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.addr = addr
			t.step("connect %s", addr)
		},
		ConnectDone: func(network, addr string, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if err != nil {
				t.step("connect %s failed: %v", addr, err)
				return
			}
			t.connected, t.addr = true, addr
			t.step("connected %s", addr)
		},
		TLSHandshakeStart: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.tlsStarted = true
			t.step("tls handshake")
		},
		TLSHandshakeDone: func(cs tls.ConnectionState, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.tlsDone, t.tlsErr = true, err
			if err != nil {
				t.step("tls failed")
				return
			}
			t.step("tls ok (%s)", tls.VersionName(cs.Version))
		},
		GotConn: func(i httptrace.GotConnInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.connected = true
			if i.Conn != nil {
				t.addr = i.Conn.RemoteAddr().String()
			}
			if i.Reused {
				t.step("reused connection %s", t.addr)
			}
		},
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if i.Err != nil {
				t.step("sending request failed: %v", i.Err)
				return
			}
			t.step("request sent")
		},
		GotFirstResponseByte: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.step("first response byte")
		},
	}
}

// fail builds a FetchError for stage.
func (t *trace) fail(target, stage, msg string, cause error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return &FetchError{
		Msg: msg, Stage: stage, URL: target, Addr: t.addr, Status: t.status,
		Elapsed: time.Since(t.began), Steps: append([]string(nil), t.steps...), Cause: cause,
	}
}

// wrap marks err (a FetchError) as being of kind.
func (t *trace) wrap(err error, kind error) error {
	if fe, ok := err.(*FetchError); ok {
		fe.kind = kind
	}
	return err
}

// transportError explains a failed client.Do from how far the request got.
func (t *trace) transportError(target string, u *url.URL, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // drop the repeated URL (and its query)
	}
	t.mu.Lock()
	dnsStarted, dnsDone, dnsErr := t.dnsStarted, t.dnsDone, t.dnsErr
	addr, connected := t.addr, t.connected
	tlsStarted, tlsDone, tlsErr := t.tlsStarted, t.tlsDone, t.tlsErr
	t.mu.Unlock()

	timeout := isTimeout(err)
	host := u.Hostname()
	hostPort := u.Host
	if u.Port() == "" {
		if u.Scheme == "https" {
			hostPort += ":443"
		} else {
			hostPort += ":80"
		}
	}
	if addr == "" {
		addr = hostPort
	}
	limit := requestTimeout.String()

	switch {
	case dnsStarted && (!dnsDone || dnsErr != nil):
		if timeout {
			return t.fail(target, StageDNS, fmt.Sprintf("looking up the host name %q took longer than %s: check the DNS server Outpost Hub uses (in Docker, the container's), or use BeaconCal's IP address", host, limit), err)
		}
		return t.fail(target, StageDNS, fmt.Sprintf("couldn't find the host name %q: check the spelling, and that the DNS Outpost Hub uses (in Docker, the container's) knows it, or use BeaconCal's IP address", host), firstNonNil(dnsErr, err))

	case !connected:
		switch {
		case errors.Is(err, syscall.ECONNREFUSED):
			return t.fail(target, StageConnect, fmt.Sprintf("%s refused the connection: nothing is listening on that port. Check BeaconCal's port, and that it listens on all addresses (0.0.0.0), not only 127.0.0.1", addr), err)
		case errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH):
			return t.fail(target, StageConnect, fmt.Sprintf("no route to %s: Outpost Hub's network can't reach that address. In Docker, check the container can reach that subnet (a VLAN, VPN or firewall may be in the way)", addr), err)
		case timeout:
			return t.fail(target, StageConnect, fmt.Sprintf("couldn't open a connection to %s within %s: nothing answered. Check that BeaconCal is running on that port, that no firewall drops the traffic, and that the Outpost Hub container can reach that network (from Docker, try the BeaconCal container's name on a shared Docker network)", addr, limit), err)
		}
		return t.fail(target, StageConnect, fmt.Sprintf("couldn't connect to %s: %v", addr, err), err)

	case tlsStarted && (!tlsDone || tlsErr != nil):
		return t.fail(target, StageTLS, tlsMessage(firstNonNil(tlsErr, err), host, timeout, limit), firstNonNil(tlsErr, err))

	case strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return t.fail(target, StageTLS, fmt.Sprintf("%s speaks plain HTTP, not HTTPS: change the API URL to start with http://", hostPort), err)

	case timeout:
		return t.fail(target, StageWait, fmt.Sprintf("connected to %s, but no answer came within %s. Check that this port is BeaconCal (not another app), and if a reverse proxy is in front, that it can reach BeaconCal", addr, limit), err)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return t.fail(target, StageWait, fmt.Sprintf("%s closed the connection without answering: if the API URL starts with http://, the port may expect HTTPS (try https://), or a proxy refused the request", addr), err)
	}
	return t.fail(target, StageWait, fmt.Sprintf("the request to %s failed: %v", addr, err), err)
}

// tlsMessage explains a failed HTTPS handshake.
func tlsMessage(err error, host string, timeout bool, limit string) string {
	var unknown x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalid x509.CertificateInvalidError
	var recordErr tls.RecordHeaderError
	switch {
	case errors.As(err, &unknown):
		issuer := ""
		if unknown.Cert != nil {
			issuer = fmt.Sprintf(" (issued by %q)", unknown.Cert.Issuer.String())
		}
		return "BeaconCal's HTTPS certificate isn't trusted" + issuer + ": it's self-signed or from a private CA that Outpost Hub doesn't know. " +
			"Give Outpost Hub that CA certificate: mount it into the container's /etc/ssl/certs folder (public certificates keep working)" + certFileNote() +
			". Or use BeaconCal's plain http:// address on a shared Docker network, like http://beaconcal:8081"
	case errors.As(err, &hostErr):
		names := ""
		if hostErr.Certificate != nil {
			names = strings.Join(hostErr.Certificate.DNSNames, ", ")
		}
		if names == "" {
			names = "other names"
		}
		return fmt.Sprintf("BeaconCal's HTTPS certificate is for %s, not %q: use one of those names in the API URL, or fix the certificate", names, host)
	case errors.As(err, &invalid):
		if invalid.Reason == x509.Expired {
			return "BeaconCal's HTTPS certificate has expired, or this server's clock is wrong: " + invalid.Error()
		}
		return "BeaconCal's HTTPS certificate isn't valid: " + invalid.Error()
	case errors.As(err, &recordErr):
		return "that port doesn't speak HTTPS: change the API URL to start with http://"
	case timeout:
		return "the HTTPS handshake didn't finish within " + limit + ": check that the port expects HTTPS"
	}
	return "the HTTPS handshake with BeaconCal failed: " + err.Error()
}

// certFileNote mentions SSL_CERT_FILE or SSL_CERT_DIR when one is set,
// since then that's where the CA certificate must be.
func certFileNote() string {
	var notes []string
	if f := os.Getenv("SSL_CERT_FILE"); f != "" {
		notes = append(notes, fmt.Sprintf("SSL_CERT_FILE is %q", f))
	}
	if d := os.Getenv("SSL_CERT_DIR"); d != "" {
		notes = append(notes, fmt.Sprintf("SSL_CERT_DIR is %q, so put it there instead", d))
	}
	if len(notes) == 0 {
		return ""
	}
	return " (" + strings.Join(notes, "; ") + ")"
}

// apiMessage returns BeaconCal's {"error":{"message"}} text, cleaned up and
// short, or "".
func apiMessage(body []byte) string {
	var b struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &b) != nil {
		return ""
	}
	m := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, b.Error.Message)), " ")
	if r := []rune(m); len(r) > 160 {
		m = string(r[:159]) + "…"
	}
	return m
}

func withDetail(msg, detail string) string {
	if detail == "" {
		return msg
	}
	return msg + ": “" + detail + "”"
}

// proxyHint explains gateway errors from a reverse proxy in front of BeaconCal.
func proxyHint(resp *http.Response) string {
	switch resp.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return " (a reverse proxy answered: it couldn't reach BeaconCal behind it)"
	}
	return ""
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func firstNonNil(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "no Content-Type"
	}
	return s
}
