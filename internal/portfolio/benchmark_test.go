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

func TestAlignInstrumentBenchmarkSeriesStartsAtFirstAvailablePrice(t *testing.T) {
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
	if len(got) != 2 {
		t.Fatalf("len=%d want 2: %+v", len(got), got)
	}
	if got[0].Date != benchmarkTestDate("2025-01-06") || got[0].Value.StringFixed(2) != "0.00" {
		t.Fatalf("first=%+v want 2025-01-06 0.00", got[0])
	}
	if got[1].Date != benchmarkTestDate("2025-01-07") || got[1].Value.StringFixed(2) != "5.00" {
		t.Fatalf("second=%+v want 2025-01-07 5.00", got[1])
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
	if len(got) != 2 {
		t.Fatalf("len=%d want 2 (pre-CPI date skipped): %+v", len(got), got)
	}
	if got[0].Date != benchmarkTestDate("2025-01-01") || got[0].Value.StringFixed(2) != "0.00" {
		t.Fatalf("first=%+v want 2025-01-01 0.00", got[0])
	}
	if got[1].Date != benchmarkTestDate("2026-01-01") || got[1].Value.StringFixed(2) != "4.00" {
		t.Fatalf("second=%+v want 2026-01-01 4.00", got[1])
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

	vwce, err := q.CreateInstrument(ctx, sqlcdb.CreateInstrumentParams{
		ExchangeMic:       "XETR",
		Ticker:            "VWCE",
		Name:              "Vanguard FTSE All-World",
		AssetClass:        "ETF",
		Currency:          "EUR",
		PreferredProvider: "AUTO",
	})
	if err != nil {
		t.Fatalf("CreateInstrument VWCE: %v", err)
	}
	if _, err := q.CreateInstrument(ctx, sqlcdb.CreateInstrumentParams{
		ExchangeMic:       "XWAR",
		Ticker:            "NOPRICE",
		Name:              "No Price ETF",
		AssetClass:        "ETF",
		Currency:          "PLN",
		PreferredProvider: "AUTO",
	}); err != nil {
		t.Fatalf("CreateInstrument NOPRICE: %v", err)
	}

	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source)
		VALUES (?, '2025-01-02', 100000000, 'EUR', 'YFINANCE'),
		       (?, '2025-01-06', 105000000, 'EUR', 'YFINANCE'),
		       (?, '2025-01-08', 110000000, 'EUR', 'YFINANCE')
	`, vwce.ID, vwce.ID, vwce.ID); err != nil {
		t.Fatalf("insert market_prices: %v", err)
	}
	if err := q.UpsertCpiMonthly(ctx, sqlcdb.UpsertCpiMonthlyParams{
		YearMonth: "2025-01",
		YoyBps:    500,
		Notes:     "GUS",
	}); err != nil {
		t.Fatalf("UpsertCpiMonthly: %v", err)
	}

	opts, err := ListBenchmarkOptions(ctx, q)
	if err != nil {
		t.Fatalf("ListBenchmarkOptions: %v", err)
	}
	if len(opts) != 1 || opts[0].Ticker != "VWCE" {
		t.Fatalf("options=%+v want single VWCE", opts)
	}

	dates := []time.Time{
		benchmarkTestDate("2025-01-03"),
		benchmarkTestDate("2025-01-05"),
		benchmarkTestDate("2025-01-06"),
		benchmarkTestDate("2025-01-08"),
	}

	for _, raw := range []string{"", "none", "NONE", "unknown"} {
		pts, key, err := ComputeBenchmarkSeries(ctx, q, dates, raw)
		if err != nil {
			t.Fatalf("raw=%q err=%v", raw, err)
		}
		if len(pts) != 0 || key != "" {
			t.Fatalf("raw=%q got key=%q len=%d want empty", raw, key, len(pts))
		}
	}

	cpiPts, cpiKey, err := ComputeBenchmarkSeries(ctx, q, dates, "cpi")
	if err != nil {
		t.Fatalf("cpi err=%v", err)
	}
	if cpiKey != BenchmarkKeyCPI || len(cpiPts) != len(dates) || cpiPts[0].Value.StringFixed(2) != "0.00" {
		t.Fatalf("cpi key=%q pts=%+v", cpiKey, cpiPts)
	}

	for _, raw := range []string{opts[0].Key, "vwce"} {
		pts, key, err := ComputeBenchmarkSeries(ctx, q, dates, raw)
		if err != nil {
			t.Fatalf("raw=%q err=%v", raw, err)
		}
		if key != opts[0].Key || len(pts) != len(dates) {
			t.Fatalf("raw=%q key=%q len=%d", raw, key, len(pts))
		}
		if pts[0].Value.StringFixed(2) != "0.00" || pts[1].Value.StringFixed(2) != "0.00" || pts[2].Value.StringFixed(2) != "5.00" || pts[3].Value.StringFixed(2) != "10.00" {
			t.Fatalf("raw=%q unexpected pts=%+v", raw, pts)
		}
	}
}
