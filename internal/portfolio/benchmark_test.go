package portfolio

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

func benchmarkTestDate(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestListBenchmarkOptionsCurated(t *testing.T) {
	t.Parallel()
	opts := ListBenchmarkOptions(nil)
	wantKeys := []string{"wig20", "sp500", "nasdaq100", "dax", "cpi"}
	if len(opts) != len(wantKeys) {
		t.Fatalf("len(options)=%d want %d: %+v", len(opts), len(wantKeys), opts)
	}
	for i, opt := range opts {
		if opt.Key != wantKeys[i] {
			t.Errorf("option %d key=%q want %q", i, opt.Key, wantKeys[i])
		}
		if opt.Label == "" || opt.Ticker == "" || opt.LabelKey == "" {
			t.Errorf("option %d incomplete: %+v", i, opt)
		}
	}
	if opts[len(opts)-1].Key != BenchmarkKeyCPI {
		t.Errorf("last option=%q want %q", opts[len(opts)-1].Key, BenchmarkKeyCPI)
	}

	custom := ListBenchmarkOptions([]db.BenchmarkConfig{
		{Key: "nikkei225", Symbol: "^N225", Label: "Nikkei 225 (Japan)", Currency: "JPY"},
		{Key: "wig20", Symbol: "ETFBW20TR.WA", Label: "WIG20 (Warsaw)", Currency: "PLN"},
	})
	wantCustom := []string{"wig20", "nikkei225", "cpi"}
	if len(custom) != len(wantCustom) {
		t.Fatalf("custom len=%d want %d: %+v", len(custom), len(wantCustom), custom)
	}
	for i, w := range wantCustom {
		if custom[i].Key != w {
			t.Errorf("custom[%d]=%q want %q", i, custom[i].Key, w)
		}
	}

	onlyCPI := ListBenchmarkOptions([]db.BenchmarkConfig{})
	if len(onlyCPI) != 1 || onlyCPI[0].Key != BenchmarkKeyCPI {
		t.Fatalf("empty enabled benchmarks=%+v want [cpi]", onlyCPI)
	}
}

func TestAlignInstrumentBenchmarkSeriesRebasingAndCarryForward(t *testing.T) {
	t.Parallel()
	seed := &benchmarkPricePoint{
		Date:  benchmarkTestDate("2025-01-02"),
		Price: decimal.NewFromInt(100),
	}
	prices := []benchmarkPricePoint{
		{Date: benchmarkTestDate("2025-01-06"), Price: decimal.NewFromInt(105)},
		{Date: benchmarkTestDate("2025-01-08"), Price: decimal.NewFromInt(110)},
	}
	dates := []time.Time{
		benchmarkTestDate("2025-01-03"),
		benchmarkTestDate("2025-01-04"),
		benchmarkTestDate("2025-01-05"),
		benchmarkTestDate("2025-01-06"),
		benchmarkTestDate("2025-01-07"),
		benchmarkTestDate("2025-01-08"),
	}

	got := AlignInstrumentBenchmarkSeries(dates, seed, prices)
	if len(got) != len(dates) {
		t.Fatalf("len=%d want %d", len(got), len(dates))
	}
	want := []string{"0.00", "0.00", "0.00", "5.00", "5.00", "10.00"}
	for i, w := range want {
		if got[i].Date != dates[i] {
			t.Errorf("idx %d date=%s want %s", i, got[i].Date.Format("2006-01-02"), dates[i].Format("2006-01-02"))
		}
		if got[i].Value.StringFixed(2) != w {
			t.Errorf("idx %d val=%s want %s", i, got[i].Value.StringFixed(2), w)
		}
	}

	subSeed := &benchmarkPricePoint{
		Date:  benchmarkTestDate("2025-01-06"),
		Price: decimal.NewFromInt(105),
	}
	subPrices := []benchmarkPricePoint{
		{Date: benchmarkTestDate("2025-01-08"), Price: decimal.NewFromInt(110)},
	}
	subDates := []time.Time{
		benchmarkTestDate("2025-01-06"),
		benchmarkTestDate("2025-01-07"),
		benchmarkTestDate("2025-01-08"),
	}
	subGot := AlignInstrumentBenchmarkSeries(subDates, subSeed, subPrices)
	if subGot[0].Value.StringFixed(2) != "0.00" {
		t.Fatalf("sub-window start=%s want 0.00", subGot[0].Value.StringFixed(2))
	}
	if subGot[2].Value.StringFixed(2) != "4.76" {
		t.Fatalf("sub-window end=%s want 4.76", subGot[2].Value.StringFixed(2))
	}
}

func TestAlignInstrumentBenchmarkSeriesStartsAtPortfolioStart(t *testing.T) {
	t.Parallel()
	prices := []benchmarkPricePoint{
		{Date: benchmarkTestDate("2025-01-06"), Price: decimal.NewFromInt(200)},
		{Date: benchmarkTestDate("2025-01-07"), Price: decimal.NewFromInt(210)},
	}
	dates := []time.Time{
		benchmarkTestDate("2025-01-04"),
		benchmarkTestDate("2025-01-05"),
		benchmarkTestDate("2025-01-06"),
		benchmarkTestDate("2025-01-07"),
	}

	got := AlignInstrumentBenchmarkSeries(dates, nil, prices)
	if len(got) != len(dates) {
		t.Fatalf("len=%d want %d: %+v", len(got), len(dates), got)
	}
	want := []string{"0.00", "0.00", "0.00", "5.00"}
	for i, w := range want {
		if got[i].Date != dates[i] {
			t.Errorf("idx %d date=%s want %s", i, got[i].Date.Format("2006-01-02"), dates[i].Format("2006-01-02"))
		}
		if got[i].Value.StringFixed(2) != w {
			t.Errorf("idx %d val=%s want %s", i, got[i].Value.StringFixed(2), w)
		}
	}
}

func TestAlignInstrumentBenchmarkSeriesEmpty(t *testing.T) {
	t.Parallel()
	if got := AlignInstrumentBenchmarkSeries(nil, nil, nil); len(got) != 0 {
		t.Fatalf("expected empty slice, got %+v", got)
	}
	if got := AlignInstrumentBenchmarkSeries([]time.Time{benchmarkTestDate("2025-01-06")}, nil, nil); len(got) != 0 {
		t.Fatalf("expected empty slice with no prices, got %+v", got)
	}
}

func TestAlignCPIBenchmarkSeriesCompoundingAndCarryForward(t *testing.T) {
	t.Parallel()
	entries := []cpiRateEntry{
		{YearMonth: "2025-01", YoYBps: 400},
	}
	dates := []time.Time{
		benchmarkTestDate("2024-12-31"),
		benchmarkTestDate("2025-01-01"),
		benchmarkTestDate("2026-01-01"),
	}
	got := AlignCPIBenchmarkSeries(dates, entries)
	if len(got) != 3 {
		t.Fatalf("len=%d want 3: %+v", len(got), got)
	}
	want := []string{"0.00", "0.00", "4.00"}
	for i, w := range want {
		if got[i].Date != dates[i] {
			t.Errorf("idx %d date=%s want %s", i, got[i].Date.Format("2006-01-02"), dates[i].Format("2006-01-02"))
		}
		if got[i].Value.StringFixed(2) != w {
			t.Errorf("idx %d val=%s want %s", i, got[i].Value.StringFixed(2), w)
		}
	}

	deflation := []cpiRateEntry{
		{YearMonth: "2025-01", YoYBps: -200},
	}
	defGot := AlignCPIBenchmarkSeries([]time.Time{benchmarkTestDate("2025-01-01"), benchmarkTestDate("2026-01-01")}, deflation)
	if len(defGot) != 2 || defGot[1].Value.StringFixed(2) != "-2.00" {
		t.Fatalf("deflation=%+v want -2.00", defGot)
	}

	if empty := AlignCPIBenchmarkSeries(dates, nil); len(empty) != 0 {
		t.Fatalf("expected empty slice for empty entries, got %+v", empty)
	}
}

func TestComputeBenchmarkSeriesDB(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "bench.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	q := mgr.Queries()

	dates := []time.Time{
		benchmarkTestDate("2025-01-03"),
		benchmarkTestDate("2025-01-05"),
		benchmarkTestDate("2025-01-06"),
		benchmarkTestDate("2025-01-08"),
	}

	cpiMissing, cpiMissingKey, err := ComputeBenchmarkSeries(ctx, q, dates, "cpi", "PLN", nil)
	if err != nil {
		t.Fatalf("cpi missing err=%v", err)
	}
	if cpiMissingKey != BenchmarkKeyCPI || len(cpiMissing) != 0 {
		t.Fatalf("cpi missing key=%q len=%d want key cpi empty", cpiMissingKey, len(cpiMissing))
	}

	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO benchmark_prices (benchmark_key, price_date, close_micros, currency, source)
		VALUES ('wig20', '2025-01-02', 100000000, 'PLN', 'YFINANCE'),
		       ('wig20', '2025-01-06', 105000000, 'PLN', 'YFINANCE'),
		       ('wig20', '2025-01-08', 110000000, 'PLN', 'YFINANCE'),
		       ('dax', '2025-01-06', 200000000, 'EUR', 'YFINANCE'),
		       ('dax', '2025-01-08', 210000000, 'EUR', 'YFINANCE')
	`); err != nil {
		t.Fatalf("insert benchmark_prices: %v", err)
	}
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source)
		VALUES ('2025-01-02', 'EUR', 4000000, '001/A/NBP', 'NBP'),
		       ('2025-01-06', 'EUR', 4000000, '001/A/NBP', 'NBP'),
		       ('2025-01-08', 'EUR', 4000000, '001/A/NBP', 'NBP')
	`); err != nil {
		t.Fatalf("insert fx_rates: %v", err)
	}
	if err := q.UpsertCpiMonthly(ctx, sqlcdb.UpsertCpiMonthlyParams{
		YearMonth: "2025-01",
		YoyBps:    500,
		Notes:     "GUS",
	}); err != nil {
		t.Fatalf("UpsertCpiMonthly: %v", err)
	}

	for _, raw := range []string{"", "none", "NONE", "unknown"} {
		pts, key, err := ComputeBenchmarkSeries(ctx, q, dates, raw, "PLN", nil)
		if err != nil {
			t.Fatalf("raw=%q err=%v", raw, err)
		}
		if len(pts) != 0 || key != "" {
			t.Fatalf("raw=%q got key=%q len=%d want empty", raw, key, len(pts))
		}
	}

	cpiPts, cpiKey, err := ComputeBenchmarkSeries(ctx, q, dates, "cpi", "PLN", nil)
	if err != nil {
		t.Fatalf("cpi err=%v", err)
	}
	if cpiKey != BenchmarkKeyCPI || len(cpiPts) != len(dates) || cpiPts[0].Value.StringFixed(2) != "0.00" {
		t.Fatalf("cpi key=%q pts=%+v", cpiKey, cpiPts)
	}
	if cpiPts[len(cpiPts)-1].Value.LessThanOrEqual(decimal.Zero) {
		t.Fatalf("cpi end value=%s want > 0", cpiPts[len(cpiPts)-1].Value)
	}

	for _, raw := range []string{"wig20", "WIG20", "wig"} {
		pts, key, err := ComputeBenchmarkSeries(ctx, q, dates, raw, "PLN", nil)
		if err != nil {
			t.Fatalf("raw=%q err=%v", raw, err)
		}
		if key != "wig20" || len(pts) != len(dates) {
			t.Fatalf("raw=%q key=%q len=%d", raw, key, len(pts))
		}
		want := []string{"0.00", "0.00", "5.00", "10.00"}
		for i, w := range want {
			if pts[i].Value.StringFixed(2) != w {
				t.Fatalf("raw=%q idx=%d val=%s want %s", raw, i, pts[i].Value.StringFixed(2), w)
			}
		}
	}

	daxPts, daxKey, err := ComputeBenchmarkSeries(ctx, q, dates, "dax", "PLN", nil)
	if err != nil {
		t.Fatalf("dax err=%v", err)
	}
	if daxKey != "dax" || len(daxPts) != len(dates) {
		t.Fatalf("dax key=%q len=%d", daxKey, len(daxPts))
	}
	daxWant := []string{"0.00", "0.00", "0.00", "5.00"}
	for i, w := range daxWant {
		if daxPts[i].Value.StringFixed(2) != w {
			t.Fatalf("dax idx=%d val=%s want %s", i, daxPts[i].Value.StringFixed(2), w)
		}
	}

	missingPts, missingKey, err := ComputeBenchmarkSeries(ctx, q, dates, "sp500", "PLN", nil)
	if err != nil {
		t.Fatalf("missing err=%v", err)
	}
	if missingKey != "sp500" || len(missingPts) != 0 {
		t.Fatalf("missing key=%q len=%d want key sp500 empty", missingKey, len(missingPts))
	}
}

func TestComputeBenchmarkSeriesConvertsToReportingCurrency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "bench_fx.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	q := mgr.Queries()

	dates := []time.Time{
		benchmarkTestDate("2025-01-03"),
		benchmarkTestDate("2025-01-06"),
		benchmarkTestDate("2025-01-08"),
	}
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO benchmark_prices (benchmark_key, price_date, close_micros, currency, source)
		VALUES ('sp500', '2025-01-02', 100000000, 'USD', 'YFINANCE'),
		       ('sp500', '2025-01-06', 100000000, 'USD', 'YFINANCE'),
		       ('sp500', '2025-01-08', 100000000, 'USD', 'YFINANCE')
	`); err != nil {
		t.Fatalf("insert benchmark_prices: %v", err)
	}

	missingPts, missingKey, err := ComputeBenchmarkSeries(ctx, q, dates, "sp500", "PLN", nil)
	if err != nil {
		t.Fatalf("missing fx err=%v", err)
	}
	if missingKey != "sp500" || len(missingPts) != 0 {
		t.Fatalf("missing fx key=%q len=%d want key sp500 empty", missingKey, len(missingPts))
	}

	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source)
		VALUES ('2025-01-02', 'USD', 4000000, '001/A/NBP', 'NBP'),
		       ('2025-01-06', 'USD', 4000000, '001/A/NBP', 'NBP'),
		       ('2025-01-08', 'USD', 5000000, '001/A/NBP', 'NBP')
	`); err != nil {
		t.Fatalf("insert fx_rates: %v", err)
	}

	plnPts, plnKey, err := ComputeBenchmarkSeries(ctx, q, dates, "sp500", "PLN", nil)
	if err != nil {
		t.Fatalf("PLN err=%v", err)
	}
	if plnKey != "sp500" || len(plnPts) != len(dates) {
		t.Fatalf("PLN key=%q len=%d", plnKey, len(plnPts))
	}
	plnWant := []string{"0.00", "0.00", "25.00"}
	for i, w := range plnWant {
		if plnPts[i].Value.StringFixed(2) != w {
			t.Fatalf("PLN idx=%d val=%s want %s", i, plnPts[i].Value.StringFixed(2), w)
		}
	}

	usdPts, usdKey, err := ComputeBenchmarkSeries(ctx, q, dates, "sp500", "USD", nil)
	if err != nil {
		t.Fatalf("USD err=%v", err)
	}
	if usdKey != "sp500" || len(usdPts) != len(dates) {
		t.Fatalf("USD key=%q len=%d", usdKey, len(usdPts))
	}
	for i := range usdPts {
		if usdPts[i].Value.StringFixed(2) != "0.00" {
			t.Fatalf("USD idx=%d val=%s want 0.00", i, usdPts[i].Value.StringFixed(2))
		}
	}
}
