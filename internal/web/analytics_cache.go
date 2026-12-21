// In-memory analytics cache for the two expensive page payloads:
// GET / + GET /dashboard/history.json share one computation
// (NetWorthSnapshot + history + CPI map), and GET /investments +
// GET /investments/performance.json share one computation
// (PortfolioReport + performance series). The two computations
// also share each other's default-unfiltered result (pin-k6cz):
// a cold GET / populates the default /investments entry and a
// cold GET /investments (default filters) is reused by GET /.
//
// Entries are keyed by a version token derived from the DBManager:
//   - manager identity (pointer),
//   - WriteGeneration (bumped by successful mutating HTTP requests
//     through bumpGenerationOnWrite, by settings saves, and by Swap),
//   - PRAGMA data_version (changes on writes from other connections,
//     e.g. the ETL subprocess).
//
// Any write therefore changes the key and stale entries simply miss.
// The cache is bounded (16 entries per map, FIFO eviction) and is
// bypassed entirely when no manager is configured or a pragma fails.
// Note: writes made directly through DBManager.Queries() outside the
// HTTP layer do not bump the generation (same-connection writes do
// not move data_version) — such callers must invoke NotifyWrite.
package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/portfolio"
)

const analyticsCacheMaxEntries = 16

type dashCacheEntry struct {
	snap      *portfolio.NetWorthSnapshot
	hist      []portfolio.NetWorthHistoryPoint
	cpi       map[string]int64
	report    *portfolio.PortfolioReport
	expiresAt time.Time
}

type invCacheEntry struct {
	report    *portfolio.PortfolioReport
	series    []portfolio.PerformancePoint
	expiresAt time.Time
}

type seriesCacheEntry struct {
	series    []portfolio.PerformancePoint
	expiresAt time.Time
}

type fifoCache[T any] struct {
	mu      sync.Mutex
	entries map[string]T
	order   []string
}

func newFifoCache[T any]() fifoCache[T] {
	return fifoCache[T]{entries: map[string]T{}}
}

func (c *fifoCache[T]) get(key string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	return v, ok
}

func (c *fifoCache[T]) put(key string, v T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; !ok {
		c.order = append(c.order, key)
		for len(c.order) > analyticsCacheMaxEntries {
			oldest := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, oldest)
		}
	}
	c.entries[key] = v
}

type analyticsCache struct {
	dash       fifoCache[*dashCacheEntry]
	reports    fifoCache[*invCacheEntry]
	series     fifoCache[*seriesCacheEntry]
	bondSeries fifoCache[[]byte]
}

func newAnalyticsCache() *analyticsCache {
	return &analyticsCache{
		dash:       newFifoCache[*dashCacheEntry](),
		reports:    newFifoCache[*invCacheEntry](),
		series:     newFifoCache[*seriesCacheEntry](),
		bondSeries: newFifoCache[[]byte](),
	}
}

// analyticsVersion builds the cache-key version token for mgr, or ""
// when caching must be bypassed (no manager / pragma failure).
func analyticsVersion(ctx context.Context, mgr *db.DBManager) string {
	if mgr == nil {
		return ""
	}
	dv, err := mgr.DataVersion(ctx)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%p|%d|%d", mgr, mgr.WriteGeneration(), dv)
}

func invAccountKey(accountID *int64) string {
	if accountID == nil {
		return ""
	}
	return strconv.FormatInt(*accountID, 10)
}

func invCacheKeys(version string, opts portfolio.ReportOptions, asOf time.Time) (reportKey, perfKey string) {
	asOfStr := asOf.Format("2006-01-02")
	acct := invAccountKey(opts.AccountID)
	// Canonicalize the portfolio-layer defaults ("" tax wrapper =
	// ALL, "" group-by = position) so the overview ("position"),
	// performance (""), and dashboard-shared entries share keys.
	wrapper := opts.TaxWrapper
	if wrapper == "" {
		wrapper = "ALL"
	}
	groupBy := opts.GroupBy
	if groupBy == "" {
		groupBy = "position"
	}
	perfKey = version + "|perf|" + opts.ReportingCurrency + "|" + acct + "|" + wrapper + "|" + asOfStr
	reportKey = version + "|inv|" + opts.ReportingCurrency + "|" + acct + "|" + wrapper + "|" + groupBy + "|" + asOfStr
	return reportKey, perfKey
}

// defaultInvOptions is the unfiltered investments view whose
// underlying report/series the dashboard computation also produces
// (pin-k6cz): sharing it makes the second page visit a cache hit.
func cacheEntryFresh(expiresAt, now time.Time) bool {
	return expiresAt.IsZero() || !now.After(expiresAt)
}

func reportLiveExpiry(report *portfolio.PortfolioReport) time.Time {
	if report == nil {
		return time.Time{}
	}
	var expiry time.Time
	for _, pos := range report.Positions {
		if !pos.IsLive || pos.QuotedAt == nil {
			continue
		}
		e := pos.QuotedAt.Add(portfolio.LiveQuoteMaxAge)
		if expiry.IsZero() || e.Before(expiry) {
			expiry = e
		}
	}
	return expiry
}

func localDateOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func startOfNextLocalDay(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day+1, 0, 0, 0, 0, t.Location())
}

func cacheExpiry(now time.Time, asOf time.Time, report *portfolio.PortfolioReport) time.Time {
	expiry := reportLiveExpiry(report)
	if asOf.Equal(localDateOf(now)) {
		dayBoundary := startOfNextLocalDay(now).Add(-time.Nanosecond)
		if expiry.IsZero() || dayBoundary.Before(expiry) {
			expiry = dayBoundary
		}
	}
	return expiry
}

func defaultInvOptions(currency string, asOf time.Time) portfolio.ReportOptions {
	return portfolio.ReportOptions{
		ReportingCurrency: currency,
		TaxWrapper:        "ALL",
		GroupBy:           "position",
		AsOfDate:          &asOf,
	}
}

// cachedDashboard returns the snapshot+history+CPI entry for
// (currency, asOf), computing it once per version token. A miss
// also populates the default investments cache entry (and vice
// versa: a cached default investments entry is reused as the
// report/series input, skipping the price-history replay).
func (s *Server) cachedDashboard(ctx context.Context, mgr *db.DBManager, currency string, asOf time.Time) (*dashCacheEntry, error) {
	now := s.nowTime()
	nowFn := func() time.Time { return now }
	version := analyticsVersion(ctx, mgr)
	key := ""
	var reportKey, perfKey string
	var preReport *portfolio.PortfolioReport
	var preSeries []portfolio.PerformancePoint
	if version != "" {
		key = version + "|dash|" + currency + "|" + asOf.Format("2006-01-02")
		if e, ok := s.analytics.dash.get(key); ok && cacheEntryFresh(e.expiresAt, now) {
			return e, nil
		}
		invOpts := defaultInvOptions(currency, asOf)
		invOpts.Now = nowFn
		reportKey, perfKey = invCacheKeys(version, invOpts, asOf)
		if e, ok := s.analytics.reports.get(reportKey); ok && cacheEntryFresh(e.expiresAt, now) {
			preReport, preSeries = e.report, e.series
		}
	}
	q := dashQueries(mgr)
	snap, hist, report, series, err := portfolio.ComputeNetWorthSnapshotAndHistoryReport(ctx, q, portfolio.NetWorthOptions{
		ReportingCurrency: currency,
		AsOfDate:          &asOf,
		Now:               nowFn,
	}, preReport, preSeries)
	if err != nil {
		return nil, err
	}
	cpiMonthly, err := portfolio.LoadCPIMonthlyMap(ctx, q)
	if err != nil {
		return nil, err
	}
	if cpiMonthly == nil {
		cpiMonthly = map[string]int64{}
	}
	expiry := cacheExpiry(now, asOf, report)
	entry := &dashCacheEntry{snap: snap, hist: hist, cpi: cpiMonthly, report: report, expiresAt: expiry}
	if key != "" {
		s.analytics.dash.put(key, entry)
		if report != nil {
			s.analytics.reports.put(reportKey, &invCacheEntry{report: report, series: series, expiresAt: expiry})
			s.analytics.series.put(perfKey, &seriesCacheEntry{series: series, expiresAt: expiry})
		}
	}
	return entry, nil
}

// cachedInvestments returns the report+series entry matching opts,
// computing both from a single replay on a cache miss.
func (s *Server) cachedInvestments(ctx context.Context, mgr *db.DBManager, opts portfolio.ReportOptions, asOf time.Time) (*invCacheEntry, error) {
	now := s.nowTime()
	version := analyticsVersion(ctx, mgr)
	reportKey, perfKey := "", ""
	if version != "" {
		reportKey, perfKey = invCacheKeys(version, opts, asOf)
		if e, ok := s.analytics.reports.get(reportKey); ok && cacheEntryFresh(e.expiresAt, now) {
			return e, nil
		}
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return now }
	}
	report, series, err := portfolio.ComputeReportAndSeries(ctx, mgr.ReadQueries(), opts)
	if err != nil {
		return nil, err
	}
	expiry := cacheExpiry(now, asOf, report)
	entry := &invCacheEntry{report: report, series: series, expiresAt: expiry}
	if version != "" {
		s.analytics.reports.put(reportKey, entry)
		s.analytics.series.put(perfKey, &seriesCacheEntry{series: series, expiresAt: expiry})
	}
	return entry, nil
}

// cachedSeries returns the performance series for opts, reusing the
// entry stored by a sibling /investments overview computation.
func (s *Server) cachedSeries(ctx context.Context, mgr *db.DBManager, opts portfolio.ReportOptions, asOf time.Time) ([]portfolio.PerformancePoint, error) {
	now := s.nowTime()
	version := analyticsVersion(ctx, mgr)
	if version != "" {
		_, perfKey := invCacheKeys(version, opts, asOf)
		if e, ok := s.analytics.series.get(perfKey); ok && cacheEntryFresh(e.expiresAt, now) {
			return e.series, nil
		}
	}
	entry, err := s.cachedInvestments(ctx, mgr, opts, asOf)
	if err != nil {
		return nil, err
	}
	return entry.series, nil
}

// statusRecorder captures the response status for bumpGenerationOnWrite.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Flush preserves http.Flusher for handlers that stream.
func (r *statusRecorder) Flush() {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// bumpGenerationOnWrite invalidates analytics (and the cached UI
// language) after any successful mutating request, covering every
// current and future write handler (CRUD, bonds, imports, settings)
// without per-handler bookkeeping. Failed writes (4xx/5xx) also
// typically changed nothing; successful-response gating keeps
// read-mostly POSTs from needlessly evicting the cache.
func (s *Server) bumpGenerationOnWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !mutatingMethods[strings.ToUpper(r.Method)] {
			next.ServeHTTP(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if mgr := s.dbMgr.Load(); mgr != nil && rec.status >= 200 && rec.status < 400 {
			mgr.NotifyWrite()
		}
	})
}
