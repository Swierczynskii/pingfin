package web

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
}

func TestSameOriginMatrix(t *testing.T) {
	t.Parallel()
	handler := SameOriginMiddleware(okHandler())

	cases := []struct {
		name    string
		method  string
		headers map[string]string
		host    string
		want    int
	}{
		{"safe GET cross-site allowed", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, "", http.StatusOK},
		{"same-origin post allowed", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:3000"}, "", http.StatusOK},
		{"sec-fetch none without origin allowed", http.MethodPost, map[string]string{"Sec-Fetch-Site": "none"}, "", http.StatusOK},
		{"cross-site rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "http://127.0.0.1:3000"}, "", http.StatusForbidden},
		{"same-site rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "http://127.0.0.1:3000"}, "", http.StatusForbidden},
		{"origin mismatch rejected", http.MethodPost, map[string]string{"Origin": "https://evil.example"}, "", http.StatusForbidden},
		{"origin mismatch even with same-origin fetch site", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://evil.example"}, "", http.StatusForbidden},
		{"null origin rejected", http.MethodPost, map[string]string{"Origin": "null"}, "", http.StatusForbidden},
		{"matching origin without fetch site allowed", http.MethodPost, map[string]string{"Origin": "http://127.0.0.1:3000"}, "", http.StatusOK},
		{"referer fallback matching host allowed", http.MethodPost, map[string]string{"Referer": "http://127.0.0.1:3000/accounts"}, "", http.StatusOK},
		{"referer fallback mismatched host rejected", http.MethodPost, map[string]string{"Referer": "https://evil.example/phish"}, "", http.StatusForbidden},
		{"no origin/fetch/referer rejected", http.MethodPost, nil, "", http.StatusForbidden},
		{"delete without evidence rejected", http.MethodDelete, nil, "", http.StatusForbidden},
		{"put same-origin allowed", http.MethodPut, map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:3000"}, "", http.StatusOK},
		{"missing host rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-origin"}, " ", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, "/_test/mutate", nil)
			req.Host = "127.0.0.1:3000"
			if tc.host != "" {
				req.Host = tc.host
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == http.StatusForbidden && rec.Body.String() != "Forbidden: cross-origin request rejected\n" {
				t.Fatalf("403 body = %q", rec.Body.String())
			}
		})
	}
}

func TestRequestIsHTTPS(t *testing.T) {
	t.Parallel()

	if RequestIsHTTPS(nil) {
		t.Fatal("nil request should not be HTTPS")
	}

	cases := []struct {
		name      string
		directTLS bool
		xfp       string
		want      bool
	}{
		{"plain localhost dev", false, "", false},
		{"direct TLS", true, "", true},
		{"direct TLS overrides http xfp", true, "http", true},
		{"caddy xfp https", false, "https", true},
		{"caddy xfp uppercase HTTPS", false, "HTTPS", true},
		{"multi-hop cloudflare then caddy", false, "https, http", true},
		{"caddy xfp http", false, "http", false},
		{"multi-hop http client", false, "http, https", false},
		{"unrecognized xfp", false, "ftp", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.directTLS {
				req.TLS = &tls.ConnectionState{}
			}
			if tc.xfp != "" {
				req.Header.Set("X-Forwarded-Proto", tc.xfp)
			}
			if got := RequestIsHTTPS(req); got != tc.want {
				t.Fatalf("RequestIsHTTPS() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSameOriginHTTPSReverseProxy(t *testing.T) {
	t.Parallel()
	handler := SameOriginMiddleware(okHandler())

	cases := []struct {
		name      string
		host      string
		directTLS bool
		headers   map[string]string
		want      int
	}{
		{
			name: "caddy LAN HTTPS same-origin allowed",
			host: "pingfin.home.arpa",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Sec-Fetch-Site":    "same-origin",
				"Origin":            "https://pingfin.home.arpa",
			},
			want: http.StatusOK,
		},
		{
			name: "caddy LAN HTTPS referer fallback allowed",
			host: "pingfin.home.arpa",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Referer":           "https://pingfin.home.arpa/settings",
			},
			want: http.StatusOK,
		},
		{
			name: "tailscale HTTPS allowed",
			host: "pingfin.tailnet.ts.net",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Sec-Fetch-Site":    "same-origin",
				"Origin":            "https://pingfin.tailnet.ts.net",
			},
			want: http.StatusOK,
		},
		{
			name: "multi-hop cloudflare HTTPS allowed",
			host: "pingfin.example.com",
			headers: map[string]string{
				"X-Forwarded-Proto": "https, http",
				"Origin":            "https://pingfin.example.com",
			},
			want: http.StatusOK,
		},
		{
			name: "custom HTTPS port allowed",
			host: "pingfin.home.arpa:8443",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Origin":            "https://pingfin.home.arpa:8443",
			},
			want: http.StatusOK,
		},
		{
			name: "custom HTTPS port mismatch rejected",
			host: "pingfin.home.arpa:8443",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Origin":            "https://pingfin.home.arpa",
			},
			want: http.StatusForbidden,
		},
		{
			name: "explicit default port 443 in Host normalized",
			host: "pingfin.home.arpa:443",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Origin":            "https://pingfin.home.arpa",
			},
			want: http.StatusOK,
		},
		{
			name: "explicit default port 443 in Origin normalized",
			host: "pingfin.home.arpa",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Origin":            "https://pingfin.home.arpa:443",
			},
			want: http.StatusOK,
		},
		{
			name: "IPv6 default port 443 normalized",
			host: "[::1]:443",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Origin":            "https://[::1]",
			},
			want: http.StatusOK,
		},
		{
			name: "explicit default port 80 over HTTP normalized",
			host: "pingfin.home.arpa:80",
			headers: map[string]string{
				"X-Forwarded-Proto": "http",
				"Origin":            "http://pingfin.home.arpa",
			},
			want: http.StatusOK,
		},
		{
			name: "port 443 not stripped for HTTP origin",
			host: "pingfin.home.arpa:443",
			headers: map[string]string{
				"X-Forwarded-Proto": "http",
				"Origin":            "http://pingfin.home.arpa",
			},
			want: http.StatusForbidden,
		},
		{
			name: "cross-scheme http origin against HTTPS proxy rejected",
			host: "pingfin.home.arpa",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Origin":            "http://pingfin.home.arpa",
			},
			want: http.StatusForbidden,
		},
		{
			name: "cross-scheme http origin rejected even with same-origin fetch site",
			host: "pingfin.home.arpa",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Sec-Fetch-Site":    "same-origin",
				"Origin":            "http://pingfin.home.arpa",
			},
			want: http.StatusForbidden,
		},
		{
			name: "cross-scheme http referer against HTTPS proxy rejected",
			host: "pingfin.home.arpa",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"Referer":           "http://pingfin.home.arpa/settings",
			},
			want: http.StatusForbidden,
		},
		{
			name: "cross-scheme https origin against HTTP proxy rejected",
			host: "pingfin.home.arpa",
			headers: map[string]string{
				"X-Forwarded-Proto": "http",
				"Origin":            "https://pingfin.home.arpa",
			},
			want: http.StatusForbidden,
		},
		{
			name:      "direct TLS accepts https origin",
			host:      "pingfin.home.arpa",
			directTLS: true,
			headers: map[string]string{
				"Origin": "https://pingfin.home.arpa",
			},
			want: http.StatusOK,
		},
		{
			name:      "direct TLS rejects http origin",
			host:      "pingfin.home.arpa",
			directTLS: true,
			headers: map[string]string{
				"Origin": "http://pingfin.home.arpa",
			},
			want: http.StatusForbidden,
		},
		{
			name: "localhost dev HTTP without X-Forwarded-Proto allowed",
			host: "localhost:3000",
			headers: map[string]string{
				"Sec-Fetch-Site": "same-origin",
				"Origin":         "http://localhost:3000",
			},
			want: http.StatusOK,
		},
		{
			name: "loopback dev HTTP without X-Forwarded-Proto allowed",
			host: "127.0.0.1:3000",
			headers: map[string]string{
				"Origin": "http://127.0.0.1:3000",
			},
			want: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, "/settings/market-data", nil)
			req.Host = tc.host
			if tc.directTLS {
				req.TLS = &tls.ConnectionState{}
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
