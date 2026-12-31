package view

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// loginHeader is set by `tailscale serve` for a request from a user node.
// The proxy removes a value that a client sends.
const loginHeader = "Tailscale-User-Login"

// AllowLogins limits who can use next. With an empty list it returns next
// unchanged, so every request is accepted.
//
// With a non-empty list it accepts two kinds of request:
//   - a request whose Tailscale-User-Login header matches an entry (outer
//     spaces removed, ASCII case ignored);
//   - a local request (see isLocal).
//
// It refuses every other request with a plain 403. The response and the
// handler hold no login.
func AllowLogins(logins []string, next http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(logins))
	for _, l := range logins {
		if l = normalizeLogin(l); l != "" {
			allowed[l] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if login := normalizeLogin(r.Header.Get(loginHeader)); login != "" {
			if _, ok := allowed[login]; ok {
				next.ServeHTTP(w, r)
				return
			}
		} else if isLocal(r) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte("forbidden\n"))
	})
}

func normalizeLogin(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// isLocal reports whether r comes straight from the machine: it has no
// Tailscale-User-Login header, no forwarding header, and its Host is a
// loopback name or a loopback IP address.
func isLocal(r *http.Request) bool {
	for _, h := range []string{loginHeader, "X-Forwarded-For", "X-Forwarded-Host", "Forwarded"} {
		if _, ok := r.Header[http.CanonicalHeaderKey(h)]; ok {
			return false
		}
	}
	return isLoopbackHost(r.Host)
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}
