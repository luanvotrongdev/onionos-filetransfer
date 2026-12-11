package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// guard protects the device from other web pages open in the PC's browser.
// The server speaks plain HTTP on a LAN address, so it cannot rely on the
// browser's usual protections:
//
//   - Host must be an IP address (or localhost). A DNS-rebinding page reaches
//     the device under the attacker's domain name, which is refused here.
//   - Anything that changes state must carry an Origin equal to this server.
//     A cross-site form or fetch carries the other site's origin, or none.
//
// No CORS headers are ever sent, so other origins cannot read responses.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden", "Open this page using the address shown on the device.")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("Origin") != "http://"+r.Host {
				writeError(w, http.StatusForbidden, "forbidden", "Cross-site request refused.")
				return
			}
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func hostAllowed(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	_, err := netip.ParseAddr(host)
	return err == nil
}
