package portfolio_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/portfolio"
)

type liveQuoteFixture struct {
	mgr          *db.DBManager
	accountID    int64
	instrumentID int64
	now          time.Time
	clock        func() time.Time
	today        time.Time
	buyDate      string
}

func liveFixedNow() time.Time {
	return time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
}

func liveClockAt(now time.Time) func() time.Time {
	return func() time.Time { return now }
}

func newLiveQuoteFixtureAt(t *testing.T, now time.Time, buyDate string) liveQuoteFixture {
	t.Helper()
	mgr := newTestManager(t)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB PLN", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "LIVE", Name: "Live Corp", AssetClass: "EQUITY", Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{
		AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: buyDate,
		Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "PLN",
	})
	return liveQuoteFixture{
		mgr: mgr, accountID: acc.ID, instrumentID: inst.ID, now: now,
		clock: liveClockAt(now), today: today, buyDate: buyDate,
	}
}

func newLiveQuoteFixture(t *testing.T) liveQuoteFixture {
	t.Helper()
	now := liveFixedNow()
	return newLiveQuoteFixtureAt(t, now, time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -30).Format("2006-01-02"))
}

func (f liveQuoteFixture) reportOptions(ccy string, includePerf *bool) portfolio.ReportOptions {
	return portfolio.ReportOptions{ReportingCurrency: ccy, IncludePerformance: includePerf, Now: f.clock}
}

func boolPtr(v bool) *bool { return &v }

func writeLiveQuote(t *testing.T, mgr *db.DBManager, instID int64, priceMicros int64, prevCloseMicros *int64, quotedAt, fetchedAt time.Time) {
	t.Helper()
	_, err := db.WriteLiveQuotes(context.Background(), mgr, []db.LiveQuoteInput{{
		InstrumentID: instID, PriceMicros: priceMicros, PrevCloseMicros: prevCloseMicros,
		Currency: "PLN", Source: "YFINANCE",
		QuotedAt: quotedAt.UTC().Format(time.RFC3339), FetchedAt: fetchedAt.UTC().Format(time.RFC3339),
	}})
	if err != nil {
		t.Fatalf("WriteLiveQuotes: %v", err)
	}
}

func TestLiveQuoteOverlayCurrentDayPrecedenceAndMetadata(t *testing.T) {
	for _, includePerf := range []bool{true, false} {
		t.Run(fmt.Sprintf("performance=%v", includePerf), func(t *testing.T) {
			f := newLiveQuoteFixture(t)
			eodDate := f.today.AddDate(0, 0, -1).Format("2006-01-02")
			seedMarketPrice(t, f.mgr, f.instrumentID, eodDate, 100_000_000, "PLN")
			quoteAt := f.now.Add(-time.Hour)
			prev := int64(140_000_000)
			writeLiveQuote(t, f.mgr, f.instrumentID, 150_000_000, &prev, quoteAt, quoteAt)

			opts := f.reportOptions("PLN", boolPtr(includePerf))
			report, err := portfolio.ComputeReport(context.Background(), f.mgr.Queries(), opts)
			if err != nil {
				t.Fatalf("ComputeReport: %v", err)
			}
			if len(report.Positions) != 1 {
				t.Fatalf("positions = %d, want 1", len(report.Positions))
			}
			pos := report.Positions[0]
			decPtrEq(t, "unit_price", pos.UnitPrice, "150")
			decEq(t, "market_value", pos.MarketValue, "1500.00")
			if pos.PriceSource != portfolio.PriceSourceYFinance || pos.IsManualPrice || !pos.IsLive {
				t.Errorf("price metadata = source %q manual=%v live=%v", pos.PriceSource, pos.IsManualPrice, pos.IsLive)
			}
			if pos.PriceDate == nil || !pos.PriceDate.Equal(f.today) {
				t.Errorf("price_date = %v, want %v", pos.PriceDate, f.today)
			}
			if pos.QuotedAt == nil || !pos.QuotedAt.Equal(quoteAt) {
				t.Errorf("quoted_at = %v, want %v", pos.QuotedAt, quoteAt)
			}
			if pos.PrevCloseMicros == nil || *pos.PrevCloseMicros != prev {
				t.Errorf("prev_close_micros = %v, want %d", pos.PrevCloseMicros, prev)
			}

			detail, err := portfolio.GetPositionDetail(context.Background(), f.mgr.Queries(), f.instrumentID, opts)
			if err != nil {
				t.Fatalf("GetPositionDetail: %v", err)
			}
			if detail == nil || detail.EffectivePrice == nil {
				t.Fatal("detail missing effective price")
			}
			ep := detail.EffectivePrice
			if !ep.IsLive || ep.IsManual || ep.Source != "YFINANCE" {
				t.Errorf("effective price metadata = %+v", ep)
			}
			decEq(t, "effective_price", ep.Price, "150")
			if ep.QuotedAt == nil || !ep.QuotedAt.Equal(quoteAt) {
				t.Errorf("effective quoted_at = %v, want %v", ep.QuotedAt, quoteAt)
			}
			if ep.PrevCloseMicros == nil || *ep.PrevCloseMicros != prev {
				t.Errorf("effective prev_close_micros = %v, want %d", ep.PrevCloseMicros, prev)
			}
			if detail.PriceSource != portfolio.PriceSourceYFinance {
				t.Errorf("detail price source = %q, want YFINANCE", detail.PriceSource)
			}
			decEq(t, "detail market_value", detail.MarketValue, "1500.00")

			series, err := portfolio.GetPerformanceSeries(context.Background(), f.mgr.Queries(), f.reportOptions("PLN", nil))
			if err != nil {
				t.Fatalf("GetPerformanceSeries: %v", err)
			}
			if len(series) == 0 {
				t.Fatal("empty performance series")
			}
			last := series[len(series)-1]
			if !last.Date.Equal(f.today) {
				t.Errorf("series last date = %v, want %v", last.Date, f.today)
			}
			decEq(t, "series last value", last.Value, "1500.00")

			chart, err := portfolio.GetPositionChartData(context.Background(), f.mgr.Queries(), f.instrumentID, f.reportOptions("PLN", nil))
			if err != nil {
				t.Fatalf("GetPositionChartData: %v", err)
			}
			if chart == nil || len(chart.Prices) == 0 {
				t.Fatal("chart missing prices")
			}
			lastChart := chart.Prices[len(chart.Prices)-1]
			if !lastChart.Date.Equal(f.today) {
				t.Errorf("chart last date = %v, want %v", lastChart.Date, f.today)
			}
			decEq(t, "chart last price", lastChart.Price, "150")
		})
	}
}

func TestLiveQuoteManualPricePrecedence(t *testing.T) {
	t.Run("manual today beats live today", func(t *testing.T) {
		f := newLiveQuoteFixture(t)
		seedMarketPrice(t, f.mgr, f.instrumentID, f.today.AddDate(0, 0, -1).Format("2006-01-02"), 100_000_000, "PLN")
		if _, err := db.CreateManualPrice(context.Background(), f.mgr.Queries(), db.ManualPriceInput{
			InstrumentID: f.instrumentID, PriceDate: f.today.Format("2006-01-02"), Price: dec("180"), Currency: "PLN",
		}); err != nil {
			t.Fatalf("CreateManualPrice: %v", err)
		}
		quoteAt := f.now.Add(-time.Hour)
		writeLiveQuote(t, f.mgr, f.instrumentID, 150_000_000, nil, quoteAt, quoteAt)

		for _, includePerf := range []bool{true, false} {
			report, err := portfolio.ComputeReport(context.Background(), f.mgr.Queries(), f.reportOptions("PLN", boolPtr(includePerf)))
			if err != nil {
				t.Fatalf("ComputeReport: %v", err)
			}
			pos := report.Positions[0]
			decPtrEq(t, "unit_price", pos.UnitPrice, "180")
			if pos.PriceSource != portfolio.PriceSourceManual || !pos.IsManualPrice || pos.IsLive {
				t.Errorf("price metadata = source %q manual=%v live=%v", pos.PriceSource, pos.IsManualPrice, pos.IsLive)
			}
		}
	})

	t.Run("older manual overridden by fresher live", func(t *testing.T) {
		f := newLiveQuoteFixture(t)
		seedMarketPrice(t, f.mgr, f.instrumentID, f.today.AddDate(0, 0, -2).Format("2006-01-02"), 100_000_000, "PLN")
		if _, err := db.CreateManualPrice(context.Background(), f.mgr.Queries(), db.ManualPriceInput{
			InstrumentID: f.instrumentID, PriceDate: f.today.AddDate(0, 0, -1).Format("2006-01-02"), Price: dec("90"), Currency: "PLN",
		}); err != nil {
			t.Fatalf("CreateManualPrice: %v", err)
		}
		quoteAt := f.now.Add(-time.Hour)
		writeLiveQuote(t, f.mgr, f.instrumentID, 150_000_000, nil, quoteAt, quoteAt)

		for _, includePerf := range []bool{true, false} {
			report, err := portfolio.ComputeReport(context.Background(), f.mgr.Queries(), f.reportOptions("PLN", boolPtr(includePerf)))
			if err != nil {
				t.Fatalf("ComputeReport: %v", err)
			}
			pos := report.Positions[0]
			decPtrEq(t, "unit_price", pos.UnitPrice, "150")
			if pos.IsManualPrice || !pos.IsLive {
				t.Errorf("price metadata manual=%v live=%v", pos.IsManualPrice, pos.IsLive)
			}
		}
	})

	t.Run("future live cannot override todays manual or eod", func(t *testing.T) {
		f := newLiveQuoteFixture(t)
		seedMarketPrice(t, f.mgr, f.instrumentID, f.today.AddDate(0, 0, -1).Format("2006-01-02"), 100_000_000, "PLN")
		if _, err := db.CreateManualPrice(context.Background(), f.mgr.Queries(), db.ManualPriceInput{
			InstrumentID: f.instrumentID, PriceDate: f.today.Format("2006-01-02"), Price: dec("180"), Currency: "PLN",
		}); err != nil {
			t.Fatalf("CreateManualPrice: %v", err)
		}
		writeLiveQuote(t, f.mgr, f.instrumentID, 150_000_000, nil, f.now.Add(time.Hour), f.now)
		report, err := portfolio.ComputeReport(context.Background(), f.mgr.Queries(), f.reportOptions("PLN", nil))
		if err != nil {
			t.Fatalf("ComputeReport: %v", err)
		}
		pos := report.Positions[0]
		decPtrEq(t, "unit_price", pos.UnitPrice, "180")
		if pos.IsLive || !pos.IsManualPrice {
			t.Errorf("price metadata manual=%v live=%v", pos.IsManualPrice, pos.IsLive)
		}
		detail, err := portfolio.GetPositionDetail(context.Background(), f.mgr.Queries(), f.instrumentID, f.reportOptions("PLN", nil))
		if err != nil {
			t.Fatalf("GetPositionDetail: %v", err)
		}
		if detail == nil || detail.EffectivePrice == nil {
			t.Fatal("detail missing effective price")
		}
		decEq(t, "effective price", detail.EffectivePrice.Price, "180")
		if detail.EffectivePrice.IsLive || !detail.EffectivePrice.IsManual {
			t.Errorf("effective metadata manual=%v live=%v", detail.EffectivePrice.IsManual, detail.EffectivePrice.IsLive)
		}
	})
}

func TestLiveQuoteStalenessAndFreshnessBoundaries(t *testing.T) {
	cases := []struct {
		name       string
		eodOffset  int
		quoteAt    func(now time.Time) time.Time
		fetchedAt  func(now time.Time) time.Time
		wantPrice  string
		wantIsLive bool
	}{
		{
			name:       "23h59m fresh",
			eodOffset:  -2,
			quoteAt:    func(now time.Time) time.Time { return now.Add(-(23*time.Hour + 59*time.Minute)) },
			fetchedAt:  func(now time.Time) time.Time { return now },
			wantPrice:  "150",
			wantIsLive: true,
		},
		{
			name:       "exactly 24h fresh",
			eodOffset:  -2,
			quoteAt:    func(now time.Time) time.Time { return now.Add(-24 * time.Hour) },
			fetchedAt:  func(now time.Time) time.Time { return now },
			wantPrice:  "150",
			wantIsLive: true,
		},
		{
			name:       "24h1s stale",
			eodOffset:  -2,
			quoteAt:    func(now time.Time) time.Time { return now.Add(-(24*time.Hour + time.Second)) },
			fetchedAt:  func(now time.Time) time.Time { return now },
			wantPrice:  "100",
			wantIsLive: false,
		},
		{
			name:       "future quoted_at rejected",
			eodOffset:  -1,
			quoteAt:    func(now time.Time) time.Time { return now.Add(time.Second) },
			fetchedAt:  func(now time.Time) time.Time { return now },
			wantPrice:  "100",
			wantIsLive: false,
		},
		{
			name:       "future fetched_at rejected",
			eodOffset:  -1,
			quoteAt:    func(now time.Time) time.Time { return now.Add(-time.Hour) },
			fetchedAt:  func(now time.Time) time.Time { return now.Add(time.Second) },
			wantPrice:  "100",
			wantIsLive: false,
		},
		{
			name:       "fresh quote ignores old fetched_at",
			eodOffset:  -2,
			quoteAt:    func(now time.Time) time.Time { return now.Add(-time.Hour) },
			fetchedAt:  func(now time.Time) time.Time { return now.Add(-48 * time.Hour) },
			wantPrice:  "150",
			wantIsLive: true,
		},
		{
			name:       "eod today is not older than quote",
			eodOffset:  0,
			quoteAt:    func(now time.Time) time.Time { return now.Add(-time.Hour) },
			fetchedAt:  func(now time.Time) time.Time { return now },
			wantPrice:  "100",
			wantIsLive: false,
		},
		{
			name:       "fresh quote newer than eod",
			eodOffset:  -2,
			quoteAt:    func(now time.Time) time.Time { return now.Add(-time.Hour) },
			fetchedAt:  func(now time.Time) time.Time { return now },
			wantPrice:  "150",
			wantIsLive: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveQuoteFixture(t)
			eodDate := f.today.AddDate(0, 0, tc.eodOffset).Format("2006-01-02")
			seedMarketPrice(t, f.mgr, f.instrumentID, eodDate, 100_000_000, "PLN")
			writeLiveQuote(t, f.mgr, f.instrumentID, 150_000_000, nil, tc.quoteAt(f.now), tc.fetchedAt(f.now))
			for _, includePerf := range []bool{true, false} {
				report, err := portfolio.ComputeReport(context.Background(), f.mgr.Queries(), f.reportOptions("PLN", boolPtr(includePerf)))
				if err != nil {
					t.Fatalf("ComputeReport: %v", err)
				}
				pos := report.Positions[0]
				decPtrEq(t, "unit_price", pos.UnitPrice, tc.wantPrice)
				if pos.IsLive != tc.wantIsLive {
					t.Errorf("is_live = %v, want %v", pos.IsLive, tc.wantIsLive)
				}
			}
			detail, err := portfolio.GetPositionDetail(context.Background(), f.mgr.Queries(), f.instrumentID, f.reportOptions("PLN", nil))
			if err != nil {
				t.Fatalf("GetPositionDetail: %v", err)
			}
			if detail == nil || detail.EffectivePrice == nil {
				t.Fatal("detail missing effective price")
			}
			decEq(t, "effective price", detail.EffectivePrice.Price, tc.wantPrice)
			if detail.EffectivePrice.IsLive != tc.wantIsLive {
				t.Errorf("effective is_live = %v, want %v", detail.EffectivePrice.IsLive, tc.wantIsLive)
			}
		})
	}
}

func TestLiveQuoteLocalCalendarDateAcrossUTCMidnight(t *testing.T) {
	loc := time.FixedZone("UTC-5", -5*3600)
	now := time.Date(2026, 12, 19, 21, 30, 0, 0, loc)
	f := newLiveQuoteFixtureAt(t, now, "2026-11-01")
	seedMarketPrice(t, f.mgr, f.instrumentID, "2026-12-18", 100_000_000, "PLN")
	quoteAt := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)
	writeLiveQuote(t, f.mgr, f.instrumentID, 150_000_000, nil, quoteAt, quoteAt)

	report, err := portfolio.ComputeReport(context.Background(), f.mgr.Queries(), f.reportOptions("PLN", nil))
	if err != nil {
		t.Fatalf("ComputeReport: %v", err)
	}
	if len(report.Positions) != 1 {
		t.Fatalf("positions = %d, want 1", len(report.Positions))
	}
	pos := report.Positions[0]
	decPtrEq(t, "unit_price", pos.UnitPrice, "150")
	if !pos.IsLive {
		t.Error("expected local-date live overlay across UTC midnight")
	}
	if pos.PriceDate == nil || !pos.PriceDate.Equal(f.today) {
		t.Errorf("price_date = %v, want local today %v", pos.PriceDate, f.today)
	}
	if pos.QuotedAt == nil || !pos.QuotedAt.Equal(quoteAt) {
		t.Errorf("quoted_at = %v, want %v", pos.QuotedAt, quoteAt)
	}
}

func TestLiveQuoteIgnoredForHistoricalAsOf(t *testing.T) {
	f := newLiveQuoteFixtureAt(t, liveFixedNow(), "2025-01-10")
	historical := time.Date(2025, 6, 10, 0, 0, 0, 0, time.UTC)
	seedMarketPrice(t, f.mgr, f.instrumentID, historical.Format("2006-01-02"), 100_000_000, "PLN")
	writeLiveQuote(t, f.mgr, f.instrumentID, 999_000_000, nil, f.now.Add(-time.Hour), f.now)

	for _, includePerf := range []bool{true, false} {
		opts := f.reportOptions("PLN", boolPtr(includePerf))
		opts.AsOfDate = &historical
		report, err := portfolio.ComputeReport(context.Background(), f.mgr.Queries(), opts)
		if err != nil {
			t.Fatalf("ComputeReport: %v", err)
		}
		pos := report.Positions[0]
		decPtrEq(t, "unit_price", pos.UnitPrice, "100")
		if pos.IsLive || pos.QuotedAt != nil || pos.PrevCloseMicros != nil {
			t.Errorf("historical position leaked live metadata: %+v", pos)
		}
	}

	detailOpts := f.reportOptions("PLN", nil)
	detailOpts.AsOfDate = &historical
	detail, err := portfolio.GetPositionDetail(context.Background(), f.mgr.Queries(), f.instrumentID, detailOpts)
	if err != nil {
		t.Fatalf("GetPositionDetail: %v", err)
	}
	if detail == nil || detail.EffectivePrice == nil {
		t.Fatal("detail missing effective price")
	}
	decEq(t, "historical effective price", detail.EffectivePrice.Price, "100")
	if detail.EffectivePrice.IsLive {
		t.Error("historical detail effective price is live")
	}

	seriesOpts := f.reportOptions("PLN", nil)
	seriesOpts.AsOfDate = &historical
	series, err := portfolio.GetPerformanceSeries(context.Background(), f.mgr.Queries(), seriesOpts)
	if err != nil {
		t.Fatalf("GetPerformanceSeries: %v", err)
	}
	if len(series) == 0 {
		t.Fatal("empty historical series")
	}
	last := series[len(series)-1]
	if !last.Date.Equal(historical) {
		t.Errorf("historical series last date = %v, want %v", last.Date, historical)
	}
	decEq(t, "historical series last value", last.Value, "1000.00")

	chartOpts := f.reportOptions("PLN", nil)
	chartOpts.AsOfDate = &historical
	chart, err := portfolio.GetPositionChartData(context.Background(), f.mgr.Queries(), f.instrumentID, chartOpts)
	if err != nil {
		t.Fatalf("GetPositionChartData: %v", err)
	}
	if chart == nil || len(chart.Prices) == 0 {
		t.Fatal("historical chart missing prices")
	}
	lastChart := chart.Prices[len(chart.Prices)-1]
	if !lastChart.Date.Equal(historical) {
		t.Errorf("historical chart last date = %v, want %v", lastChart.Date, historical)
	}
	decEq(t, "historical chart last price", lastChart.Price, "100")
}
