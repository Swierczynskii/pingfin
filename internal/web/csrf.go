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

func forwardedProto(r *http.Request) string {
	raw := r.Header.Get("X-Forwarded-Proto")
	if raw == "" {
		return ""
	}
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

func RequestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	return r.TLS != nil || forwardedProto(r) == "https"
}

func expectedRequestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return forwardedProto(r)
}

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

func SameOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsSameOriginRequest(r) {
			http.Error(w, "Forbidden: cross-origin request rejected", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
