package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/novapixel1010/outpost-hub/internal/config"
)

// The Big Screen's network fence: its page, live data, task buttons and
// voice webhook answer only devices on its trusted networks (by default
// the home network). Behind a reverse proxy such as Caddy every request
// comes from the proxy, so the addresses the proxy forwards count too:
// any one of them outside the trusted networks is refused. A client can
// add made-up entries to X-Forwarded-For, but the proxy appends the real
// address, so that never lets anyone in. Requests through a Cloudflare
// tunnel (CF-Connecting-IP) come from the internet and are refused.

// wallClientTrusted reports whether r comes from a trusted network.
func wallClientTrusted(r *http.Request, nets config.WallNets) bool {
	if nets.Any {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil || !nets.Contains(peer) {
		return false
	}
	h := r.Header
	if h.Get("CF-Connecting-IP") != "" {
		return false
	}
	for _, a := range forwardedAddrs(h) {
		if !nets.Contains(a) {
			return false
		}
	}
	return true
}

// forwardedAddrs collects the client addresses reverse proxies report.
// Entries that aren't addresses ("unknown", obfuscated names) are skipped.
func forwardedAddrs(h http.Header) []netip.Addr {
	var out []netip.Addr
	add := func(v string) {
		v = strings.Trim(strings.TrimSpace(v), `"`)
		if v == "" {
			return
		}
		if host, _, err := net.SplitHostPort(v); err == nil {
			v = host
		}
		if a, err := netip.ParseAddr(strings.Trim(v, "[]")); err == nil {
			out = append(out, a)
		}
	}
	for _, line := range h.Values("X-Forwarded-For") {
		for _, v := range strings.Split(line, ",") {
			add(v)
		}
	}
	for _, name := range []string{"X-Real-IP", "True-Client-IP"} {
		for _, v := range h.Values(name) {
			add(v)
		}
	}
	for _, line := range h.Values("Forwarded") {
		for _, elem := range strings.Split(line, ",") {
			for _, pair := range strings.Split(elem, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
				if ok && strings.EqualFold(k, "for") {
					add(v)
				}
			}
		}
	}
	return out
}

// bigScreenNets is the saved trusted-network list ("private" if it can't
// be read, which validation prevents).
func bigScreenNets(b config.BigScreen) config.WallNets {
	n, err := config.ParseWallNets(b.WallNets)
	if err != nil {
		n, _ = config.ParseWallNets(config.DefaultWallNets)
	}
	return n
}

// wallAllowed reports whether r may use the Big Screen: from a trusted
// network, or (when admin is true) by the signed-in admin from anywhere.
func (s *Server) wallAllowed(r *http.Request, b config.BigScreen, admin bool) bool {
	if wallClientTrusted(r, bigScreenNets(b)) {
		return true
	}
	return admin && s.auth.Authenticated(r)
}

const wallRefused = "The wall display only answers devices on its trusted networks (Admin → Big Screen → General & Roster)."
