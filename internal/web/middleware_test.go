package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUiLanguageMiddlewareENPLAndStaticSkip(t *testing.T) {
	t.Parallel()
	var seen []string
	handler := UiLanguageMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, LangFromContext(r.Context()))
		w.WriteHeader(http.StatusOK)
	}), func(context.Context) string { return "pl" })

	for _, path := range []string{"/", "/etl/status"} {
		seen = nil
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if len(seen) != 1 || seen[0] != "pl" {
			t.Fatalf("%s: ctx lang = %v, want [pl]", path, seen)
		}
	}

	seen = nil
	req := httptest.NewRequest(http.MethodGet, "/static/css/app.css", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if len(seen) != 1 || seen[0] != "en" {
		t.Fatalf("static: ctx lang = %v, want [en] (default)", seen)
	}

	calls := 0
	healthHandler := UiLanguageMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), func(context.Context) string { calls++; return "pl" })
	healthHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/health", nil))
	if calls != 0 {
		t.Fatalf("/health: lang func called %d times, want 0", calls)
	}

	healthHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if calls != 1 {
		t.Fatalf("/healthz: lang func calls = %d, want 1", calls)
	}
}

func TestEtlWriteGuard409AndHtmxHeaders(t *testing.T) {
	t.Parallel()
	translator := mustTranslator(t)
	templates, err := NewTemplates(translator, "test")
	if err != nil {
		t.Fatalf("NewTemplates: %v", err)
	}
	locked := true
	guard := EtlWriteGuardMiddleware(okHandler(), WriteGuardOptions{
		DBPath:     "/tmp/pingfin-test.db",
		LockHeld:   func(string) bool { return locked },
		Translator: translator,
		Templates:  templates,
	})

	sameOrigin := map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:3000"}

	locked = false
	req := httptest.NewRequest(http.MethodPost, "/_test/mutate", nil)
	req.Host = "127.0.0.1:3000"
	for k, v := range sameOrigin {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	guard.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unlocked POST status = %d, want 200", rec.Code)
	}

	locked = true
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {

		req := httptest.NewRequest(method, "/_test/mutate", nil)
		req.Host = "127.0.0.1:3000"
		for k, v := range sameOrigin {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s locked status = %d, want 409", method, rec.Code)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["detail"] == "" {
			t.Fatalf("%s locked JSON = %q err=%v", method, rec.Body.String(), err)
		}
		if !strings.Contains(body["detail"], "temporarily paused") {
			t.Fatalf("%s detail = %q", method, body["detail"])
		}

		req = httptest.NewRequest(method, "/_test/mutate", nil)
		req.Host = "127.0.0.1:3000"
		for k, v := range sameOrigin {
			req.Header.Set(k, v)
		}
		req.Header.Set("HX-Request", "true")
		rec = httptest.NewRecorder()
		guard.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s HTMX locked status = %d, want 409", method, rec.Code)
		}
		if rec.Header().Get("HX-Retarget") != "#status-banner" || rec.Header().Get("HX-Reswap") != "innerHTML" {
			t.Fatalf("%s HTMX headers = %v", method, rec.Header())
		}
		if !strings.Contains(rec.Body.String(), "banner-warning") || !strings.Contains(rec.Body.String(), "Market data sync in progress") {
			t.Fatalf("%s HTMX body = %q", method, rec.Body.String())
		}
	}

	req = httptest.NewRequest(http.MethodGet, "/_test/mutate", nil)
	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET while locked status = %d, want 200", rec.Code)
	}

	for _, path := range []string{"/etl/trigger", "/etl/quotes/refresh"} {
		req = httptest.NewRequest(http.MethodPost, path, nil)
		rec = httptest.NewRecorder()
		guard.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s while locked status = %d, want 200 (exempt)", path, rec.Code)
		}
	}
}

func TestEtlWriteGuardPolishBanner(t *testing.T) {
	t.Parallel()
	translator := mustTranslator(t)
	templates, err := NewTemplates(translator, "test")
	if err != nil {
		t.Fatalf("NewTemplates: %v", err)
	}
	guard := EtlWriteGuardMiddleware(okHandler(), WriteGuardOptions{
		DBPath:     "/tmp/pingfin-test.db",
		LockHeld:   func(string) bool { return true },
		Translator: translator,
		Templates:  templates,
		UILanguage: func(context.Context) string { return "pl" },
	})
	req := httptest.NewRequest(http.MethodPost, "/_test/mutate", nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	guard.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "banner-warning") {
		t.Fatalf("body missing banner-warning: %q", body)
	}

	want := translator.Translate("pl", "write_guard.title")
	if !strings.Contains(body, want) {
		t.Fatalf("body missing PL title %q: %q", want, body)
	}
}
