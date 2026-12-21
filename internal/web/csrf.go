// SameOrigin CSRF defense-in-depth middleware (port of web/csrf.py),
// hardened for HTTPS reverse-proxy deployments (Caddy / Tailscale / Cloudflare).
package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

var safeMethods = map[string]bool{
	http.MethodGet:     true,
	http.MethodHead:    true,
	http.MethodOptions: true,
	http.MethodTrace:   true,
}

var allowedFetchSites = map[string]bool{
	"same-origin": true,
	"none":        true,
}

// forwardedProto returns the client-facing scheme from X-Forwarded-Proto
// ("http" or "https"), or "" if absent/unrecognized. Because PingFin binds
// strictly to 127.0.0.1 behind a local edge proxy (Caddy, tailscale serve,
// or cloudflared), X-Forwarded-Proto reflects the TLS termination at the edge.
func forwardedProto(r *http.Request) string {
	raw := r.Header.Get("X-Forwarded-Proto")
	if raw == "" {
		return ""
	}
	// Multi-hop chains (e.g. Cloudflare -> Caddy -> PingFin) list the
	// client-facing protocol first.
	first, _, _ := strings.Cut(raw, ",")
	switch strings.ToLower(strings.TrimSpace(first)) {
	case "https":
		return "https"
	case "http":
		return "http"
	default:
		return ""
	}
}

// RequestIsHTTPS reports whether the client connected over HTTPS either
// directly (r.TLS != nil) or via the local reverse proxy
// (X-Forwarded-Proto: https).
func RequestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	return r.TLS != nil || forwardedProto(r) == "https"
}

// expectedRequestScheme returns "https" or "http" when the transport scheme is
// known (direct TLS or explicit X-Forwarded-Proto), or "" when unproxied plain
// HTTP has no forwarded header (e.g. local dev on 127.0.0.1:3000).
func expectedRequestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return forwardedProto(r)
}

// stripDefaultPort removes :443 for https or :80 for http so that explicit
// default ports in Host or Origin compare equal (e.g. "host:443" == "host"
// under https, while non-default ports like :8443 or :3000 remain intact).
func stripDefaultPort(host, scheme string) string {
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return host
}

func matchesOrigin(urlValue, hostHeader, expectedScheme string) bool {
	parsed, err := url.Parse(urlValue)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if expectedScheme != "" && scheme != expectedScheme {
		return false
	}
	if parsed.Host == "" {
		return false
	}
	parsedHost := stripDefaultPort(parsed.Host, scheme)
	reqHost := stripDefaultPort(strings.TrimSpace(hostHeader), scheme)
	return strings.EqualFold(parsedHost, reqHost)
}

// IsSameOriginRequest reports whether the request satisfies the same-origin
// checks of csrf.py: safe methods always pass; otherwise Sec-Fetch-Site,
// Origin, then Referer must corroborate the Host header (and transport scheme
// when TLS or X-Forwarded-Proto is present).
func IsSameOriginRequest(r *http.Request) bool {
	if safeMethods[strings.ToUpper(r.Method)] {
		return true
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return false
	}
	expectedScheme := expectedRequestScheme(r)
	secFetchSite, hasFetchSite := headerValue(r, "Sec-Fetch-Site")
	origin, hasOrigin := headerValue(r, "Origin")

	if hasFetchSite && !allowedFetchSites[strings.ToLower(strings.TrimSpace(secFetchSite))] {
		return false
	}
	if hasOrigin {
		cleaned := strings.TrimSpace(origin)
		if strings.EqualFold(cleaned, "null") {
			return false
		}
		return matchesOrigin(cleaned, host, expectedScheme)
	}
	if hasFetchSite {
		return true
	}
	referer, hasReferer := headerValue(r, "Referer")
	if !hasReferer {
		return false
	}
	return matchesOrigin(strings.TrimSpace(referer), host, expectedScheme)
}

func headerValue(r *http.Request, name string) (string, bool) {
	values, ok := r.Header[http.CanonicalHeaderKey(name)]
	if !ok || len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// SameOriginMiddleware rejects cross-origin mutating requests with 403.
// It is the outermost middleware in the stack (see server.go).
func SameOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsSameOriginRequest(r) {
			http.Error(w, "Forbidden: cross-origin request rejected", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
