package portfolio_test

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/db"
	"pingfin/internal/money"
	"pingfin/internal/portfolio"
)

type nwGoldenHistoryPoint struct {
	Date        string `json:"date"`
	Total       string `json:"total"`
	Cash        string `json:"cash"`
	Investments string `json:"investments"`
	Bonds       string `json:"bonds"`
	CostBasis   string `json:"cost_basis"`
}

type nwGoldenCategory struct {
	Category   string `json:"category"`
	Label      string `json:"label"`
	Value      string `json:"value"`
	WeightPct  string `json:"weight_pct"`
	Count      int    `json:"count"`
	Href       string `json:"href"`
	ColorToken string `json:"color_token"`
}

type nwGoldenTile struct {
	ID            string  `json:"id"`
	Label         string  `json:"label"`
	Subtitle      string  `json:"subtitle"`
	Category      string  `json:"category"`
	CategoryLabel string  `json:"category_label"`
	Value         string  `json:"value"`
	WeightPct     string  `json:"weight_pct"`
	Href          string  `json:"href"`
	ColorToken    string  `json:"color_token"`
	PaletteIndex  int     `json:"palette_index"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	Width         float64 `json:"width"`
	Height        float64 `json:"height"`
	GroupedCount  int     `json:"grouped_count"`
	LotCount      int     `json:"lot_count"`
}

type nwGoldenSlice struct {
	ID            string  `json:"id"`
	Label         string  `json:"label"`
	Subtitle      string  `json:"subtitle"`
	Category      string  `json:"category"`
	CategoryLabel string  `json:"category_label"`
	Value         string  `json:"value"`
	WeightPct     string  `json:"weight_pct"`
	Href          string  `json:"href"`
	ColorToken    string  `json:"color_token"`
	PathD         string  `json:"path_d"`
	StartAngleDeg float64 `json:"start_angle_deg"`
	EndAngleDeg   float64 `json:"end_angle_deg"`
	GroupedCount  int     `json:"grouped_count"`
	LotCount      int     `json:"lot_count"`
}

type nwGoldenFreshness struct {
	LatestMarketPriceDate string   `json:"latest_market_price_date"`
	LatestFXRateDate      string   `json:"latest_fx_rate_date"`
	LatestETLFinishedAt   *string  `json:"latest_etl_finished_at"`
	LatestETLStatus       *string  `json:"latest_etl_status"`
	LatestETLJobType      *string  `json:"latest_etl_job_type"`
	MissingCPILotsCount   int      `json:"missing_cpi_lots_count"`
	MissingFXCurrencies   []string `json:"missing_fx_currencies"`
}

type nwGoldenSnapshot struct {
	AsOfDate           string             `json:"as_of_date"`
	ReportingCurrency  string             `json:"reporting_currency"`
	TotalNetWorth      string             `json:"total_net_worth"`
	CashTotal          string             `json:"cash_total"`
	InvestmentsTotal   string             `json:"investments_total"`
	BondsTotal         string             `json:"bonds_total"`
	DeltaAmount        *string            `json:"delta_amount"`
	DeltaPct           *string            `json:"delta_pct"`
	DeltaReferenceDate *string            `json:"delta_reference_date"`
	Categories         []nwGoldenCategory `json:"categories"`
	TreemapTiles       []nwGoldenTile     `json:"treemap_tiles"`
	DonutSlices        []nwGoldenSlice    `json:"donut_slices"`
	Freshness          nwGoldenFreshness  `json:"freshness"`
	HasData            bool               `json:"has_data"`
	DBAvailable        bool               `json:"db_available"`
}

type nwGoldenReport struct {
	Snapshot   nwGoldenSnapshot       `json:"snapshot"`
	History    []nwGoldenHistoryPoint `json:"history"`
	CPIMonthly map[string]int64       `json:"cpi_monthly"`
}

type nwGoldenFile struct {
	AsOf    string                    `json:"as_of"`
	Reports map[string]nwGoldenReport `json:"reports"`
}

func loadNetWorthGolden(t *testing.T) nwGoldenFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "net_worth.json"))
	if err != nil {
		t.Fatalf("read net_worth golden: %v", err)
	}
	var g nwGoldenFile
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatalf("decode net_worth golden: %v", err)
	}
	return g
}

func floatEq(t *testing.T, label string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", label, got, want)
	}
}

func TestGoldenNetWorthParity(t *testing.T) {
	golden := loadNetWorthGolden(t)
	mgr := openGoldenDB(t)
	ctx := context.Background()
	asOf := asOfPtr(golden.AsOf)

	for _, ccy := range []string{"PLN", "USD"} {
		want := golden.Reports[ccy]
		opts := portfolio.NetWorthOptions{ReportingCurrency: ccy, AsOfDate: asOf}

		rawCPI, err := portfolio.LoadCPIMonthlyMap(ctx, mgr.Queries())
		if err != nil {
			t.Fatalf("%s LoadCPIMonthlyMap: %v", ccy, err)
		}
		if len(rawCPI) != len(want.CPIMonthly) {
			t.Fatalf("%s cpi_monthly len = %d, want %d", ccy, len(rawCPI), len(want.CPIMonthly))
		}
		for ym, v := range want.CPIMonthly {
			if rawCPI[ym] != v {
				t.Errorf("%s cpi_monthly[%s] = %d, want %d (raw, no prelim)", ccy, ym, rawCPI[ym], v)
			}
		}
		if rawCPI["2025-01"] == bonds.MFPreliminaryJanCPIBps["2025-01"] {
			t.Errorf("raw CPI 2025-01 must not be the MF preliminary value %d", bonds.MFPreliminaryJanCPIBps["2025-01"])
		}

		history, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), opts)
		if err != nil {
			t.Fatalf("%s ComputeNetWorthHistory: %v", ccy, err)
		}
		if len(history) != len(want.History) {
			t.Fatalf("%s history len = %d, want %d", ccy, len(history), len(want.History))
		}
		for i, wp := range want.History {
			gp := history[i]
			prefix := ccy + " history[" + wp.Date + "]"
			if gp.Date.Format("2006-01-02") != wp.Date {
				t.Errorf("%s date = %v", prefix, gp.Date)
			}
			decEq(t, prefix+" total", gp.Total, wp.Total)
			decEq(t, prefix+" cash", gp.Cash, wp.Cash)
			decEq(t, prefix+" investments", gp.Investments, wp.Investments)
			decEq(t, prefix+" bonds", gp.Bonds, wp.Bonds)
			decEq(t, prefix+" cost_basis", gp.CostBasis, wp.CostBasis)
		}

		snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), opts)
		if err != nil {
			t.Fatalf("%s ComputeNetWorthSnapshot: %v", ccy, err)
		}
		ws := want.Snapshot
		if snap.AsOfDate.Format("2006-01-02") != ws.AsOfDate || string(snap.ReportingCurrency) != ws.ReportingCurrency {
			t.Errorf("%s as_of/currency = %v/%s, want %s/%s", ccy, snap.AsOfDate, snap.ReportingCurrency, ws.AsOfDate, ws.ReportingCurrency)
		}
		decEq(t, ccy+" total_net_worth", snap.TotalNetWorth, ws.TotalNetWorth)
		decEq(t, ccy+" cash_total", snap.CashTotal, ws.CashTotal)
		decEq(t, ccy+" investments_total", snap.InvestmentsTotal, ws.InvestmentsTotal)
		decEq(t, ccy+" bonds_total", snap.BondsTotal, ws.BondsTotal)
		if (snap.DeltaAmount == nil) != (ws.DeltaAmount == nil) {
			t.Errorf("%s delta_amount nil mismatch", ccy)
		} else if snap.DeltaAmount != nil {
			decEq(t, ccy+" delta_amount", *snap.DeltaAmount, *ws.DeltaAmount)
		}
		if (snap.DeltaPct == nil) != (ws.DeltaPct == nil) {
			t.Errorf("%s delta_pct nil mismatch", ccy)
		} else if snap.DeltaPct != nil {
			decEq(t, ccy+" delta_pct", *snap.DeltaPct, *ws.DeltaPct)
		}
		if (snap.DeltaReferenceDate == nil) != (ws.DeltaReferenceDate == nil) {
			t.Errorf("%s delta_reference_date nil mismatch", ccy)
		} else if snap.DeltaReferenceDate != nil && snap.DeltaReferenceDate.Format("2006-01-02") != *ws.DeltaReferenceDate {
			t.Errorf("%s delta_reference_date = %v, want %s", ccy, snap.DeltaReferenceDate, *ws.DeltaReferenceDate)
		}
		if snap.HasData != ws.HasData || snap.DBAvailable != ws.DBAvailable {
			t.Errorf("%s has_data/db_available = %v/%v, want %v/%v", ccy, snap.HasData, snap.DBAvailable, ws.HasData, ws.DBAvailable)
		}

		if len(snap.Categories) != len(ws.Categories) {
			t.Fatalf("%s categories len = %d, want %d", ccy, len(snap.Categories), len(ws.Categories))
		}
		for i, wc := range ws.Categories {
			gc := snap.Categories[i]
			if string(gc.Category) != wc.Category || gc.Label != wc.Label || gc.Count != wc.Count || gc.Href != wc.Href || gc.ColorToken != wc.ColorToken {
				t.Errorf("%s category[%d] = %+v, want %+v", ccy, i, gc, wc)
			}
			decEq(t, ccy+" category value", gc.Value, wc.Value)
			decEq(t, ccy+" category weight_pct", gc.WeightPct, wc.WeightPct)
		}

		if len(snap.TreemapTiles) != len(ws.TreemapTiles) {
			t.Fatalf("%s treemap len = %d, want %d", ccy, len(snap.TreemapTiles), len(ws.TreemapTiles))
		}
		for i, wt := range ws.TreemapTiles {
			gt := snap.TreemapTiles[i]
			prefix := ccy + " tile " + wt.ID
			if gt.ID != wt.ID || gt.Label != wt.Label || gt.Subtitle != wt.Subtitle || string(gt.Category) != wt.Category ||
				gt.CategoryLabel != wt.CategoryLabel || gt.Href != wt.Href || gt.ColorToken != wt.ColorToken ||
				gt.PaletteIndex != wt.PaletteIndex || gt.GroupedCount != wt.GroupedCount || gt.LotCount != wt.LotCount {
				t.Errorf("%s = %+v, want %+v", prefix, gt, wt)
			}
			decEq(t, prefix+" value", gt.Value, wt.Value)
			decEq(t, prefix+" weight_pct", gt.WeightPct, wt.WeightPct)
			floatEq(t, prefix+" x", gt.X, wt.X)
			floatEq(t, prefix+" y", gt.Y, wt.Y)
			floatEq(t, prefix+" width", gt.Width, wt.Width)
			floatEq(t, prefix+" height", gt.Height, wt.Height)
		}

		if len(snap.DonutSlices) != len(ws.DonutSlices) {
			t.Fatalf("%s donut len = %d, want %d", ccy, len(snap.DonutSlices), len(ws.DonutSlices))
		}
		for i, wl := range ws.DonutSlices {
			gs := snap.DonutSlices[i]
			prefix := ccy + " slice " + wl.ID
			if gs.ID != wl.ID || gs.Label != wl.Label || gs.Subtitle != wl.Subtitle || string(gs.Category) != wl.Category ||
				gs.CategoryLabel != wl.CategoryLabel || gs.Href != wl.Href || gs.ColorToken != wl.ColorToken ||
				gs.PathD != wl.PathD || gs.GroupedCount != wl.GroupedCount || gs.LotCount != wl.LotCount {
				t.Errorf("%s = %+v, want %+v", prefix, gs, wl)
			}
			decEq(t, prefix+" value", gs.Value, wl.Value)
			decEq(t, prefix+" weight_pct", gs.WeightPct, wl.WeightPct)
			floatEq(t, prefix+" start_angle_deg", gs.StartAngleDeg, wl.StartAngleDeg)
			floatEq(t, prefix+" end_angle_deg", gs.EndAngleDeg, wl.EndAngleDeg)
		}

		wf := ws.Freshness
		gf := snap.Freshness
		if (gf.LatestMarketPriceDate == nil) != (wf.LatestMarketPriceDate == "") {
			t.Errorf("%s freshness market price nil mismatch: %v vs %q", ccy, gf.LatestMarketPriceDate, wf.LatestMarketPriceDate)
		} else if gf.LatestMarketPriceDate != nil && gf.LatestMarketPriceDate.Format("2006-01-02") != wf.LatestMarketPriceDate {
			t.Errorf("%s freshness market price = %v, want %s", ccy, gf.LatestMarketPriceDate, wf.LatestMarketPriceDate)
		}
		if (gf.LatestFXRateDate == nil) != (wf.LatestFXRateDate == "") {
			t.Errorf("%s freshness fx date nil mismatch", ccy)
		} else if gf.LatestFXRateDate != nil && gf.LatestFXRateDate.Format("2006-01-02") != wf.LatestFXRateDate {
			t.Errorf("%s freshness fx date = %v, want %s", ccy, gf.LatestFXRateDate, wf.LatestFXRateDate)
		}
		strOK := func(got *string, want *string) bool {
			if (got == nil) != (want == nil) {
				return false
			}
			return got == nil || *got == *want
		}
		if !strOK(gf.LatestETLFinishedAt, wf.LatestETLFinishedAt) || !strOK(gf.LatestETLStatus, wf.LatestETLStatus) || !strOK(gf.LatestETLJobType, wf.LatestETLJobType) {
			t.Errorf("%s freshness etl = %v/%v/%v, want %v/%v/%v", ccy, strVal(gf.LatestETLFinishedAt), strVal(gf.LatestETLStatus), strVal(gf.LatestETLJobType), strVal(wf.LatestETLFinishedAt), strVal(wf.LatestETLStatus), strVal(wf.LatestETLJobType))
		}
		if gf.MissingCPILotsCount != wf.MissingCPILotsCount {
			t.Errorf("%s missing_cpi_lots_count = %d, want %d", ccy, gf.MissingCPILotsCount, wf.MissingCPILotsCount)
		}
		if len(gf.MissingFXCurrencies) != len(wf.MissingFXCurrencies) {
			t.Errorf("%s missing_fx_currencies = %v, want %v", ccy, gf.MissingFXCurrencies, wf.MissingFXCurrencies)
		} else {
			for i := range gf.MissingFXCurrencies {
				if gf.MissingFXCurrencies[i] != wf.MissingFXCurrencies[i] {
					t.Errorf("%s missing_fx_currencies = %v, want %v", ccy, gf.MissingFXCurrencies, wf.MissingFXCurrencies)
					break
				}
			}
		}
	}
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }

func strVal(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func BenchmarkNetWorthGolden(b *testing.B) {
	path := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	mgr, err := db.OpenReadOnly(path)
	if err != nil {
		b.Fatalf("OpenReadOnly golden: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	opts := portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")}
	b.ResetTimer()
	for range b.N {
		if _, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), opts); err != nil {
			b.Fatalf("ComputeNetWorthSnapshot: %v", err)
		}
		if _, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), opts); err != nil {
			b.Fatalf("ComputeNetWorthHistory: %v", err)
		}
	}
}

func BenchmarkNetWorthGoldenSnapshotOnly(b *testing.B) {
	path := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	mgr, err := db.OpenReadOnly(path)
	if err != nil {
		b.Fatalf("OpenReadOnly golden: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	opts := portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")}
	b.ResetTimer()
	for range b.N {
		if _, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), opts); err != nil {
			b.Fatalf("ComputeNetWorthSnapshot: %v", err)
		}
	}
}

func BenchmarkNetWorthGoldenHistoryOnly(b *testing.B) {
	path := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	mgr, err := db.OpenReadOnly(path)
	if err != nil {
		b.Fatalf("OpenReadOnly golden: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	opts := portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")}
	b.ResetTimer()
	for range b.N {
		if _, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), opts); err != nil {
			b.Fatalf("ComputeNetWorthHistory: %v", err)
		}
	}
}

func sumAllocationValues(slices []portfolio.AllocationSlice) decimal.Decimal {
	total := decimal.Zero
	for _, s := range slices {
		total = total.Add(s.Value)
	}
	return total
}

func sumAllocationWeights(slices []portfolio.AllocationSlice) decimal.Decimal {
	total := decimal.Zero
	for _, s := range slices {
		total = total.Add(s.WeightPct)
	}
	return total
}

func assertBreakdownTotals(t *testing.T, label string, slices []portfolio.AllocationSlice, total decimal.Decimal) {
	t.Helper()
	if len(slices) == 0 {
		t.Fatalf("%s breakdown is empty", label)
	}
	decEq(t, label+" value sum", sumAllocationValues(slices), total.String())
	weightSum := sumAllocationWeights(slices)
	diff := weightSum.Sub(decimal.NewFromInt(100)).Abs()
	if diff.GreaterThan(decimal.NewFromFloat(0.05)) {
		t.Errorf("%s weight sum = %s, want ~100.00", label, weightSum.String())
	}
	for _, s := range slices {
		if s.PathD == "" {
			t.Errorf("%s slice %s missing donut path", label, s.ID)
		}
		if s.ColorToken == "" {
			t.Errorf("%s slice %s missing color token", label, s.ID)
		}
	}
}

func TestNetWorthAllocationBreakdowns(t *testing.T) {
	golden := loadNetWorthGolden(t)
	mgr := openGoldenDB(t)
	ctx := context.Background()
	asOf := asOfPtr(golden.AsOf)
	for _, ccy := range []string{"PLN", "USD"} {
		snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: ccy, AsOfDate: asOf})
		if err != nil {
			t.Fatalf("%s snapshot: %v", ccy, err)
		}
		assertBreakdownTotals(t, ccy+" pillars", snap.PillarBreakdown, snap.TotalNetWorth)
		assertBreakdownTotals(t, ccy+" currency", snap.CurrencyBreakdown, snap.TotalNetWorth)
		assertBreakdownTotals(t, ccy+" wrapper", snap.WrapperBreakdown, snap.TotalNetWorth)

		donutSlices := make([]portfolio.AllocationSlice, 0, len(snap.DonutSlices))
		for _, sl := range snap.DonutSlices {
			donutSlices = append(donutSlices, portfolio.AllocationSlice{ID: sl.ID, Value: sl.Value, WeightPct: sl.WeightPct, ColorToken: sl.ColorToken, PathD: sl.PathD})
		}
		assertBreakdownTotals(t, ccy+" assets", donutSlices, snap.TotalNetWorth)

		found := map[string]bool{}
		for _, s := range snap.CurrencyBreakdown {
			found["currency:"+s.Label] = true
		}
		for _, s := range snap.WrapperBreakdown {
			found["wrapper:"+s.Label] = true
		}
		for _, want := range []string{"currency:PLN", "currency:USD", "wrapper:STANDARD", "wrapper:IKE"} {
			if !found[want] {
				t.Errorf("%s breakdown missing %s (got %v)", ccy, want, found)
			}
		}
	}
}

func TestNetWorthNilQueriesGracefulEmpty(t *testing.T) {
	ctx := context.Background()
	hist, err := portfolio.ComputeNetWorthHistory(ctx, nil, portfolio.NetWorthOptions{})
	if err != nil || len(hist) != 0 {
		t.Fatalf("nil history = %v, %v", hist, err)
	}
	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, nil, portfolio.NetWorthOptions{ReportingCurrency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.DBAvailable || snap.HasData || !snap.TotalNetWorth.IsZero() || len(snap.TreemapTiles) != 0 {
		t.Fatalf("nil snapshot = %+v", snap)
	}
	if len(snap.Categories) != 3 {
		t.Fatalf("empty categories = %d, want 3", len(snap.Categories))
	}
	cpi, err := portfolio.LoadCPIMonthlyMap(ctx, nil)
	if err != nil || len(cpi) != 0 {
		t.Fatalf("nil cpi = %v, %v", cpi, err)
	}
}

func TestNetWorthEmptyDBSnapshot(t *testing.T) {
	mgr := newTestManager(t)
	snap, err := portfolio.ComputeNetWorthSnapshot(context.Background(), mgr.Queries(), portfolio.NetWorthOptions{AsOfDate: asOfPtr("2026-06-15")})
	if err != nil {
		t.Fatal(err)
	}
	if !snap.DBAvailable || snap.HasData || !snap.TotalNetWorth.IsZero() {
		t.Fatalf("empty snapshot = %+v", snap)
	}
}

func mustTxNet(t *testing.T, mgr *db.DBManager, in db.TransactionInput) {
	t.Helper()
	if _, err := db.CreateTransaction(context.Background(), mgr.Queries(), in); err != nil {
		t.Fatalf("CreateTransaction(%s %s): %v", in.TxType, in.TradeDate, err)
	}
}

func TestNetWorthPopulatedFreshnessAndTotals(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()

	cashAcc := mustAccount(t, mgr, db.AccountInput{Name: "mBank Oszczędnościowe", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})
	brokerAcc := mustAccount(t, mgr, db.AccountInput{Name: "XTB IKE", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "USD"})
	bondAcc := mustAccount(t, mgr, db.AccountInput{Name: "PKO Obligacje", Broker: "PKO BP", AccountType: "BOND", TaxWrapper: "STANDARD", Currency: "PLN"})

	for _, cb := range []db.CashBalanceInput{
		{AccountID: cashAcc.ID, AsOfDate: "2026-01-10", Currency: "PLN", Balance: dec("5000.00")},
		{AccountID: cashAcc.ID, AsOfDate: "2026-06-01", Currency: "PLN", Balance: dec("8000.00")},
		{AccountID: brokerAcc.ID, AsOfDate: "2026-06-01", Currency: "USD", Balance: dec("500.00")},
	} {
		if _, err := db.CreateCashBalance(ctx, mgr.Queries(), cb); err != nil {
			t.Fatal(err)
		}
	}

	isin := "IE00B4L5Y983"
	inst := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XAMS", Ticker: "IWDA", Name: "iShares Core MSCI World UCITS ETF", AssetClass: "ETF", Currency: "USD"})
	mustTx(t, mgr, db.TransactionInput{AccountID: brokerAcc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-01-10", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000.00"), Currency: "USD"})
	if _, err := db.CreateManualPrice(ctx, mgr.Queries(), db.ManualPriceInput{InstrumentID: inst.ID, PriceDate: "2026-06-14", Price: dec("120.00"), Currency: "USD"}); err != nil {
		t.Fatal(err)
	}
	seedFXRate(t, mgr, "2026-01-02", "USD", 4_000_000)
	seedFXRate(t, mgr, "2026-06-15", "USD", 4_000_000)
	seedMarketPrice(t, mgr, inst.ID, "2026-01-10", 100_000_000, "USD")
	seedMarketPrice(t, mgr, inst.ID, "2026-06-14", 100_000_000, "USD")

	tosID, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "TOS0129", SeriesType: bonds.SeriesTOS,
		PurchaseDate: date("2026-01-10"), Quantity: 100, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 595, EarlyRedemptionFeeMinor: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	edoID, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "EDO0135", SeriesType: bonds.SeriesEDO,
		PurchaseDate: date("2025-01-10"), Quantity: 50, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 660, MarginBps: 200, EarlyRedemptionFeeMinor: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.DB().ExecContext(ctx,
		"INSERT INTO etl_runs (job_type, status, trigger_source, started_at, finished_at) VALUES ('ALL', 'succeeded', 'UI', '2026-06-15T08:00:00Z', '2026-06-15T08:02:10Z')"); err != nil {
		t.Fatal(err)
	}

	asOf := date("2026-06-15")
	snapPLN, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	if !snapPLN.HasData || !snapPLN.DBAvailable {
		t.Fatalf("snap = %+v", snapPLN)
	}
	decEq(t, "cash PLN", snapPLN.CashTotal, "10000.00")
	decEq(t, "investments PLN", snapPLN.InvestmentsTotal, "4800.00")

	lots, err := bonds.ListBondLots(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	cpiMap, err := bonds.GetCPIMap(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	expBonds := dec("0")
	for _, lot := range lots {
		v := bonds.ValuateBondLotWithOptions(lot, asOf, bonds.ValuateOptions{CPIMonthly: cpiMap, IncludeMaturityProjection: false})
		expBonds = expBonds.Add(money.ScaledIntToDecimal(v.EarlyRedemptionNetValueMinor, money.ScaleMinor))
	}
	expBonds = money.RoundHalfUp(expBonds, 2)
	decEq(t, "bonds PLN", snapPLN.BondsTotal, expBonds.String())
	decEq(t, "total PLN", snapPLN.TotalNetWorth, snapPLN.CashTotal.Add(snapPLN.InvestmentsTotal).Add(snapPLN.BondsTotal).String())

	if snapPLN.Freshness.LatestMarketPriceDate == nil || snapPLN.Freshness.LatestMarketPriceDate.Format("2006-01-02") != "2026-06-14" {
		t.Errorf("latest market price = %v, want 2026-06-14", snapPLN.Freshness.LatestMarketPriceDate)
	}
	if snapPLN.Freshness.LatestFXRateDate == nil || snapPLN.Freshness.LatestFXRateDate.Format("2006-01-02") != "2026-06-15" {
		t.Errorf("latest fx = %v, want 2026-06-15", snapPLN.Freshness.LatestFXRateDate)
	}
	if strVal(snapPLN.Freshness.LatestETLStatus) != "succeeded" || strVal(snapPLN.Freshness.LatestETLJobType) != "ALL" || strVal(snapPLN.Freshness.LatestETLFinishedAt) != "2026-06-15T08:02:10Z" {
		t.Errorf("etl freshness = %v/%v/%v", strVal(snapPLN.Freshness.LatestETLFinishedAt), strVal(snapPLN.Freshness.LatestETLStatus), strVal(snapPLN.Freshness.LatestETLJobType))
	}
	if snapPLN.Freshness.MissingCPILotsCount != 1 {
		t.Errorf("missing CPI lots = %d, want 1 (EDO Year 2)", snapPLN.Freshness.MissingCPILotsCount)
	}
	if snapPLN.DeltaAmount == nil || snapPLN.DeltaPct == nil || snapPLN.DeltaReferenceDate == nil || !snapPLN.DeltaReferenceDate.Before(asOf) {
		t.Errorf("delta not populated: %v %v %v", snapPLN.DeltaAmount, snapPLN.DeltaPct, snapPLN.DeltaReferenceDate)
	}

	hrefs := map[string]bool{}
	for _, tile := range snapPLN.TreemapTiles {
		hrefs[tile.Href] = true
	}
	for _, want := range []string{"/cash-balances", "/bonds/" + itoa64(tosID), "/bonds/" + itoa64(edoID)} {
		if !hrefs[want] {
			t.Errorf("missing href %q in %v", want, hrefs)
		}
	}

	snapUSD, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "USD", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "cash USD", snapUSD.CashTotal, "2500.00")
	decEq(t, "investments USD", snapUSD.InvestmentsTotal, "1200.00")

	history, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	if len(history) < 5 || history[len(history)-1].Date.Format("2006-01-02") != "2026-06-15" {
		t.Fatalf("history len/last = %d / %v", len(history), history[len(history)-1].Date)
	}
	for i := 1; i < len(history); i++ {
		if !history[i].Date.After(history[i-1].Date) {
			t.Fatalf("history not strictly increasing at %d", i)
		}
	}
	for _, pt := range history {
		if !pt.Total.Equal(pt.Cash.Add(pt.Investments).Add(pt.Bonds)) {
			t.Errorf("history %v total != pillars", pt.Date)
			break
		}
	}
	decEq(t, "history last total = snapshot", history[len(history)-1].Total, snapPLN.TotalNetWorth.String())
}

func netDec(s string) *decimal.Decimal { d := dec(s); return &d }

func TestNetWorthDerivedCashPreventsRebalancingDip(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, mgr, db.AccountInput{Name: "BOSSA IKE", Broker: "DM BOŚ", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	aISIN := "PLPKO0000016"
	stockA := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &aISIN, ExchangeMIC: "XWAR", Ticker: "PKO", Name: "PKO BP", AssetClass: "EQUITY", Currency: "PLN"})
	bISIN := "PLKGHM000017"
	stockB := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &bISIN, ExchangeMIC: "XWAR", Ticker: "KGH", Name: "KGHM", AssetClass: "EQUITY", Currency: "PLN"})

	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2026-03-01", GrossAmount: dec("10000.00"), NetAmount: netDec("10000.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &stockA.ID, TxType: "BUY", TradeDate: "2026-03-02", Quantity: dec("100"), Price: dec("100.00"), GrossAmount: dec("10000.00"), NetAmount: netDec("-10000.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &stockA.ID, TxType: "SELL", TradeDate: "2026-03-10", Quantity: dec("100"), Price: dec("120.00"), GrossAmount: dec("12000.00"), NetAmount: netDec("12000.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &stockB.ID, TxType: "BUY", TradeDate: "2026-03-12", Quantity: dec("60"), Price: dec("200.00"), GrossAmount: dec("12000.00"), NetAmount: netDec("-12000.00"), Currency: "PLN"})

	seedMarketPrice(t, mgr, stockA.ID, "2026-03-02", 100_000_000, "PLN")
	seedMarketPrice(t, mgr, stockA.ID, "2026-03-09", 120_000_000, "PLN")
	seedMarketPrice(t, mgr, stockB.ID, "2026-03-12", 200_000_000, "PLN")

	asOf := date("2026-03-15")
	history, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	byDate := map[string]portfolio.NetWorthHistoryPoint{}
	for _, pt := range history {
		byDate[pt.Date.Format("2006-01-02")] = pt
	}
	check := func(d string, cash, inv, total, cost string) {
		pt, ok := byDate[d]
		if !ok {
			t.Fatalf("missing history point %s (have %v)", d, keysOf(byDate))
		}
		decEq(t, d+" cash", pt.Cash, cash)
		decEq(t, d+" investments", pt.Investments, inv)
		decEq(t, d+" total", pt.Total, total)
		decEq(t, d+" cost_basis", pt.CostBasis, cost)
	}
	check("2026-03-01", "10000.00", "0.00", "10000.00", "10000.00")
	check("2026-03-02", "0.00", "10000.00", "10000.00", "10000.00")
	check("2026-03-09", "0.00", "12000.00", "12000.00", "10000.00")
	check("2026-03-10", "12000.00", "0.00", "12000.00", "12000.00")
	check("2026-03-11", "12000.00", "0.00", "12000.00", "12000.00")
	check("2026-03-12", "0.00", "12000.00", "12000.00", "12000.00")

	day11 := date("2026-03-11")
	snap11, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &day11})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "day11 cash", snap11.CashTotal, "12000.00")
	decEq(t, "day11 total", snap11.TotalNetWorth, "12000.00")
	if len(snap11.TreemapTiles) != 1 || snap11.TreemapTiles[0].ID != "cash-total" || snap11.TreemapTiles[0].Subtitle != "BOSSA IKE (PLN)" {
		t.Fatalf("day11 tiles = %+v", snap11.TreemapTiles)
	}
}

func keysOf(m map[string]portfolio.NetWorthHistoryPoint) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestNetWorthDerivedCashMulticurrencyAndManualOverride(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, mgr, db.AccountInput{Name: "BOSSA Multi", Broker: "DM BOŚ", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	fxRate := dec("4.50")

	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2026-04-01", GrossAmount: dec("1000.00"), NetAmount: netDec("1000.00"), Currency: "EUR"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "FX_OUT", TradeDate: "2026-04-05", GrossAmount: dec("-400.00"), NetAmount: netDec("-400.00"), Currency: "EUR", FxRate: &fxRate})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "FX_IN", TradeDate: "2026-04-05", GrossAmount: dec("1800.00"), NetAmount: netDec("1800.00"), Currency: "PLN", FxRate: &fxRate})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DIVIDEND", TradeDate: "2026-04-10", GrossAmount: dec("100.00"), NetAmount: netDec("100.00"), Currency: "EUR"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "TAX", TradeDate: "2026-04-10", Tax: dec("15.00"), NetAmount: netDec("-15.00"), Currency: "EUR"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "FEE", TradeDate: "2026-04-12", Fee: dec("5.00"), NetAmount: netDec("-5.00"), Currency: "EUR"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "INTEREST", TradeDate: "2026-04-15", GrossAmount: dec("20.00"), NetAmount: netDec("20.00"), Currency: "EUR"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "WITHDRAWAL", TradeDate: "2026-04-16", GrossAmount: dec("300.00"), NetAmount: netDec("-300.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "ADJUSTMENT", TradeDate: "2026-04-17", GrossAmount: dec("50.00"), NetAmount: netDec("50.00"), Currency: "PLN"})
	seedFXRate(t, mgr, "2026-04-01", "EUR", 4_500_000)
	seedFXRate(t, mgr, "2026-04-01", "USD", 4_000_000)

	asOf := date("2026-04-20")
	snapPLN, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "multi cash PLN", snapPLN.CashTotal, "4700.00")
	decEq(t, "multi total PLN", snapPLN.TotalNetWorth, "4700.00")
	if len(snapPLN.TreemapTiles) != 1 || snapPLN.TreemapTiles[0].Subtitle != "EUR, PLN" {
		t.Fatalf("multi tiles = %+v", snapPLN.TreemapTiles)
	}
	snapUSD, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "USD", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "multi cash USD", snapUSD.CashTotal, "1175.00")

	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{AccountID: acc.ID, AsOfDate: "2026-04-18", Currency: "PLN", Balance: dec("2500.00")}); err != nil {
		t.Fatal(err)
	}
	snapOverride, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}

	decEq(t, "override cash PLN", snapOverride.CashTotal, "5650.00")
}

func TestNetWorthBuyOnlyBrokerageNoNegativeCash(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, mgr, db.AccountInput{Name: "Manual Brokerage", Broker: "Manual", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	isin := "PLTEST000099"
	inst := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XWAR", Ticker: "ABC", Name: "ABC Corp", AssetClass: "EQUITY", Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-02-01", Quantity: dec("10"), Price: dec("100.00"), GrossAmount: dec("1000.00"), Fee: dec("10.00"), NetAmount: netDec("1000.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-02-05", Quantity: dec("5"), Price: dec("100.00"), GrossAmount: dec("500.00"), NetAmount: netDec("-500.00"), Currency: "PLN"})
	seedMarketPrice(t, mgr, inst.ID, "2026-02-10", 100_000_000, "PLN")

	asOf := date("2026-02-10")
	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "buy-only cash", snap.CashTotal, "0.00")
	decEq(t, "buy-only investments", snap.InvestmentsTotal, "1500.00")
	decEq(t, "buy-only total", snap.TotalNetWorth, "1500.00")
}

func TestNetWorthWholePortfolioTWRDepositWithdrawal(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, mgr, db.AccountInput{Name: "BOSSA IKE", Broker: "DM BOŚ", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	isin := "PLPKO0000016"
	stock := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XWAR", Ticker: "PKO", Name: "PKO BP", AssetClass: "EQUITY", Currency: "PLN"})

	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2025-01-01", GrossAmount: dec("10000.00"), NetAmount: netDec("10000.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &stock.ID, TxType: "BUY", TradeDate: "2025-01-02", Quantity: dec("100"), Price: dec("100.00"), GrossAmount: dec("10000.00"), NetAmount: netDec("-10000.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2025-07-01", GrossAmount: dec("6000.00"), NetAmount: netDec("6000.00"), Currency: "PLN"})
	mustTxNet(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "WITHDRAWAL", TradeDate: "2025-12-01", GrossAmount: dec("4000.00"), NetAmount: netDec("-4000.00"), Currency: "PLN"})
	seedMarketPrice(t, mgr, stock.ID, "2025-01-02", 100_000_000, "PLN")
	seedMarketPrice(t, mgr, stock.ID, "2026-01-01", 120_000_000, "PLN")
	seedFXRate(t, mgr, "2025-01-01", "USD", 4_000_000)
	seedFXRate(t, mgr, "2026-01-01", "USD", 4_000_000)

	asOf := date("2026-01-01")
	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "whole total PLN", snap.TotalNetWorth, "14000.00")
	decPtrEq(t, "whole TWR PLN", snap.TWR, "0.166667")
	decPtrEq(t, "whole CAGR PLN", snap.CAGR, "0.166667")

	snapUSD, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "USD", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decPtrEq(t, "whole TWR USD", snapUSD.TWR, "0.166667")
	decPtrEq(t, "whole CAGR USD", snapUSD.CAGR, "0.166667")
}

func TestNetWorthWholePortfolioTWRManualCashAndBonds(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	cashAcc := mustAccount(t, mgr, db.AccountInput{Name: "mBank", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})
	bondAcc := mustAccount(t, mgr, db.AccountInput{Name: "PKO Obligacje", Broker: "PKO BP", AccountType: "BOND", TaxWrapper: "STANDARD", Currency: "PLN"})

	for _, cb := range []db.CashBalanceInput{
		{AccountID: cashAcc.ID, AsOfDate: "2025-01-01", Currency: "PLN", Balance: dec("9000.00")},
		{AccountID: cashAcc.ID, AsOfDate: "2025-03-01", Currency: "PLN", Balance: dec("12000.00")},
	} {
		if _, err := db.CreateCashBalance(ctx, mgr.Queries(), cb); err != nil {
			t.Fatal(err)
		}
	}
	lotID, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "OTS0126", SeriesType: bonds.SeriesOTS,
		PurchaseDate: date("2025-02-01"), Quantity: 10, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	payout := int64(105_000)
	if _, err := bonds.CreateBondRedemption(ctx, mgr.Queries(), bonds.BondRedemptionInput{
		LotID: lotID, RedemptionDate: date("2025-04-01"), RedemptionType: bonds.RedemptionEarly,
		Quantity: 10, PayoutNetMinor: &payout,
	}); err != nil {
		t.Fatal(err)
	}

	asOf := date("2026-01-01")
	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "whole total (bonds redeemed)", snap.TotalNetWorth, "12000.00")
	decEq(t, "whole bonds total", snap.BondsTotal, "0.00")
	decPtrEq(t, "whole TWR bonds", snap.TWR, "0.003846")

	decPtrEq(t, "whole CAGR bonds", snap.CAGR, "0.003846")
}

func TestNetWorthWholePortfolioPerformanceDegenerate(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	asOf := date("2026-01-01")
	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	if snap.TWR != nil || snap.CAGR != nil {
		t.Fatalf("empty: twr=%v cagr=%v, want nil/nil", snap.TWR, snap.CAGR)
	}

	acc := mustAccount(t, mgr, db.AccountInput{Name: "mBank", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})
	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{AccountID: acc.ID, AsOfDate: "2026-01-01", Currency: "PLN", Balance: dec("5000.00")}); err != nil {
		t.Fatal(err)
	}
	snap, err = portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decPtrEq(t, "single-snapshot TWR", snap.TWR, "0.000000")
	if snap.CAGR != nil {
		t.Fatalf("single snapshot cagr=%v, want nil", snap.CAGR)
	}
}

func TestNetWorthWholePortfolioTWRBuyOnlyBrokerage(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	cashAcc := mustAccount(t, mgr, db.AccountInput{Name: "mBank", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})
	brokerAcc := mustAccount(t, mgr, db.AccountInput{Name: "BuyOnly", Broker: "Manual", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	isin := "PLTEST000099"
	inst := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XWAR", Ticker: "ABC", Name: "ABC Corp", AssetClass: "EQUITY", Currency: "PLN"})

	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{AccountID: cashAcc.ID, AsOfDate: "2025-01-01", Currency: "PLN", Balance: dec("9000.00")}); err != nil {
		t.Fatal(err)
	}
	mustTxNet(t, mgr, db.TransactionInput{AccountID: brokerAcc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2025-02-01", Quantity: dec("10"), Price: dec("100.00"), GrossAmount: dec("1000.00"), NetAmount: netDec("-1000.00"), Currency: "PLN"})
	seedMarketPrice(t, mgr, inst.ID, "2025-02-01", 100_000_000, "PLN")
	seedMarketPrice(t, mgr, inst.ID, "2026-01-01", 100_000_000, "PLN")

	asOf := date("2026-01-01")
	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "buy-only total", snap.TotalNetWorth, "10000.00")
	decEq(t, "buy-only cash", snap.CashTotal, "9000.00")
	decEq(t, "buy-only investments", snap.InvestmentsTotal, "1000.00")
	decPtrEq(t, "buy-only TWR", snap.TWR, "0.000000")
	decPtrEq(t, "buy-only CAGR", snap.CAGR, "0.000000")
}

func TestNetWorthWholePortfolioTWRManualOverrideBrokerage(t *testing.T) {
	run := func(t *testing.T, loweredSnapshot bool) *portfolio.NetWorthSnapshot {
		mgr := newTestManager(t)
		ctx := context.Background()
		brokerAcc := mustAccount(t, mgr, db.AccountInput{Name: "XTB IKE", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
		isin := "IE00B4L5Y983"
		inst := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XAMS", Ticker: "IWDA", Name: "iShares Core MSCI World", AssetClass: "ETF", Currency: "PLN"})

		if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{AccountID: brokerAcc.ID, AsOfDate: "2025-01-01", Currency: "PLN", Balance: dec("9000.00")}); err != nil {
			t.Fatal(err)
		}
		if loweredSnapshot {
			if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{AccountID: brokerAcc.ID, AsOfDate: "2025-02-01", Currency: "PLN", Balance: dec("8000.00")}); err != nil {
				t.Fatal(err)
			}
		}
		mustTxNet(t, mgr, db.TransactionInput{AccountID: brokerAcc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2025-02-01", Quantity: dec("10"), Price: dec("100.00"), GrossAmount: dec("1000.00"), NetAmount: netDec("-1000.00"), Currency: "PLN"})
		seedMarketPrice(t, mgr, inst.ID, "2025-02-01", 100_000_000, "PLN")
		seedMarketPrice(t, mgr, inst.ID, "2026-01-01", 120_000_000, "PLN")

		asOf := date("2026-01-01")
		snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}

	t.Run("snapshot unchanged", func(t *testing.T) {
		snap := run(t, false)
		decEq(t, "override total", snap.TotalNetWorth, "10200.00")
		decPtrEq(t, "override TWR", snap.TWR, "0.020000")
		decPtrEq(t, "override CAGR", snap.CAGR, "0.020000")
	})
	t.Run("same-day snapshot lowered by buy amount", func(t *testing.T) {
		snap := run(t, true)
		decEq(t, "lowered total", snap.TotalNetWorth, "9200.00")
		decEq(t, "lowered cash", snap.CashTotal, "8000.00")
		decEq(t, "lowered investments", snap.InvestmentsTotal, "1200.00")

		decPtrEq(t, "lowered TWR", snap.TWR, "0.022222")
		decPtrEq(t, "lowered CAGR", snap.CAGR, "0.022222")
	})
}

func TestNetWorthWholePortfolioTWRBondRedemptionAtMaturityNoPayout(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	cashAcc := mustAccount(t, mgr, db.AccountInput{Name: "mBank", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})
	bondAcc := mustAccount(t, mgr, db.AccountInput{Name: "PKO Obligacje", Broker: "PKO BP", AccountType: "BOND", TaxWrapper: "STANDARD", Currency: "PLN"})

	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{AccountID: cashAcc.ID, AsOfDate: "2025-01-01", Currency: "PLN", Balance: dec("9000.00")}); err != nil {
		t.Fatal(err)
	}
	lotID, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "OTS0125", SeriesType: bonds.SeriesOTS,
		PurchaseDate: date("2025-01-01"), Quantity: 10, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 3650, EarlyRedemptionFeeMinor: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, qty := range []int64{4, 6} {
		if _, err := bonds.CreateBondRedemption(ctx, mgr.Queries(), bonds.BondRedemptionInput{
			LotID: lotID, RedemptionDate: date("2025-04-01"), RedemptionType: bonds.RedemptionMaturity,
			Quantity: qty,
		}); err != nil {
			t.Fatal(err)
		}
	}

	asOf := date("2026-01-01")
	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatal(err)
	}
	decEq(t, "maturity-redemption total", snap.TotalNetWorth, "9000.00")
	decEq(t, "maturity-redemption bonds", snap.BondsTotal, "0.00")
	decPtrEq(t, "maturity-redemption TWR", snap.TWR, "0.007290")
	decPtrEq(t, "maturity-redemption CAGR", snap.CAGR, "0.007290")
}

func TestNetWorthTreemap1MHeatmapReturnsAndCacheHit(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	asOf := date("2026-06-15")
	refDate := asOf.AddDate(0, 0, -30)

	broker := mustAccount(t, mgr, db.AccountInput{Name: "XTB", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD"})
	bondAcc := mustAccount(t, mgr, db.AccountInput{Name: "PKO", Broker: "PKO BP", AccountType: "BOND", TaxWrapper: "STANDARD", Currency: "PLN"})
	cashAcc := mustAccount(t, mgr, db.AccountInput{Name: "mBank", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})

	instSplit := mustInstrument(t, mgr, db.InstrumentInput{Ticker: "NVDA", Name: "Nvidia", AssetClass: "EQUITY", ExchangeMIC: "XNAS", Currency: "USD"})
	instRecent := mustInstrument(t, mgr, db.InstrumentInput{Ticker: "NEWIPO", Name: "NewCo", AssetClass: "EQUITY", ExchangeMIC: "XWAR", Currency: "PLN"})

	if _, err := db.CreateTransaction(ctx, mgr.Queries(), db.TransactionInput{
		AccountID: broker.ID, InstrumentID: &instSplit.ID, TradeDate: "2026-05-01",
		TxType: "BUY", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"),
		Currency: "USD",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTransaction(ctx, mgr.Queries(), db.TransactionInput{
		AccountID: broker.ID, InstrumentID: &instSplit.ID, TradeDate: "2026-06-10",
		TxType: "BUY", Quantity: dec("10"), Price: dec("55"), GrossAmount: dec("550"),
		Currency: "USD",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTransaction(ctx, mgr.Queries(), db.TransactionInput{
		AccountID: broker.ID, InstrumentID: &instRecent.ID, TradeDate: "2026-06-05",
		TxType: "BUY", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"),
		Currency: "PLN",
	}); err != nil {
		t.Fatal(err)
	}

	seedSplit(t, mgr, instSplit.ID, "2026-06-01", 2_000_000)
	seedMarketPrice(t, mgr, instSplit.ID, "2026-05-15", 100_000_000, "USD")
	seedMarketPrice(t, mgr, instSplit.ID, "2026-06-15", 55_000_000, "USD")
	seedMarketPrice(t, mgr, instRecent.ID, "2026-06-05", 100_000_000, "PLN")
	seedMarketPrice(t, mgr, instRecent.ID, "2026-06-15", 120_000_000, "PLN")
	seedFXRate(t, mgr, "2026-05-16", "USD", 4_000_000)
	seedFXRate(t, mgr, "2026-06-15", "USD", 4_000_000)

	if _, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "TOS0129", SeriesType: bonds.SeriesTOS,
		PurchaseDate: date("2026-01-01"), Quantity: 10, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 600, EarlyRedemptionFeeMinor: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "TOS0629", SeriesType: bonds.SeriesTOS,
		PurchaseDate: date("2026-06-05"), Quantity: 50, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 600, EarlyRedemptionFeeMinor: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "OTS0626", SeriesType: bonds.SeriesOTS,
		PurchaseDate: date("2026-06-05"), Quantity: 10, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 500, EarlyRedemptionFeeMinor: 50,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{
		AccountID: cashAcc.ID, AsOfDate: "2026-05-01", Currency: "PLN", Balance: dec("500.00"),
	}); err != nil {
		t.Fatal(err)
	}

	preReport, preSeries, err := portfolio.ComputeReportAndSeries(ctx, mgr.Queries(), portfolio.ReportOptions{
		ReportingCurrency: "PLN", AsOfDate: &asOf,
	})
	if err != nil {
		t.Fatal(err)
	}
	snapFresh, _, _, _, err := portfolio.ComputeNetWorthSnapshotAndHistoryReport(ctx, mgr.Queries(), portfolio.NetWorthOptions{
		ReportingCurrency: "PLN", AsOfDate: &asOf,
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapCached, _, _, _, err := portfolio.ComputeNetWorthSnapshotAndHistoryReport(ctx, mgr.Queries(), portfolio.NetWorthOptions{
		ReportingCurrency: "PLN", AsOfDate: &asOf,
	}, preReport, preSeries)
	if err != nil {
		t.Fatal(err)
	}

	for name, snap := range map[string]*portfolio.NetWorthSnapshot{"fresh": snapFresh, "cached": snapCached} {
		byID := map[string]portfolio.TreemapTile{}
		for _, tile := range snap.TreemapTiles {
			byID[tile.ID] = tile
		}
		nvda := byID["inv-"+itoa64(instSplit.ID)]
		decPtrEq(t, name+" NVDA split-adj 1M%", nvda.Change1MPct, "10.00")
		if nvda.HeatmapTier != portfolio.HeatmapTierPos3 {
			t.Errorf("%s NVDA tier = %q, want %q", name, nvda.HeatmapTier, portfolio.HeatmapTierPos3)
		}
		if nvda.ColorToken == "" {
			t.Errorf("%s NVDA missing pillar ColorToken", name)
		}

		newIPO := byID["inv-"+itoa64(instRecent.ID)]
		if newIPO.Change1MPct != nil || newIPO.HeatmapTier != portfolio.HeatmapTierNeutral {
			t.Errorf("%s NEWIPO = (%v, %q), want (nil, neutral)", name, newIPO.Change1MPct, newIPO.HeatmapTier)
		}

		tos := byID["bond-series-TOS"]
		if tos.Change1MPct == nil || !tos.Change1MPct.GreaterThan(decimal.Zero) || tos.Change1MPct.GreaterThan(dec("2.00")) {
			t.Errorf("%s TOS flow-free 1M%% = %v, want small positive accrual <= 2%%", name, tos.Change1MPct)
		}

		ots := byID["bond-series-OTS"]
		if ots.Change1MPct != nil || ots.HeatmapTier != portfolio.HeatmapTierNeutral {
			t.Errorf("%s OTS (new lot only) = (%v, %q), want (nil, neutral)", name, ots.Change1MPct, ots.HeatmapTier)
		}

		cash := byID["cash-total"]
		if cash.Change1MPct != nil || cash.HeatmapTier != portfolio.HeatmapTierNeutral {
			t.Errorf("%s cash = (%v, %q), want (nil, neutral)", name, cash.Change1MPct, cash.HeatmapTier)
		}

		if len(snap.DonutSlices) != len(snap.TreemapTiles) {
			t.Fatalf("%s donut slices = %d, tiles = %d", name, len(snap.DonutSlices), len(snap.TreemapTiles))
		}
		_ = refDate
	}
}
