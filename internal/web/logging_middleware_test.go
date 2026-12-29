package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pingfin/internal/logging"
)

func parseJSONLogLines(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		records = append(records, rec)
	}
	return records
}

func TestLoggingMiddlewareLevelsAndNoSecrets(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger, closer, err := logging.New(logging.Options{
		Level:  "info",
		Format: "json",
		Output: &buf,
	})
	if err != nil {
		t.Fatalf("logging.New: %v", err)
	}
	defer func() { _ = closer() }()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /static/app.css", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /dashboard", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /boom", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	handler := LoggingMiddleware(mux, logger)

	for _, tc := range []struct {
		target string
		htmx   bool
		want   int
	}{
		{"/health", false, http.StatusOK},
		{"/static/app.css", false, http.StatusOK},
		{"/dashboard?token=super-secret-query", true, http.StatusOK},
		{"/boom", false, http.StatusInternalServerError},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		req.Header.Set("Cookie", "session=top-secret-cookie")
		req.Header.Set("Authorization", "Bearer top-secret-bearer")
		if tc.htmx {
			req.Header.Set("HX-Request", "true")
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.target, rr.Code, tc.want)
		}
	}

	raw := buf.String()
	for _, secret := range []string{"super-secret-query", "top-secret-cookie", "top-secret-bearer"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("secret %q leaked into HTTP log: %s", secret, raw)
		}
	}

	records := parseJSONLogLines(t, raw)
	if len(records) != 2 {
		t.Fatalf("expected 2 records at info level (health/static downgraded to debug), got %d: %s", len(records), raw)
	}
	if records[0]["path"] != "/dashboard" || records[0]["level"] != "INFO" || records[0]["htmx"] != true {
		t.Fatalf("unexpected dashboard record: %+v", records[0])
	}
	if records[1]["path"] != "/boom" || records[1]["level"] != "ERROR" || records[1]["status"] != float64(500) {
		t.Fatalf("unexpected boom record: %+v", records[1])
	}
}

func TestLoggingMiddlewareDebugLogsHealthAndStatic(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger, closer, err := logging.New(logging.Options{
		Level:  "debug",
		Format: "json",
		Output: &buf,
	})
	if err != nil {
		t.Fatalf("logging.New: %v", err)
	}
	defer func() { _ = closer() }()

	handler := LoggingMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), logger)

	for _, path := range []string{"/health", "/static/css/app.css"} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	}

	records := parseJSONLogLines(t, buf.String())
	if len(records) != 2 {
		t.Fatalf("expected 2 debug records, got %d: %s", len(records), buf.String())
	}
	for _, rec := range records {
		if rec["level"] != "DEBUG" {
			t.Fatalf("expected DEBUG level for %v, got %v", rec["path"], rec["level"])
		}
	}
}

func TestLoggingMiddlewareRecoversPanic(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger, closer, err := logging.New(logging.Options{
		Level:  "info",
		Format: "json",
		Output: &buf,
	})
	if err != nil {
		t.Fatalf("logging.New: %v", err)
	}
	defer func() { _ = closer() }()

	handler := LoggingMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("unexpected nil pointer")
	}), logger)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/transactions", nil))

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rr.Code)
	}
	records := parseJSONLogLines(t, buf.String())
	if len(records) != 1 {
		t.Fatalf("expected 1 panic record, got %d: %s", len(records), buf.String())
	}
	rec := records[0]
	if rec["level"] != "ERROR" || rec["msg"] != "http panic recovered" || rec["path"] != "/transactions" || rec["status"] != float64(http.StatusInternalServerError) {
		t.Fatalf("unexpected panic log record: %+v", rec)
	}
	if !strings.Contains(rec["panic"].(string), "unexpected nil pointer") {
		t.Fatalf("panic field missing message: %+v", rec["panic"])
	}
	if stack, ok := rec["stack"].(string); !ok || !strings.Contains(stack, "TestLoggingMiddlewareRecoversPanic") {
		t.Fatalf("stack trace missing expected frame: %v", rec["stack"])
	}
}

func TestLoggingMiddlewareRethrowsErrAbortHandler(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger, closer, err := logging.New(logging.Options{
		Level:  "info",
		Format: "json",
		Output: &buf,
	})
	if err != nil {
		t.Fatalf("logging.New: %v", err)
	}
	defer func() { _ = closer() }()

	handler := LoggingMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}), logger)

	defer func() {
		rec := recover()
		if rec != http.ErrAbortHandler {
			t.Fatalf("expected http.ErrAbortHandler panic, got %v", rec)
		}
		if buf.Len() != 0 {
			t.Fatalf("expected no error log on ErrAbortHandler, got: %s", buf.String())
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/abort", nil))
}
