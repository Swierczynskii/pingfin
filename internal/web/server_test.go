package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pingfin/internal/config"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/etl"
)

type fakeRunner struct {
	calls []struct{ dbPath, jobType, source string }
	err   error
}

func (f *fakeRunner) run(dbPath string, jobType string, source string) (int, error) {
	f.calls = append(f.calls, struct{ dbPath, jobType, source string }{dbPath, jobType, source})
	if f.err != nil {
		return 0, f.err
	}
	return 4242, nil
}

func testConfig(dbPath string) config.Config {
	return config.Config{Bind: config.LoopbackHost, Port: 0, DBPath: dbPath}
}

func newTestServer(t *testing.T, opts Options) *Server {
	t.Helper()
	if opts.AppVersion == "" {
		opts.AppVersion = "test-version"
	}
	srv, err := NewServer(testConfig(filepath.Join(t.TempDir(), "pingfin.db")), opts)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv
}

func doRequest(handler http.Handler, method string, target string, headers map[string]string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, body)
	req.Host = "127.0.0.1:3000"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

var sameOriginHeaders = map[string]string{
	"Sec-Fetch-Site": "same-origin",
	"Origin":         "http://127.0.0.1:3000",
}

func TestLoopbackBindRejection(t *testing.T) {
	t.Parallel()
	for _, bind := range []string{"0.0.0.0", "::", "localhost", "192.168.1.10", ""} {
		cfg := config.Config{Bind: bind, Port: 3000, DBPath: "pingfin.db"}
		if _, err := NewServer(cfg, Options{}); err == nil {
			t.Errorf("bind %q: expected NewServer error", bind)
		}
	}
}

func TestHealthAndStatic(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, Options{})
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/health", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/health status = %d, want 200", rec.Code)
	}
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload["status"] != "ok" {
		t.Fatalf("/health body = %q err=%v", rec.Body.String(), err)
	}

	for _, path := range []string{"/static/css/app.css", "/static/css/tokens.css", "/static/vendor/htmx.min.js", "/static/vendor/lightweight-charts.standalone.production.js", "/static/fonts/ibm-plex-sans-latin-400-normal.woff2"} {
		rec := doRequest(handler, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("%s status = %d, want 200", path, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("%s empty body", path)
		}
	}

	rec = doRequest(handler, http.MethodGet, "/static/css/does-not-exist.css", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing static status = %d, want 404", rec.Code)
	}
}

func TestStaticCacheHeaders(t *testing.T) {
	t.Parallel()

	// Release build: versioned assets and fonts are immutable.
	srv := newTestServer(t, Options{AppVersion: "1.0.0"})
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/static/css/tokens.css?v=1.0.0", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("versioned tokens.css status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("versioned Cache-Control = %q, want immutable", cc)
	}
	if etag := rec.Header().Get("ETag"); etag != `W/"1.0.0"` {
		t.Errorf("versioned ETag = %q, want %q", etag, `W/"1.0.0"`)
	}
	if !strings.Contains(rec.Body.String(), "color-scheme: light;") {
		t.Errorf("tokens.css missing color-scheme: light")
	}

	rec = doRequest(handler, http.MethodGet, "/static/fonts/ibm-plex-sans-latin-400-normal.woff2", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("font status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("font Cache-Control = %q, want immutable", cc)
	}

	// Unversioned assets: one-day cache + ETag, 304 on If-None-Match.
	rec = doRequest(handler, http.MethodGet, "/static/vendor/htmx.min.js", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("unversioned status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Errorf("unversioned Cache-Control = %q, want %q", cc, "public, max-age=86400")
	}
	etag := rec.Header().Get("ETag")
	if etag != `W/"1.0.0"` {
		t.Fatalf("unversioned ETag = %q, want %q", etag, `W/"1.0.0"`)
	}
	rec = doRequest(handler, http.MethodGet, "/static/vendor/htmx.min.js", map[string]string{"If-None-Match": etag}, nil)
	if rec.Code != http.StatusNotModified {
		t.Errorf("If-None-Match status = %d, want 304", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("304 body = %q, want empty", rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Errorf("304 Cache-Control = %q, want %q", cc, "public, max-age=86400")
	}

	// Dev build: versioned assets must not be stuck in cache.
	devSrv := newTestServer(t, Options{AppVersion: "dev"})
	devHandler := devSrv.Handler()
	for _, path := range []string{"/static/css/tokens.css?v=dev", "/static/fonts/ibm-plex-sans-latin-400-normal.woff2"} {
		rec = doRequest(devHandler, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("dev %s status = %d, want 200", path, rec.Code)
		}
		cc := rec.Header().Get("Cache-Control")
		if cc == "public, max-age=31536000, immutable" || strings.Contains(cc, "immutable") || strings.Contains(cc, "max-age=31536000") {
			t.Errorf("dev %s Cache-Control = %q, want short/no-cache", path, cc)
		}
		if cc != "no-cache" {
			t.Errorf("dev %s Cache-Control = %q, want %q", path, cc, "no-cache")
		}
		if etag := rec.Header().Get("ETag"); etag != `W/"dev"` {
			t.Errorf("dev %s ETag = %q, want %q", path, etag, `W/"dev"`)
		}
	}
}

func TestBaseHTMLCriticalLightBackground(t *testing.T) {
	t.Parallel()
	ts := testTemplates(t)
	rec := httptest.NewRecorder()
	req := langRequest("en")
	if err := ts.RenderPageOrPartial(rec, req, "testpage", "content", map[string]any{"Ccy": "PLN"}, http.StatusOK); err != nil {
		t.Fatalf("render: %v", err)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<meta name="color-scheme" content="light">`,
		`<style>html{background-color:#f7f4ee;color:#1f201d;color-scheme:light}</style>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q\n---\n%s", want, body)
		}
	}
	styleIdx := strings.Index(body, `<style>html{background-color:#f7f4ee`)
	linkIdx := strings.Index(body, `<link rel="stylesheet"`)
	if styleIdx < 0 || linkIdx < 0 || styleIdx > linkIdx {
		t.Errorf("inline critical style (idx %d) must precede stylesheet links (idx %d)", styleIdx, linkIdx)
	}
	metaIdx := strings.Index(body, `<meta name="color-scheme" content="light">`)
	viewportIdx := strings.Index(body, `<meta name="viewport"`)
	if metaIdx < 0 || viewportIdx < 0 || metaIdx < viewportIdx {
		t.Errorf("color-scheme meta (idx %d) must follow viewport meta (idx %d)", metaIdx, viewportIdx)
	}
}

func TestServerEtlStatusIdleRunningDone(t *testing.T) {
	t.Parallel()
	activeRun := &sqlcdb.EtlRun{
		JobType:       etl.JobAll,
		Status:        etl.RunRunning,
		TriggerSource: etl.TriggerUI,
		CurrentSource: sql.NullString{String: "NBP", Valid: true},
		RowsWritten:   17,
	}
	latestDone := &sqlcdb.EtlRun{
		JobType:     etl.JobAll,
		Status:      etl.RunSucceeded,
		FinishedAt:  sql.NullString{String: "2026-01-01T00:00:00Z", Valid: true},
		RowsWritten: 25,
	}
	status := etl.Status{}
	srv := newTestServer(t, Options{
		StatusFunc: func(context.Context, string) (etl.Status, error) { return status, nil },
	})
	handler := srv.Handler()

	// Idle.
	rec := doRequest(handler, http.MethodGet, "/etl/status", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="etl-status"></div>`) {
		t.Fatalf("idle status = %d body %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `hx-trigger="every 2s"`) {
		t.Fatalf("idle body must not poll: %q", rec.Body.String())
	}

	// Running.
	status = etl.Status{IsRunning: true, ActiveRun: activeRun, LatestRun: activeRun}
	rec = doRequest(handler, http.MethodGet, "/etl/status", nil, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("running status = %d", rec.Code)
	}
	for _, want := range []string{`hx-get="/etl/status"`, `hx-trigger="every 2s"`, `hx-swap="outerHTML"`, "ALL", "NBP", "17", "etl-spinner", "Market data sync running"} {
		if !strings.Contains(body, want) {
			t.Errorf("running body missing %q: %q", want, body)
		}
	}

	// Done.
	status = etl.Status{LatestRun: latestDone}
	rec = doRequest(handler, http.MethodGet, "/etl/status", nil, nil)
	body = rec.Body.String()
	if !strings.Contains(body, "banner-success") || !strings.Contains(body, "25") {
		t.Fatalf("done body = %q", body)
	}
	if strings.Contains(body, `hx-trigger="every 2s"`) {
		t.Fatalf("done body must not poll")
	}
}

func TestServerEtlTrigger202And409(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{}
	status := etl.Status{}
	srv := newTestServer(t, Options{
		EtlRunner:  runner.run,
		StatusFunc: func(context.Context, string) (etl.Status, error) { return status, nil },
	})
	handler := srv.Handler()

	// Query job_type=NBP -> 202, runner called once with (db, NBP, UI).
	headers := map[string]string{"HX-Request": "true"}
	for k, v := range sameOriginHeaders {
		headers[k] = v
	}
	rec := doRequest(handler, http.MethodPost, "/etl/trigger?job_type=NBP", headers, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("trigger NBP status = %d body %q", rec.Code, rec.Body.String())
	}
	if len(runner.calls) != 1 || runner.calls[0].jobType != "NBP" || runner.calls[0].source != "UI" || runner.calls[0].dbPath != srv.Config().DBPath {
		t.Fatalf("runner calls = %+v", runner.calls)
	}
	for _, want := range []string{`hx-get="/etl/status"`, `hx-trigger="every 2s"`, "NBP", "Starting"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("202 body missing %q: %q", want, rec.Body.String())
		}
	}

	// Form body job_type=CPI -> 202.
	formHeaders := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for k, v := range sameOriginHeaders {
		formHeaders[k] = v
	}
	rec = doRequest(handler, http.MethodPost, "/etl/trigger", formHeaders, strings.NewReader("job_type=CPI"))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("trigger CPI(form) status = %d body %q", rec.Code, rec.Body.String())
	}
	if len(runner.calls) != 2 || runner.calls[1].jobType != "CPI" {
		t.Fatalf("runner calls = %+v", runner.calls)
	}

	// Default (no job_type) -> ALL.
	rec = doRequest(handler, http.MethodPost, "/etl/trigger", sameOriginHeaders, nil)
	if rec.Code != http.StatusAccepted || runner.calls[2].jobType != "ALL" {
		t.Fatalf("trigger ALL status = %d calls = %+v", rec.Code, runner.calls)
	}

	// Invalid job_type -> 400, no new call.
	rec = doRequest(handler, http.MethodPost, "/etl/trigger?job_type=BOGUS", sameOriginHeaders, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trigger BOGUS status = %d, want 400", rec.Code)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("runner calls after BOGUS = %+v", runner.calls)
	}

	// Already running -> 409 + HTMX headers, runner not called again.
	status = etl.Status{IsRunning: true, ActiveRun: &sqlcdb.EtlRun{
		JobType:       etl.JobAll,
		Status:        etl.RunRunning,
		CurrentSource: sql.NullString{String: "PRICES", Valid: true},
		RowsWritten:   5,
	}}
	rec = doRequest(handler, http.MethodPost, "/etl/trigger", headers, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("trigger conflict status = %d body %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("HX-Retarget") != "#status-banner" || rec.Header().Get("HX-Reswap") != "innerHTML" {
		t.Fatalf("conflict headers = %v", rec.Header())
	}
	if len(runner.calls) != 3 {
		t.Fatalf("runner calls after conflict = %+v", runner.calls)
	}
	body := rec.Body.String()
	for _, want := range []string{`hx-get="/etl/status"`, `hx-trigger="every 2s"`, "already in progress", "PRICES"} {
		if !strings.Contains(body, want) {
			t.Errorf("409 body missing %q: %q", want, body)
		}
	}
}

func TestMiddlewareOrderInServer(t *testing.T) {
	t.Parallel()
	locked := true
	srv := newTestServer(t, Options{
		LockHeld:   func(string) bool { return locked },
		StatusFunc: func(context.Context, string) (etl.Status, error) { return etl.Status{}, nil },
	})
	srv.HandleFunc("POST /_test/mutate", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mutated"))
	})
	handler := srv.Handler()

	// Cross-origin while locked: SameOrigin (outermost) wins -> 403.
	rec := doRequest(handler, http.MethodPost, "/_test/mutate", map[string]string{"Origin": "https://evil.example"}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin locked status = %d, want 403", rec.Code)
	}

	// Same-origin while locked: write guard -> 409 JSON.
	rec = doRequest(handler, http.MethodPost, "/_test/mutate", sameOriginHeaders, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("same-origin locked status = %d, want 409", rec.Code)
	}

	// Reads pass while locked.
	rec = doRequest(handler, http.MethodGet, "/health", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("health while locked status = %d, want 200", rec.Code)
	}

	// Unlocked same-origin mutation passes.
	locked = false
	rec = doRequest(handler, http.MethodPost, "/_test/mutate", sameOriginHeaders, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("unlocked mutate status = %d, want 200", rec.Code)
	}
}

func TestUiLanguageFromRealDB(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	if _, err := db.SaveUILanguage(context.Background(), mgr, "pl"); err != nil {
		t.Fatalf("SaveUILanguage: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("close mgr: %v", err)
	}

	runner := &fakeRunner{}
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		EtlRunner:  runner.run,
		// Default UILanguage/StatusFunc (real DB reads) exercised here.
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := srv.Handler()

	// Idle status with real DB: empty etl-status div.
	rec := doRequest(handler, http.MethodGet, "/etl/status", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="etl-status"></div>`) {
		t.Fatalf("real-db idle status = %d body %q", rec.Code, rec.Body.String())
	}

	// Trigger renders the running banner in Polish (ui_language=pl).
	headers := map[string]string{"HX-Request": "true"}
	for k, v := range sameOriginHeaders {
		headers[k] = v
	}
	rec = doRequest(handler, http.MethodPost, "/etl/trigger?job_type=NBP", headers, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("PL trigger status = %d body %q", rec.Code, rec.Body.String())
	}
	wantPL := srv.Translator().Translate("pl", "etl.running")
	if !strings.Contains(rec.Body.String(), wantPL) {
		t.Fatalf("PL trigger body missing %q: %q", wantPL, rec.Body.String())
	}
	if len(runner.calls) != 1 || runner.calls[0].jobType != "NBP" {
		t.Fatalf("runner calls = %+v", runner.calls)
	}
}

func TestServerStartsOnLoopbackEphemeralPort(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, Options{})
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	deadline := time.Now().Add(5 * time.Second)
	var healthErr error
	for time.Now().Before(deadline) {
		select {
		case err := <-errCh:
			t.Fatalf("ListenAndServe exited early: %v", err)
		default:
		}
		addr := srv.Addr()
		if strings.HasSuffix(addr, ":0") {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		resp, err := http.Get("http://" + addr + "/health")
		if err != nil {
			healthErr = err
			time.Sleep(20 * time.Millisecond)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK && strings.Contains(string(body), `"ok"`) {
			if !strings.HasPrefix(addr, "127.0.0.1:") {
				t.Fatalf("bound addr = %q, want 127.0.0.1:*", addr)
			}
			if err := srv.Shutdown(context.Background()); err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
			if err := <-errCh; err != nil {
				t.Fatalf("ListenAndServe after shutdown: %v", err)
			}
			return
		}
		healthErr = nil
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server did not answer /health on 127.0.0.1 (last err=%v addr=%s)", healthErr, srv.Addr())
}

func TestServerHTTPSBehindCaddyProxy(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{}
	srv := newTestServer(t, Options{
		EtlRunner:  runner.run,
		StatusFunc: func(context.Context, string) (etl.Status, error) { return etl.Status{}, nil },
	})
	handler := srv.Handler()

	// HTMX POST over HTTPS behind Caddy succeeds.
	req := httptest.NewRequest(http.MethodPost, "/etl/trigger?job_type=NBP", nil)
	req.Host = "pingfin.home.arpa"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", "https://pingfin.home.arpa")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("HTTPS HTMX POST /etl/trigger = %d, want 202 (body %q)", rec.Code, rec.Body.String())
	}
	if len(runner.calls) != 1 || runner.calls[0].jobType != "NBP" {
		t.Fatalf("runner calls = %+v", runner.calls)
	}

	// Cross-scheme HTTP origin against HTTPS proxy is rejected by CSRF middleware.
	bad := httptest.NewRequest(http.MethodPost, "/etl/trigger?job_type=NBP", nil)
	bad.Host = "pingfin.home.arpa"
	bad.Header.Set("X-Forwarded-Proto", "https")
	bad.Header.Set("Origin", "http://pingfin.home.arpa")
	bad.Header.Set("HX-Request", "true")
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, bad)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("cross-scheme HTTP origin status = %d, want 403", badRec.Code)
	}
}
