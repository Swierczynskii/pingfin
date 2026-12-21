package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db"

	_ "modernc.org/sqlite" // test-only external connection
)

// analyticsSeedServer builds a server over a seeded temp DB (one
// brokerage account, one BUY, one manual price) with dashboard,
// investments, and CRUD routes registered.
type analyticsSeed struct {
	handler http.Handler
	server  *Server
	mgr     *db.DBManager
	path    string
	instID  int64
	acctID  int64
}

func newAnalyticsSeedServer(t *testing.T) *analyticsSeed {
	t.Helper()
	return newAnalyticsSeedServerWithClock(t, nil)
}

func newAnalyticsSeedServerWithClock(t *testing.T, clock func() time.Time) *analyticsSeed {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "analytics.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	dashMust(t, err, "OpenInitialized")
	t.Cleanup(func() { _ = mgr.Close() })
	ctx := context.Background()
	q := mgr.Queries()

	acc, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "Broker", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	dashMust(t, err, "CreateAccount")
	isin := "IE00B4L5Y983"
	inst, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XAMS", Ticker: "IWDA", Name: "iShares", AssetClass: "ETF", Currency: "PLN"})
	dashMust(t, err, "CreateInstrument")
	_, err = db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-01-10",
		Quantity: dashDec(t, "10"), GrossAmount: dashDec(t, "1000.00"), NetAmount: dashDecPtr(t, "1000.00"), Currency: "PLN",
	})
	dashMust(t, err, "CreateTransaction")
	_, err = db.CreateManualPrice(ctx, q, db.ManualPriceInput{InstrumentID: inst.ID, PriceDate: "2026-06-14", Price: dashDec(t, "120.00"), Currency: "PLN"})
	dashMust(t, err, "CreateManualPrice")

	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		Now:        clock,
		RegisterRoutes: func(s *Server) {
			RegisterDashboardRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
			RegisterCRUDRoutes(s, mgr)
		},
	})
	dashMust(t, err, "NewServer")
	return &analyticsSeed{handler: srv.Handler(), server: srv, mgr: mgr, path: dbPath, instID: inst.ID, acctID: acc.ID}
}

func (e *analyticsSeed) get(target string) *httptest.ResponseRecorder {
	return doRequest(e.handler, http.MethodGet, target, nil, nil)
}

func perfLastValue(t *testing.T, rec *httptest.ResponseRecorder) float64 {
	t.Helper()
	assertStatus(t, rec, http.StatusOK, "performance.json")
	var payload struct {
		Series []struct {
			Time  string  `json:"time"`
			Value float64 `json:"value"`
		} `json:"series"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode performance.json: %v (body %s)", err, rec.Body.String())
	}
	if len(payload.Series) == 0 {
		t.Fatal("empty performance series")
	}
	return payload.Series[len(payload.Series)-1].Value
}

// TestAnalyticsCacheInvalidatedByInProcessWrite: a successful CRUD
// POST through the HTTP layer bumps the write generation, so the
// next /investments/performance.json recomputes instead of serving
// the warm entry.
func TestAnalyticsCacheInvalidatedByInProcessWrite(t *testing.T) {
	env := newAnalyticsSeedServer(t)
	const perfURL = "/investments/performance.json?currency=PLN&as_of=2026-06-15"

	before := perfLastValue(t, env.get(perfURL))
	if before != 1200 { // 10 x 120 manual price
		t.Fatalf("seeded perf value = %v, want 1200", before)
	}
	// Warm hit: same value, and the cache now holds a series entry.
	if got := perfLastValue(t, env.get(perfURL)); got != before {
		t.Fatalf("warm perf value = %v, want %v", got, before)
	}
	env.server.analytics.series.mu.Lock()
	seriesLen := len(env.server.analytics.series.order)
	env.server.analytics.series.mu.Unlock()
	if seriesLen == 0 {
		t.Fatal("expected a cached series entry after GET")
	}

	form := url.Values{
		"account_id": {strconv.FormatInt(env.acctID, 10)}, "instrument_id": {strconv.FormatInt(env.instID, 10)},
		"tx_type": {"BUY"}, "trade_date": {"2026-06-15"}, "settlement_date": {""},
		"currency": {"PLN"}, "quantity": {"10"}, "price": {"120.00"},
		"gross_amount": {"1200.00"}, "fee": {"0.00"}, "tax": {"0.00"},
		"net_amount": {""}, "fx_rate": {""}, "notes": {"cache bust buy"},
	}
	rec := doRequest(env.handler, http.MethodPost, "/transactions", bondsCRUDHTMXHeaders, strings.NewReader(form.Encode()))
	assertStatus(t, rec, http.StatusOK, "POST transaction")

	after := perfLastValue(t, env.get(perfURL))
	if after != 2400 { // 20 x 120
		t.Fatalf("perf value after in-process write = %v, want 2400 (stale cache served)", after)
	}
}

// TestAnalyticsCacheInvalidatedByExternalWrite: a write from an
// independent connection (the ETL-subprocess pattern) changes
// PRAGMA data_version, so the next request recomputes.
func TestAnalyticsCacheInvalidatedByExternalWrite(t *testing.T) {
	env := newAnalyticsSeedServer(t)
	const perfURL = "/investments/performance.json?currency=PLN&as_of=2026-06-15"

	before := perfLastValue(t, env.get(perfURL))
	if before != 1200 {
		t.Fatalf("seeded perf value = %v, want 1200", before)
	}

	ext, err := sql.Open("sqlite", "file:"+env.path)
	dashMust(t, err, "open external connection")
	defer func() { _ = ext.Close() }()
	if _, err := ext.ExecContext(context.Background(),
		"UPDATE manual_prices SET price_micros = 200000000 WHERE instrument_id = ?", env.instID); err != nil {
		t.Fatalf("external update: %v", err)
	}
	if err := ext.Close(); err != nil {
		t.Fatalf("close external: %v", err)
	}

	after := perfLastValue(t, env.get(perfURL))
	if after != 2000 { // 10 x 200
		t.Fatalf("perf value after external write = %v, want 2000 (stale cache served)", after)
	}
}

// TestAnalyticsCacheInvalidatedBySwap: DBManager.Swap (the restore
// path) bumps the write generation, so cached dashboard/investments
// payloads from the pre-restore file are not served afterwards.
func TestAnalyticsCacheInvalidatedBySwap(t *testing.T) {
	env := newAnalyticsSeedServer(t)
	const perfURL = "/investments/performance.json?currency=PLN&as_of=2026-06-15"

	before := perfLastValue(t, env.get(perfURL))
	if before != 1200 {
		t.Fatalf("seeded perf value = %v, want 1200", before)
	}

	// Replacement DB: same schema, manual price 500.00 instead of 120.00.
	altPath := filepath.Join(t.TempDir(), "alt.db")
	alt, _, err := db.OpenInitialized(altPath)
	dashMust(t, err, "OpenInitialized alt")
	q := alt.Queries()
	ctx := context.Background()
	acc, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "Broker", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	dashMust(t, err, "alt CreateAccount")
	isin := "IE00B4L5Y983"
	inst, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XAMS", Ticker: "IWDA", Name: "iShares", AssetClass: "ETF", Currency: "PLN"})
	dashMust(t, err, "alt CreateInstrument")
	_, err = db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-01-10",
		Quantity: dashDec(t, "10"), GrossAmount: dashDec(t, "1000.00"), NetAmount: dashDecPtr(t, "1000.00"), Currency: "PLN",
	})
	dashMust(t, err, "alt CreateTransaction")
	_, err = db.CreateManualPrice(ctx, q, db.ManualPriceInput{InstrumentID: inst.ID, PriceDate: "2026-06-14", Price: dashDec(t, "500.00"), Currency: "PLN"})
	dashMust(t, err, "alt CreateManualPrice")
	if _, err := alt.DB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("checkpoint alt: %v", err)
	}
	dashMust(t, alt.Close(), "close alt")

	if err := env.mgr.Swap(func() error {
		for _, suffix := range []string{"-wal", "-shm"} {
			_ = os.Remove(env.path + suffix)
		}
		src, err := os.Open(altPath)
		if err != nil {
			return err
		}
		defer func() { _ = src.Close() }()
		dst, err := os.Create(env.path)
		if err != nil {
			return err
		}
		defer func() { _ = dst.Close() }()
		_, err = io.Copy(dst, src)
		return err
	}); err != nil {
		t.Fatalf("Swap: %v", err)
	}

	after := perfLastValue(t, env.get(perfURL))
	if after != 5000 { // 10 x 500 (restored file, not the cached 1200)
		t.Fatalf("perf value after Swap = %v, want 5000 (stale cache served)", after)
	}

	// Dashboard payload also reflects the restored file (spot check
	// the history JSON is served and parses).
	rec := env.get("/dashboard/history.json?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "history.json after Swap")
}

// TestAnalyticsCacheSharedBetweenDashboardAndInvestments (pin-k6cz):
// a cold GET / populates the default /investments entry so the next
// investments/performance request is a cache hit (same entry), and
// vice versa a cold /investments populates the entry reused by /.
func TestAnalyticsCacheSharedBetweenDashboardAndInvestments(t *testing.T) {
	// / first, then /investments.
	env := newAnalyticsSeedServer(t)
	rec := env.get("/?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "GET /")
	env.server.analytics.reports.mu.Lock()
	nReports := len(env.server.analytics.reports.entries)
	var shared *invCacheEntry
	for _, e := range env.server.analytics.reports.entries {
		shared = e
	}
	env.server.analytics.reports.mu.Unlock()
	if nReports == 0 || shared == nil {
		t.Fatal("GET / did not populate the investments cache entry")
	}
	if got := perfLastValue(t, env.get("/investments/performance.json?currency=PLN&as_of=2026-06-15")); got != 1200 {
		t.Fatalf("perf value after GET / = %v, want 1200", got)
	}
	rec = env.get("/investments?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "GET /investments after /")
	// The overview was served from the dashboard-populated entry:
	// its report pointer is unchanged (no second computation).
	version := analyticsVersion(context.Background(), env.mgr)
	rk, _ := invCacheKeys(version, defaultInvOptions("PLN", time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)), time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC))
	if e, ok := env.server.analytics.reports.get(rk); !ok || e != shared {
		t.Fatalf("investments entry after GET /investments = %v (ok=%v), want dashboard-shared entry", e, ok)
	}

	// /investments first, then / reuses the same report entry.
	env2 := newAnalyticsSeedServer(t)
	if got := perfLastValue(t, env2.get("/investments/performance.json?currency=PLN&as_of=2026-06-15")); got != 1200 {
		t.Fatalf("perf value = %v, want 1200", got)
	}
	version2 := analyticsVersion(context.Background(), env2.mgr)
	rk2, _ := invCacheKeys(version2, defaultInvOptions("PLN", time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)), time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC))
	before, ok := env2.server.analytics.reports.get(rk2)
	if !ok {
		t.Fatal("performance.json did not populate a report entry")
	}
	rec = env2.get("/?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "GET / after /investments")
	if after, ok := env2.server.analytics.reports.get(rk2); !ok || after.report != before.report {
		t.Fatalf("dashboard did not reuse investments report (ok=%v)", ok)
	}
	env2.server.analytics.dash.mu.Lock()
	nDash := len(env2.server.analytics.dash.entries)
	env2.server.analytics.dash.mu.Unlock()
	if nDash == 0 {
		t.Fatal("GET / after /investments did not populate dashboard cache")
	}
}

// TestAnalyticsCacheBounded: inserting more distinct keys than the
// bound evicts oldest entries (FIFO) rather than growing unbounded.
func TestAnalyticsCacheBounded(t *testing.T) {
	c := newAnalyticsCache()
	for i := 0; i < analyticsCacheMaxEntries+5; i++ {
		c.series.put(fmt.Sprintf("k%d", i), nil)
	}
	c.series.mu.Lock()
	defer c.series.mu.Unlock()
	if len(c.series.entries) != analyticsCacheMaxEntries {
		t.Fatalf("series cache size = %d, want bound %d", len(c.series.entries), analyticsCacheMaxEntries)
	}
	if _, ok := c.series.entries["k0"]; ok {
		t.Fatal("oldest entry k0 should have been evicted")
	}
	if _, ok := c.series.entries[fmt.Sprintf("k%d", analyticsCacheMaxEntries+4)]; !ok {
		t.Fatal("newest entry should be present")
	}
}

// TestAnalyticsCacheBondPortfolioSeries verifies /bonds/portfolio-series.json
// caches its encoded JSON payload per DB version and invalidates on write.
func TestAnalyticsCacheBondPortfolioSeries(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bonds-cache.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test",
		DBManager:  mgr,
		RegisterRoutes: func(s *Server) {
			RegisterBondsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := srv.Handler()

	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/bonds/portfolio-series.json?as_of=2026-06-15", nil))
	assertStatus(t, rec1, http.StatusOK, "first bond series")

	srv.analytics.bondSeries.mu.Lock()
	n1 := len(srv.analytics.bondSeries.entries)
	srv.analytics.bondSeries.mu.Unlock()
	if n1 != 1 {
		t.Fatalf("bondSeries cache size after first GET = %d, want 1", n1)
	}

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/bonds/portfolio-series.json?as_of=2026-06-15", nil))
	assertStatus(t, rec2, http.StatusOK, "second bond series")
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("cached body mismatch:\nfirst:  %s\nsecond: %s", rec1.Body.String(), rec2.Body.String())
	}

	// Simulate write invalidation via NotifyWrite.
	mgr.NotifyWrite()
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/bonds/portfolio-series.json?as_of=2026-06-15", nil))
	assertStatus(t, rec3, http.StatusOK, "bond series after write")
	srv.analytics.bondSeries.mu.Lock()
	n2 := len(srv.analytics.bondSeries.entries)
	srv.analytics.bondSeries.mu.Unlock()
	if n2 != 2 {
		t.Fatalf("bondSeries cache size after write = %d, want 2 (new version entry)", n2)
	}
}

// --- golden fixture benchmarks (copy to temp; never mutate original) ---

func benchGoldenServer(b *testing.B) http.Handler {
	b.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "fixture.db"))
	if err != nil {
		b.Fatalf("read golden fixture: %v", err)
	}
	dbPath := filepath.Join(b.TempDir(), "fixture.db")
	if err := os.WriteFile(dbPath, src, 0o600); err != nil {
		b.Fatalf("copy golden fixture: %v", err)
	}
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		b.Fatalf("OpenInitialized golden copy: %v", err)
	}
	b.Cleanup(func() { _ = mgr.Close() })
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "bench",
		DBManager:  mgr,
		RegisterRoutes: func(s *Server) {
			RegisterDashboardRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		b.Fatalf("NewServer: %v", err)
	}
	return srv.Handler()
}

func benchGET(handler http.Handler, target string) {
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
}

// Cold-cache (single iteration), dashboard page + history payload.
func BenchmarkGoldenDashboardCold(b *testing.B) {
	handler := benchGoldenServer(b)
	b.ResetTimer()
	for range b.N {
		benchGET(handler, "/?currency=PLN&as_of=2025-12-31")
		benchGET(handler, "/dashboard/history.json?currency=PLN&as_of=2025-12-31")
	}
}

// Warm-cache (analytics cache hit after first iteration).
func BenchmarkGoldenDashboardWarm(b *testing.B) {
	handler := benchGoldenServer(b)
	benchGET(handler, "/?currency=PLN&as_of=2025-12-31") // warm the cache
	b.ResetTimer()
	for range b.N {
		benchGET(handler, "/?currency=PLN&as_of=2025-12-31")
		benchGET(handler, "/dashboard/history.json?currency=PLN&as_of=2025-12-31")
	}
}

func BenchmarkGoldenInvestmentsCold(b *testing.B) {
	handler := benchGoldenServer(b)
	b.ResetTimer()
	for range b.N {
		benchGET(handler, "/investments?currency=PLN&as_of=2025-12-31")
		benchGET(handler, "/investments/performance.json?currency=PLN&as_of=2025-12-31")
	}
}

func BenchmarkGoldenInvestmentsWarm(b *testing.B) {
	handler := benchGoldenServer(b)
	benchGET(handler, "/investments?currency=PLN&as_of=2025-12-31")
	b.ResetTimer()
	for range b.N {
		benchGET(handler, "/investments?currency=PLN&as_of=2025-12-31")
		benchGET(handler, "/investments/performance.json?currency=PLN&as_of=2025-12-31")
	}
}
