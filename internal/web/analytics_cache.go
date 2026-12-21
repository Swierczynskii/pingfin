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
	"pingfin/internal/timeutil"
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
	asOfStr := asOf.Format(timeutil.DateLayout)
	acct := invAccountKey(opts.AccountID)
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
	return timeutil.Date(t.Year(), t.Month(), t.Day())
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

func (s *Server) cachedDashboard(ctx context.Context, mgr *db.DBManager, currency string, asOf time.Time) (*dashCacheEntry, error) {
	now := s.nowTime()
	nowFn := func() time.Time { return now }
	version := analyticsVersion(ctx, mgr)
	key := ""
	var reportKey, perfKey string
	var preReport *portfolio.PortfolioReport
	var preSeries []portfolio.PerformancePoint
	if version != "" {
		key = version + "|dash|" + currency + "|" + asOf.Format(timeutil.DateLayout)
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

func (r *statusRecorder) Flush() {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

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
