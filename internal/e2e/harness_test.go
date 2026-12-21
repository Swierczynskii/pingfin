// Package e2e exercises PingFin end to end: a real HTTP server (loopback
// listener, full middleware stack, every registered route) on top of a
// real SQLite WAL database seeded with the deterministic synthetic
// dataset from internal/testdb. External services (NBP, GUS, Stooq) are
// served by local httptest stubs, so the suite is network-free and
// reproducible.
//
// These tests deliberately assert user-visible behavior (rendered pages,
// JSON payloads, persisted rows, downloaded files) instead of internal
// implementation details, which is what makes them worth their runtime.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"pingfin/internal/config"
	"pingfin/internal/db"
	"pingfin/internal/etl"
	"pingfin/internal/testdb"
	"pingfin/internal/web"
)

// asOf is the deterministic valuation date matching the seeded dataset.
const asOf = testdb.AsOf

type etlCall struct {
	DBPath string
	Job    string
	Source string
}

type env struct {
	t      *testing.T
	srv    *web.Server
	mgr    *db.DBManager
	dbPath string
	base   string
	client *http.Client

	mu      sync.Mutex
	etlRuns []etlCall
	// etlRunner overrides the default fake runner (which only records
	// calls). Tests can install one that also writes etl_runs rows.
	etlRunner      web.EtlRunner
	quoteRefresher web.LiveQuoteRefresher
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	dbPath, err := testdb.CreateIn(ctx, dir)
	if err != nil {
		t.Fatalf("seed database: %v", err)
	}
	return newEnvForPath(t, dbPath)
}

func newEnvWithClock(t *testing.T, clock func() time.Time) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	dbPath, err := testdb.CreateIn(ctx, dir)
	if err != nil {
		t.Fatalf("seed database: %v", err)
	}
	return newEnvForPathWithClock(t, dbPath, clock)
}

func newEnvForPath(t *testing.T, dbPath string) *env {
	t.Helper()
	return newEnvForPathWithClock(t, dbPath, nil)
}

func newEnvForPathWithClock(t *testing.T, dbPath string, clock func() time.Time) *env {
	t.Helper()
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("open seeded database: %v", err)
	}

	e := &env{t: t, mgr: mgr, dbPath: dbPath}
	opts := web.Options{
		AppVersion:        "e2e",
		DBManager:         mgr,
		YFinanceAvailable: func() bool { return false },
		EtlRunner: func(path, jobType, source string) (int, error) {
			e.mu.Lock()
			e.etlRuns = append(e.etlRuns, etlCall{DBPath: path, Job: jobType, Source: source})
			runner := e.etlRunner
			e.mu.Unlock()
			if runner != nil {
				return runner(path, jobType, source)
			}
			return 4242, nil
		},
		LiveQuoteRefresher: func(ctx context.Context, mgr *db.DBManager) (etl.LiveQuotesSyncSummary, error) {
			e.mu.Lock()
			refresher := e.quoteRefresher
			e.mu.Unlock()
			if refresher != nil {
				return refresher(ctx, mgr)
			}
			return etl.SyncLiveQuotes(ctx, mgr, etl.LiveQuotesSyncOptions{
				MarketHoursOnly:    false,
				MinRequestInterval: etl.DefaultLiveQuoteRequestInterval,
			})
		},
		RegisterRoutes: func(s *web.Server) {
			web.RegisterInvestmentsRoutes(s, mgr)
			web.RegisterBondsRoutes(s, mgr)
			web.RegisterSettingsOpsRoutes(s, mgr)
			web.RegisterDashboardRoutes(s, mgr)
			web.RegisterCRUDRoutes(s, mgr)
		},
	}
	if clock != nil {
		opts.Now = clock
	}
	srv, err := web.NewServer(config.Config{Bind: config.LoopbackHost, Port: 0, DBPath: dbPath}, opts)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	e.srv = srv

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if strings.HasSuffix(srv.Addr(), ":0") {
			if time.Now().After(deadline) {
				t.Fatal("server did not bind an ephemeral port")
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	e.base = "http://" + srv.Addr()
	e.client = &http.Client{Timeout: 15 * time.Second}
	for {
		resp, err := e.client.Get(e.base + "/health")
		if err == nil {
			status := resp.StatusCode
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if status == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			select {
			case err := <-serveErr:
				t.Fatalf("server exited while starting: %v", err)
			default:
			}
			t.Fatalf("server did not become healthy: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		_ = mgr.Close()
	})
	return e
}

// response is a fully buffered HTTP response.
type response struct {
	status int
	header http.Header
	body   []byte
}

func (r *response) text() string { return string(r.body) }

func (r *response) json(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.body, dst); err != nil {
		t.Fatalf("decode JSON response (%d): %v\nbody: %.400s", r.status, err, r.body)
	}
}

// sameOriginHeaders mimics a browser issuing a same-origin request, which
// the CSRF middleware requires for mutating methods.
func (e *env) sameOriginHeaders() map[string]string {
	return map[string]string{
		"Origin":         e.base,
		"Sec-Fetch-Site": "same-origin",
	}
}

func (e *env) do(method, path string, headers map[string]string, body io.Reader) *response {
	e.t.Helper()
	req, err := http.NewRequest(method, e.base+path, body)
	if err != nil {
		e.t.Fatalf("new request %s %s: %v", method, path, err)
	}
	if headers == nil {
		headers = e.sameOriginHeaders()
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read %s %s: %v", method, path, err)
	}
	return &response{status: resp.StatusCode, header: resp.Header, body: payload}
}

func (e *env) get(path string) *response {
	e.t.Helper()
	return e.do(http.MethodGet, path, nil, nil)
}

func (e *env) postForm(path string, form url.Values) *response {
	e.t.Helper()
	return e.postFormWithHeaders(path, form, nil)
}

func (e *env) postFormWithHeaders(path string, form url.Values, extra map[string]string) *response {
	e.t.Helper()
	headers := e.sameOriginHeaders()
	headers["Content-Type"] = "application/x-www-form-urlencoded"
	for k, v := range extra {
		headers[k] = v
	}
	return e.do(http.MethodPost, path, headers, strings.NewReader(form.Encode()))
}

func (e *env) putForm(path string, form url.Values) *response {
	e.t.Helper()
	headers := e.sameOriginHeaders()
	headers["Content-Type"] = "application/x-www-form-urlencoded"
	return e.do(http.MethodPut, path, headers, urlValuesReader(form))
}

func (e *env) mustPutForm(path string, form url.Values) *response {
	e.t.Helper()
	return e.mustStatus(e.putForm(path, form), http.StatusOK)
}

// urlValuesReader re-reads encoded form values so retries in a test get a
// fresh body.
func urlValuesReader(form url.Values) io.Reader {
	if form == nil {
		return strings.NewReader("")
	}
	return strings.NewReader(form.Encode())
}

// postMultipart uploads one file field plus optional form values.
func (e *env) postMultipart(path, field, filename string, content []byte, values map[string]string) *response {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, filename)
	if err != nil {
		e.t.Fatalf("multipart file: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		e.t.Fatalf("multipart write: %v", err)
	}
	for k, v := range values {
		if err := mw.WriteField(k, v); err != nil {
			e.t.Fatalf("multipart field %s: %v", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		e.t.Fatalf("multipart close: %v", err)
	}
	headers := e.sameOriginHeaders()
	headers["Content-Type"] = mw.FormDataContentType()
	return e.do(http.MethodPost, path, headers, &buf)
}

func (e *env) mustStatus(resp *response, want int) *response {
	e.t.Helper()
	if resp.status != want {
		e.t.Fatalf("status = %d, want %d\nbody: %.1200s", resp.status, want, resp.body)
	}
	return resp
}

func (e *env) mustGet(path string) *response {
	e.t.Helper()
	return e.mustStatus(e.get(path), http.StatusOK)
}

func (e *env) assertContains(resp *response, want string) {
	e.t.Helper()
	if !strings.Contains(resp.text(), want) {
		e.t.Fatalf("response (%d) does not contain %q\nbody: %.2000s", resp.status, want, resp.body)
	}
}

func (e *env) assertNotContains(resp *response, unwanted string) {
	e.t.Helper()
	if strings.Contains(resp.text(), unwanted) {
		e.t.Fatalf("response (%d) unexpectedly contains %q", resp.status, unwanted)
	}
}

func (e *env) scalar(query string, args ...any) int64 {
	e.t.Helper()
	var n int64
	if err := e.mgr.DB().QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatalf("query %q: %v", query, err)
	}
	return n
}

// --- dashboard history ------------------------------------------------------

type historyPoint struct {
	Time        string  `json:"time"`
	Total       float64 `json:"total"`
	CostBasis   float64 `json:"cost_basis"`
	Cash        float64 `json:"cash"`
	Investments float64 `json:"investments"`
	Bonds       float64 `json:"bonds"`
}

type historyPayload struct {
	Currency   string           `json:"currency"`
	AsOf       string           `json:"as_of"`
	CPIMonthly map[string]int64 `json:"cpi_monthly"`
	Series     []historyPoint   `json:"series"`
}

func (e *env) history(currency, date string) historyPayload {
	e.t.Helper()
	resp := e.mustGet("/dashboard/history.json?currency=" + currency + "&as_of=" + date)
	var payload historyPayload
	resp.json(e.t, &payload)
	return payload
}

// lastPoint returns the final history point (the as-of snapshot).
func (p historyPayload) lastPoint(t *testing.T) historyPoint {
	t.Helper()
	if len(p.Series) == 0 {
		t.Fatal("history series is empty")
	}
	return p.Series[len(p.Series)-1]
}

// --- ETL helpers ------------------------------------------------------------

func (e *env) etlCalls() []etlCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]etlCall(nil), e.etlRuns...)
}

func (e *env) setEtlRunner(r web.EtlRunner) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.etlRunner = r
}

func (e *env) setQuoteRefresher(r web.LiveQuoteRefresher) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.quoteRefresher = r
}

// acquireEtlLock takes the real ETL flock for this database, exactly like
// a running `pingfin etl` subprocess would, and releases it on cleanup.
func (e *env) acquireEtlLock() *etl.EtlLock {
	e.t.Helper()
	lock := etl.NewEtlLock(e.dbPath)
	if err := lock.Acquire(); err != nil {
		e.t.Fatalf("acquire ETL lock: %v", err)
	}
	e.t.Cleanup(lock.Release)
	if !etl.IsEtlLockHeld(e.dbPath) {
		e.t.Fatal("ETL lock not reported as held after Acquire")
	}
	return lock
}

func (e *env) mustPostForm(path string, form url.Values) *response {
	e.t.Helper()
	return e.mustStatus(e.postForm(path, form), http.StatusOK)
}

func (e *env) mustPostMultipart(path, field, filename string, content []byte, values map[string]string) *response {
	e.t.Helper()
	return e.mustStatus(e.postMultipart(path, field, filename, content, values), http.StatusOK)
}

// urlValues is a compact url.Values constructor for single-field forms.
func urlValues(key, value string) url.Values { return url.Values{key: {value}} }
