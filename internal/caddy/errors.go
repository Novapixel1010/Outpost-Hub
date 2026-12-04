package caddy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
)

// StatusError is a non-200 answer from the admin API.
type StatusError struct {
	Code    int
	Message string // Caddy's {"error": "..."} text, if any
}

func (e *StatusError) Error() string {
	s := fmt.Sprintf("caddy admin API: %d %s", e.Code, http.StatusText(e.Code))
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// caddyMessage pulls the error text out of a Caddy error response.
func caddyMessage(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return truncate(e.Error)
	}
	return truncate(strings.TrimSpace(string(body)))
}

func truncate(s string) string {
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// Explain turns a fetch error into a short message for the Admin panel.
func Explain(t Target, err error) string {
	var se *StatusError
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknownAuth x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	where := t.Display()
	switch {
	case errors.As(err, &se):
		switch {
		case se.Code == http.StatusForbidden && strings.Contains(se.Message, "host not allowed"):
			return "403 host not allowed: Caddy's admin API refused the Host header (" + se.Message +
				"). Add this address to admin.origins in Caddy's config, or connect through the Unix socket."
		case se.Code == http.StatusForbidden:
			return "403 forbidden: " + orDefault(se.Message, "Caddy's admin API refused the request")
		case se.Code == http.StatusNotFound:
			return "404 not found: this address answers, but it doesn't look like Caddy's admin API"
		default:
			return fmt.Sprintf("%d %s from the admin API%s", se.Code, http.StatusText(se.Code), prefixed(se.Message))
		}
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		return "timeout: no answer from " + where + " within a few seconds"
	case t.Socket != "" && errors.Is(err, os.ErrNotExist):
		return "socket not found: " + t.Socket + " doesn't exist in this container. Is the socket's folder mounted?"
	case errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES):
		if t.Socket != "" {
			return "permission denied: can't open " + t.Socket +
				". Outpost Hub runs as user 65532; it needs read and write access to the socket and to open its folder."
		}
		return "permission denied connecting to " + where
	case errors.Is(err, syscall.ECONNREFUSED):
		if t.Socket != "" {
			return "connection refused: " + t.Socket + " exists, but nothing is listening on it. Is Caddy running?"
		}
		return "connection refused: nothing is listening at " + where + ". Is Caddy running, and is its admin API listening on that address (not only localhost)?"
	case errors.As(err, &dnsErr):
		return "host not found: can't resolve " + dnsErr.Name
	case errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH):
		return "no route to " + where
	case errors.As(err, &certErr), errors.As(err, &unknownAuth), errors.As(err, &hostnameErr):
		return "TLS certificate not trusted: " + err.Error()
	case strings.Contains(err.Error(), "decode caddy config"):
		return "unexpected answer: " + where + " replied, but not with Caddy's config"
	case strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return "this address speaks plain HTTP: use http:// instead of https://"
	}
	return strings.TrimPrefix(err.Error(), "caddy admin API: ")
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func prefixed(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}
