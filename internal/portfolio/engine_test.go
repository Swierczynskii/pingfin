package portfolio_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/db"
	"pingfin/internal/portfolio"
)

func dec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

func mustDec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("decimal %q: %v", s, err)
	}
	return d
}

func date(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func decEq(t *testing.T, label string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(mustDec(t, want)) {
		t.Errorf("%s = %s, want %s", label, got.String(), want)
	}
}

func decPtrEq(t *testing.T, label string, got *decimal.Decimal, want string) {
	t.Helper()
	if got == nil {
		t.Errorf("%s = nil, want %s", label, want)
		return
	}
	decEq(t, label, *got, want)
}

func newTestManager(t *testing.T) *db.DBManager {
	t.Helper()
	mgr, _, err := db.OpenInitialized(filepath.Join(t.TempDir(), "pingfin.db"))
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func seedMarketPrice(t *testing.T, mgr *db.DBManager, instrumentID int64, priceDate string, closeMicros int64, currency string) {
	t.Helper()
	_, err := mgr.DB().ExecContext(context.Background(),
		"INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, ?, ?, ?, 'YFINANCE')",
		instrumentID, priceDate, closeMicros, currency)
	if err != nil {
		t.Fatalf("seed market price: %v", err)
	}
}

func seedFXRate(t *testing.T, mgr *db.DBManager, rateDate, currency string, rateE6 int64) {
	t.Helper()
	_, err := mgr.DB().ExecContext(context.Background(),
		"INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source) VALUES (?, ?, ?, '001/A/NBP', 'NBP')",
		rateDate, currency, rateE6)
	if err != nil {
		t.Fatalf("seed fx rate: %v", err)
	}
}

func seedSplit(t *testing.T, mgr *db.DBManager, instrumentID int64, splitDate string, ratioE6 int64) {
	t.Helper()
	_, err := mgr.DB().ExecContext(context.Background(),
		"INSERT INTO market_splits (instrument_id, split_date, ratio_e6, source) VALUES (?, ?, ?, 'YFINANCE')",
		instrumentID, splitDate, ratioE6)
	if err != nil {
		t.Fatalf("seed split: %v", err)
	}
}

func mustAccount(t *testing.T, mgr *db.DBManager, in db.AccountInput) db.Account {
	t.Helper()
	acc, err := db.CreateAccount(context.Background(), mgr.Queries(), in)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	return *acc
}

func mustInstrument(t *testing.T, mgr *db.DBManager, in db.InstrumentInput) db.Instrument {
	t.Helper()
	inst, err := db.CreateInstrument(context.Background(), mgr.Queries(), in)
	if err != nil {
		t.Fatalf("CreateInstrument: %v", err)
	}
	return *inst
}

func mustTx(t *testing.T, mgr *db.DBManager, in db.TransactionInput) {
	t.Helper()
	if _, err := db.CreateTransaction(context.Background(), mgr.Queries(), in); err != nil {
		t.Fatalf("CreateTransaction(%s): %v", in.TxType, err)
	}
}

func asOfPtr(s string) *time.Time {
	d := date(s)
	return &d
}

// --- Pure performance math (port of test_investments.py) -------------------

func TestXIRRHandVerifiedCases(t *testing.T) {
	rate := portfolio.CalculateXIRR([]portfolio.CashFlow{
		{Date: date("2025-01-01"), Amount: dec("-1000")},
		{Date: date("2026-01-01"), Amount: dec("1100")},
	}, 100, 1e-9)
	if rate == nil || rate.Sub(dec("0.10")).Abs().GreaterThan(dec("0.0001")) {
		t.Errorf("10%% xirr = %v, want ~0.10", rate)
	}

	neg := portfolio.CalculateXIRR([]portfolio.CashFlow{
		{Date: date("2025-01-01"), Amount: dec("-1000")},
		{Date: date("2026-01-01"), Amount: dec("800")},
	}, 100, 1e-9)
	if neg == nil || neg.Sub(dec("-0.20")).Abs().GreaterThan(dec("0.0001")) {
		t.Errorf("-20%% xirr = %v, want ~-0.20", neg)
	}

	multi := portfolio.CalculateXIRR([]portfolio.CashFlow{
		{Date: date("2025-01-01"), Amount: dec("-1000")},
		{Date: date("2025-07-03"), Amount: dec("-1000")},
		{Date: date("2026-01-01"), Amount: dec("2148.67")},
	}, 100, 1e-9)
	if multi == nil || multi.Sub(dec("0.10")).Abs().GreaterThan(dec("0.0005")) {
		t.Errorf("multi xirr = %v, want ~0.10", multi)
	}

	if got := portfolio.CalculateXIRR(nil, 100, 1e-9); got != nil {
		t.Errorf("empty xirr = %v, want nil", got)
	}
	if got := portfolio.CalculateXIRR([]portfolio.CashFlow{{Date: date("2025-01-01"), Amount: dec("-1000")}}, 100, 1e-9); got != nil {
		t.Errorf("single xirr = %v, want nil", got)
	}
	if got := portfolio.CalculateXIRR([]portfolio.CashFlow{
		{Date: date("2025-01-01"), Amount: dec("-1000")},
		{Date: date("2025-01-01"), Amount: dec("1100")},
	}, 100, 1e-9); got != nil {
		t.Errorf("same-date xirr = %v, want nil", got)
	}
	if got := portfolio.CalculateXIRR([]portfolio.CashFlow{
		{Date: date("2025-01-01"), Amount: dec("-1000")},
		{Date: date("2026-01-01"), Amount: dec("-500")},
	}, 100, 1e-9); got != nil {
		t.Errorf("all-negative xirr = %v, want nil", got)
	}
}

func TestCAGRHandVerifiedCases(t *testing.T) {
	cagr := portfolio.CalculateCAGR(dec("100"), dec("121"), date("2025-01-01"), date("2027-01-01"))
	decPtrEq(t, "cagr", cagr, "0.100000")
	if got := portfolio.CalculateCAGR(dec("0"), dec("100"), date("2025-01-01"), date("2026-01-01")); got != nil {
		t.Errorf("zero-start cagr = %v, want nil", got)
	}
	if got := portfolio.CalculateCAGR(dec("100"), dec("0"), date("2025-01-01"), date("2026-01-01")); got != nil {
		t.Errorf("zero-end cagr = %v, want nil", got)
	}
	if got := portfolio.CalculateCAGR(dec("100"), dec("110"), date("2025-01-01"), date("2025-01-01")); got != nil {
		t.Errorf("same-date cagr = %v, want nil", got)
	}
}

func TestTWRChainingAcrossExternalCashFlows(t *testing.T) {
	twr := portfolio.CalculateTWR([]portfolio.TwrPeriod{
		{Date: date("2025-01-01"), EndingValue: dec("1000"), NetCashFlow: dec("1000")},
		{Date: date("2025-07-01"), EndingValue: dec("6100"), NetCashFlow: dec("5000")},
		{Date: date("2026-01-01"), EndingValue: dec("6710"), NetCashFlow: dec("0")},
	})
	decPtrEq(t, "twr", twr, "0.210000")

	twrDiv := portfolio.CalculateTWR([]portfolio.TwrPeriod{
		{Date: date("2025-01-01"), EndingValue: dec("1000"), NetCashFlow: dec("1000")},
		{Date: date("2025-12-31"), EndingValue: dec("1000"), NetCashFlow: dec("-50")},
	})
	decPtrEq(t, "twr_div", twrDiv, "0.050000")

	if got := portfolio.CalculateTWR(nil); got != nil {
		t.Errorf("empty twr = %v, want nil", got)
	}
}

// --- FIFO / dividends / fees ----------------------------------------------

func seedFIFO(t *testing.T) (*db.DBManager, db.Instrument) {
	t.Helper()
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "BOSSA IKE", Broker: "BOSSA", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	isin := "IE00BK5BQT80"
	etf := mustInstrument(t, mgr, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XWAR", Ticker: "VWCE", Name: "Vanguard FTSE All-World", AssetClass: "ETF", Currency: "PLN"})

	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf.ID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Fee: dec("10"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf.ID, TxType: "BUY", TradeDate: "2025-03-10", Quantity: dec("10"), Price: dec("120"), GrossAmount: dec("1200"), Fee: dec("10"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf.ID, TxType: "SELL", TradeDate: "2025-06-10", Quantity: dec("15"), Price: dec("140"), GrossAmount: dec("2100"), Fee: dec("15"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf.ID, TxType: "DIVIDEND", TradeDate: "2025-07-01", GrossAmount: dec("100"), Tax: dec("19"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf.ID, TxType: "DIVIDEND_REVERSAL", TradeDate: "2025-07-05", GrossAmount: dec("20"), Tax: dec("4"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf.ID, TxType: "FEE", TradeDate: "2025-08-01", Fee: dec("5"), Currency: "PLN"})

	seedMarketPrice(t, mgr, etf.ID, "2025-12-31", 150_000_000, "PLN")
	return mgr, etf
}

func TestFIFOMultipleBuysPartialSellDividendsReversalsAndFees(t *testing.T) {
	mgr, etf := seedFIFO(t)
	ctx := context.Background()
	opts := portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")}

	report, err := portfolio.ComputeReport(ctx, mgr.Queries(), opts)
	if err != nil {
		t.Fatalf("ComputeReport: %v", err)
	}
	if len(report.Positions) != 1 {
		t.Fatalf("positions = %d, want 1", len(report.Positions))
	}
	pos := report.Positions[0]
	decEq(t, "quantity", pos.Quantity, "5")
	decEq(t, "cost_basis", pos.CostBasis, "605.00")
	decEq(t, "avg_unit_cost", pos.AvgUnitCost, "121.00")
	decEq(t, "market_value", pos.MarketValue, "750.00")
	decEq(t, "unrealized_gain", pos.UnrealizedGain, "145.00")
	decEq(t, "realized_gain", pos.RealizedGain, "470.00")
	decEq(t, "dividends_net", pos.DividendsNet, "65.00")
	decEq(t, "fees", pos.Fees, "40.00")
	if pos.PriceSource != portfolio.PriceSourceYFinance {
		t.Errorf("price_source = %q, want YFINANCE", pos.PriceSource)
	}
	if pos.IsManualPrice {
		t.Error("is_manual_price = true, want false")
	}
	decEq(t, "total_return", report.Summary.TotalReturn, "675.00")

	detail, err := portfolio.GetPositionDetail(ctx, mgr.Queries(), etf.ID, opts)
	if err != nil {
		t.Fatalf("GetPositionDetail: %v", err)
	}
	if detail == nil {
		t.Fatal("detail = nil")
	}
	if len(detail.OpenLots) != 1 {
		t.Fatalf("open lots = %d, want 1", len(detail.OpenLots))
	}
	lot := detail.OpenLots[0]
	if !lot.TradeDate.Equal(date("2025-03-10")) {
		t.Errorf("lot trade_date = %v, want 2025-03-10", lot.TradeDate)
	}
	decEq(t, "lot original", lot.OriginalQuantity, "10")
	decEq(t, "lot remaining", lot.RemainingQuantity, "5")
	if len(detail.Transactions) != 6 {
		t.Errorf("detail transactions = %d, want 6", len(detail.Transactions))
	}
	// Transaction ledger is newest-first.
	if detail.Transactions[0].TxType != "FEE" {
		t.Errorf("first tx = %q, want FEE", detail.Transactions[0].TxType)
	}

	// Grouping modes.
	byAccount := opts
	byAccount.GroupBy = "account"
	gReport, err := portfolio.ComputeReport(ctx, mgr.Queries(), byAccount)
	if err != nil {
		t.Fatalf("ComputeReport(account): %v", err)
	}
	if len(gReport.Groups) != 1 || gReport.Groups[0].Label != "BOSSA IKE" {
		t.Errorf("account groups = %+v, want one BOSSA IKE group", gReport.Groups)
	}
	byWrapper := opts
	byWrapper.GroupBy = "tax_wrapper"
	wReport, err := portfolio.ComputeReport(ctx, mgr.Queries(), byWrapper)
	if err != nil {
		t.Fatalf("ComputeReport(tax_wrapper): %v", err)
	}
	if len(wReport.Groups) != 1 || wReport.Groups[0].Subtitle != "Tax-exempt wrapper" {
		t.Errorf("wrapper groups = %+v, want one tax-exempt group", wReport.Groups)
	}
	byAssetClass := opts
	byAssetClass.GroupBy = "asset_class"
	acReport, err := portfolio.ComputeReport(ctx, mgr.Queries(), byAssetClass)
	if err != nil {
		t.Fatalf("ComputeReport(asset_class): %v", err)
	}
	if acReport.GroupBy != portfolio.GroupByAssetClass {
		t.Errorf("asset_class group_by = %q, want asset_class", acReport.GroupBy)
	}
	if len(acReport.Groups) != 1 || acReport.Groups[0].Key != "asset_class-ETF" || acReport.Groups[0].Label != "ETF" {
		t.Errorf("asset_class groups = %+v, want one ETF group", acReport.Groups)
	}
	decEq(t, "asset_class group weight", acReport.Groups[0].WeightPct, "100.00")
}

func TestGroupByAssetClassAggregationSortingAndEdgeCases(t *testing.T) {
	t.Run("sorting_tiebreak_multiple_instruments_and_closed_position", func(t *testing.T) {
		mgr := newTestManager(t)
		ctx := context.Background()
		acc := mustAccount(t, mgr, db.AccountInput{Name: "Main", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})

		etf1 := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "VWCE", Name: "Vanguard All-World", AssetClass: "ETF", Currency: "PLN"})
		etf2 := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "IWDA", Name: "iShares World", AssetClass: "ETF", Currency: "PLN"})
		bond := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "AGGH", Name: "Aggregate Bond ETF", AssetClass: "BOND_ETF", Currency: "PLN"})
		eqOpen := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "PKN", Name: "PKN Orlen", AssetClass: "EQUITY", Currency: "PLN"})
		eqClosed := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "PZU", Name: "PZU SA", AssetClass: "EQUITY", Currency: "PLN"})

		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf1.ID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("10"), Price: dec("150"), GrossAmount: dec("1500"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &etf2.ID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &bond.ID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &eqOpen.ID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("10"), Price: dec("80"), GrossAmount: dec("800"), Fee: dec("5"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &eqClosed.ID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("10"), Price: dec("50"), GrossAmount: dec("500"), Fee: dec("10"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &eqClosed.ID, TxType: "SELL", TradeDate: "2025-06-01", Quantity: dec("10"), Price: dec("80"), GrossAmount: dec("800"), Fee: dec("15"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &eqClosed.ID, TxType: "DIVIDEND", TradeDate: "2025-07-01", GrossAmount: dec("100"), Tax: dec("19"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &eqClosed.ID, TxType: "FEE", TradeDate: "2025-07-02", Fee: dec("20"), Currency: "PLN"})

		seedMarketPrice(t, mgr, etf1.ID, "2025-12-31", 200_000_000, "PLN")
		seedMarketPrice(t, mgr, etf2.ID, "2025-12-31", 100_000_000, "PLN")
		seedMarketPrice(t, mgr, bond.ID, "2025-12-31", 100_000_000, "PLN")
		seedMarketPrice(t, mgr, eqOpen.ID, "2025-12-31", 100_000_000, "PLN")

		report, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{
			ReportingCurrency: "PLN",
			GroupBy:           "asset_class",
			AsOfDate:          asOfPtr("2025-12-31"),
		})
		if err != nil {
			t.Fatalf("ComputeReport: %v", err)
		}
		if len(report.Groups) != 3 {
			t.Fatalf("groups len = %d, want 3: %+v", len(report.Groups), report.Groups)
		}
		wantOrder := []string{"ETF", "BOND_ETF", "EQUITY"}
		for i, wantLabel := range wantOrder {
			if report.Groups[i].Label != wantLabel {
				t.Errorf("group[%d].Label = %q, want %q", i, report.Groups[i].Label, wantLabel)
			}
		}

		etfGroup := report.Groups[0]
		if len(etfGroup.Positions) != 2 || etfGroup.Positions[0].Ticker != "VWCE" || etfGroup.Positions[1].Ticker != "IWDA" {
			t.Errorf("ETF positions = %+v, want [VWCE, IWDA]", etfGroup.Positions)
		}
		decEq(t, "ETF market_value", etfGroup.MarketValue, "3000.00")
		decEq(t, "ETF cost_basis", etfGroup.CostBasis, "2500.00")
		decEq(t, "ETF weight", etfGroup.WeightPct, "60.00")

		eqGroup := report.Groups[2]
		if len(eqGroup.Positions) != 1 || eqGroup.Positions[0].Ticker != "PKN" {
			t.Errorf("EQUITY positions = %+v, want [PKN]", eqGroup.Positions)
		}
		decEq(t, "EQUITY market_value", eqGroup.MarketValue, "1000.00")
		decEq(t, "EQUITY cost_basis", eqGroup.CostBasis, "805.00")
		decEq(t, "EQUITY realized_gain (incl closed)", eqGroup.RealizedGain, "275.00")
		decEq(t, "EQUITY dividends_net (incl closed)", eqGroup.DividendsNet, "81.00")
		decEq(t, "EQUITY fees (incl closed)", eqGroup.Fees, "50.00")
		decEq(t, "EQUITY weight", eqGroup.WeightPct, "20.00")
	})

	t.Run("empty_lowercase_fallback_and_zero_cost_basis", func(t *testing.T) {
		mgr := newTestManager(t)
		ctx := context.Background()
		acc := mustAccount(t, mgr, db.AccountInput{Name: "Main", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})

		if _, err := mgr.DB().ExecContext(ctx, "PRAGMA ignore_check_constraints = ON"); err != nil {
			t.Fatalf("PRAGMA ignore_check_constraints: %v", err)
		}
		resEmpty, err := mgr.DB().ExecContext(ctx, "INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency) VALUES ('XWAR', 'UNKN', 'Unknown Asset', '', 'PLN')")
		if err != nil {
			t.Fatalf("insert empty asset_class: %v", err)
		}
		emptyID, _ := resEmpty.LastInsertId()
		resLower, err := mgr.DB().ExecContext(ctx, "INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency) VALUES ('XWAR', 'LOWR', 'Lower ETF', '  etf  ', 'PLN')")
		if err != nil {
			t.Fatalf("insert lower asset_class: %v", err)
		}
		lowerID, _ := resLower.LastInsertId()

		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &emptyID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("10"), Price: dec("0"), GrossAmount: dec("0"), Currency: "PLN"})
		mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &lowerID, TxType: "BUY", TradeDate: "2025-01-10", Quantity: dec("5"), Price: dec("100"), GrossAmount: dec("500"), Currency: "PLN"})

		seedMarketPrice(t, mgr, emptyID, "2025-12-31", 10_000_000, "PLN")
		seedMarketPrice(t, mgr, lowerID, "2025-12-31", 100_000_000, "PLN")

		report, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{
			ReportingCurrency: "PLN",
			GroupBy:           "asset_class",
			AsOfDate:          asOfPtr("2025-12-31"),
		})
		if err != nil {
			t.Fatalf("ComputeReport: %v", err)
		}
		if len(report.Groups) != 2 {
			t.Fatalf("groups len = %d, want 2: %+v", len(report.Groups), report.Groups)
		}
		if report.Groups[0].Label != "ETF" || report.Groups[0].Key != "asset_class-ETF" {
			t.Errorf("group[0] = %+v, want ETF", report.Groups[0])
		}
		other := report.Groups[1]
		if other.Label != "OTHER" || other.Key != "asset_class-OTHER" {
			t.Errorf("group[1] = %+v, want OTHER", other)
		}
		if other.UnrealizedGainPct != nil {
			t.Errorf("zero cost basis UnrealizedGainPct = %v, want nil", *other.UnrealizedGainPct)
		}
	})
}

func TestFullSellRetainsRealizedGainAndManualPriceOverridesMarket(t *testing.T) {
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB USD", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD"})
	aapl := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XNAS", Ticker: "AAPL", Name: "Apple Inc.", AssetClass: "EQUITY", Currency: "USD"})
	msft := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XNAS", Ticker: "MSFT", Name: "Microsoft Corp.", AssetClass: "EQUITY", Currency: "USD"})

	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &aapl.ID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "USD"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &msft.ID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: dec("2"), Price: dec("300"), GrossAmount: dec("600"), Currency: "USD"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &msft.ID, TxType: "SELL", TradeDate: "2025-06-01", Quantity: dec("2"), Price: dec("350"), GrossAmount: dec("700"), Currency: "USD"})

	if _, err := db.CreateManualPrice(context.Background(), mgr.Queries(), db.ManualPriceInput{InstrumentID: aapl.ID, PriceDate: "2025-12-31", Price: dec("130"), Currency: "USD", Notes: "Year-end manual override"}); err != nil {
		t.Fatalf("CreateManualPrice: %v", err)
	}
	seedFXRate(t, mgr, "2025-01-01", "USD", 4_000_000)
	seedFXRate(t, mgr, "2025-06-01", "USD", 4_200_000)
	seedFXRate(t, mgr, "2025-12-31", "USD", 4_500_000)
	seedMarketPrice(t, mgr, aapl.ID, "2025-12-31", 115_000_000, "USD")

	ctx := context.Background()
	reportUSD, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "USD", AsOfDate: asOfPtr("2025-12-31")})
	if err != nil {
		t.Fatalf("ComputeReport USD: %v", err)
	}
	if len(reportUSD.Positions) != 1 || reportUSD.Positions[0].Ticker != "AAPL" {
		t.Fatalf("USD positions = %+v, want [AAPL]", reportUSD.Positions)
	}
	if !reportUSD.Positions[0].IsManualPrice || reportUSD.Positions[0].PriceSource != portfolio.PriceSourceManual {
		t.Errorf("price source manual = %v/%q, want true/MANUAL", reportUSD.Positions[0].IsManualPrice, reportUSD.Positions[0].PriceSource)
	}
	decEq(t, "usd market_value", reportUSD.Positions[0].MarketValue, "1300.00")
	decEq(t, "usd unrealized", reportUSD.Positions[0].UnrealizedGain, "300.00")
	decEq(t, "usd realized", reportUSD.Summary.RealizedGain, "100.00")

	reportPLN, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")})
	if err != nil {
		t.Fatalf("ComputeReport PLN: %v", err)
	}
	decEq(t, "pln cost_basis", reportPLN.Positions[0].CostBasis, "4000.00")
	decEq(t, "pln market_value", reportPLN.Positions[0].MarketValue, "5850.00")
	decEq(t, "pln unrealized", reportPLN.Positions[0].UnrealizedGain, "1850.00")
	decEq(t, "pln realized", reportPLN.Summary.RealizedGain, "540.00")

	series, err := portfolio.GetPerformanceSeries(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "USD", AsOfDate: asOfPtr("2025-12-31")})
	if err != nil {
		t.Fatalf("GetPerformanceSeries: %v", err)
	}
	last := series[len(series)-1]
	if !last.Date.Equal(date("2025-12-31")) {
		t.Errorf("last series date = %v, want 2025-12-31", last.Date)
	}
	decEq(t, "series last value", last.Value, "1300.00")
}

func TestClosedPositionsExposeFullySoldInstruments(t *testing.T) {
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB PLN", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	cash := mustAccount(t, mgr, db.AccountInput{Name: "Cash", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})
	sold := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "PZU", Name: "PZU SA", AssetClass: "EQUITY", Currency: "PLN"})
	open := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "PKN", Name: "PKN Orlen", AssetClass: "EQUITY", Currency: "PLN"})

	mustTx(t, mgr, db.TransactionInput{AccountID: cash.ID, TxType: "DEPOSIT", TradeDate: "2025-01-01", GrossAmount: dec("5000"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: cash.ID, TxType: "FEE", TradeDate: "2025-01-02", Fee: dec("5"), Currency: "PLN"})

	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &sold.ID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Fee: dec("10"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &sold.ID, TxType: "BUY", TradeDate: "2025-02-01", Quantity: dec("10"), Price: dec("120"), GrossAmount: dec("1200"), Fee: dec("10"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &sold.ID, TxType: "SELL", TradeDate: "2025-04-01", Quantity: dec("10"), Price: dec("150"), GrossAmount: dec("1500"), Fee: dec("15"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &sold.ID, TxType: "SELL", TradeDate: "2025-06-01", Quantity: dec("10"), Price: dec("160"), GrossAmount: dec("1600"), Fee: dec("16"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &sold.ID, TxType: "DIVIDEND", TradeDate: "2025-07-01", GrossAmount: dec("100"), Tax: dec("19"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &sold.ID, TxType: "FEE", TradeDate: "2025-07-02", Fee: dec("20"), Currency: "PLN"})

	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &open.ID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: dec("10"), Price: dec("50"), GrossAmount: dec("500"), Fee: dec("5"), Currency: "PLN"})

	ctx := context.Background()
	midReport, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-05-01")})
	if err != nil {
		t.Fatalf("ComputeReport mid: %v", err)
	}
	if len(midReport.ClosedPositions) != 0 {
		t.Errorf("mid closed positions = %+v, want none", midReport.ClosedPositions)
	}
	if len(midReport.Positions) != 2 {
		t.Errorf("mid open positions = %d, want 2", len(midReport.Positions))
	}

	report, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")})
	if err != nil {
		t.Fatalf("ComputeReport: %v", err)
	}
	if len(report.Positions) != 1 || report.Positions[0].Ticker != "PKN" {
		t.Fatalf("open positions = %+v, want [PKN]", report.Positions)
	}
	if len(report.ClosedPositions) != 1 {
		t.Fatalf("closed positions = %+v, want 1", report.ClosedPositions)
	}
	cp := report.ClosedPositions[0]
	if cp.InstrumentID != sold.ID || cp.Ticker != "PZU" || cp.Name != "PZU SA" || cp.ExchangeMIC != "XWAR" {
		t.Errorf("closed identity = %+v, want PZU/PZU SA/XWAR", cp)
	}
	if len(cp.TaxWrappers) != 1 || cp.TaxWrappers[0] != "IKE" {
		t.Errorf("closed wrappers = %v, want [IKE]", cp.TaxWrappers)
	}
	if !cp.FirstBuyDate.Equal(date("2025-01-01")) || !cp.LastSellDate.Equal(date("2025-06-01")) {
		t.Errorf("closed dates = %v..%v, want 2025-01-01..2025-06-01", cp.FirstBuyDate, cp.LastSellDate)
	}
	decEq(t, "total bought cost", cp.TotalBoughtCost, "2220.00")
	decEq(t, "realized pl", cp.RealizedPL, "849.00")
	decEq(t, "net dividends", cp.NetDividends, "81.00")
	decEq(t, "fees", cp.Fees, "71.00")
	decEq(t, "total return amount", cp.TotalReturnAmount, "910.00")
	decPtrEq(t, "total return pct", cp.TotalReturnPct, "40.99")
}

func TestLumpSumInvarianceXIRRMarksCAGREqualsTWR(t *testing.T) {
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "Main", Broker: "BOSSA", AccountType: "BROKERAGE", Currency: "PLN"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt", AssetClass: "EQUITY", Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "PLN"})
	seedMarketPrice(t, mgr, inst.ID, "2025-01-01", 100_000_000, "PLN")
	seedMarketPrice(t, mgr, inst.ID, "2026-01-01", 115_000_000, "PLN")

	report, err := portfolio.ComputeReport(context.Background(), mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2026-01-01")})
	if err != nil {
		t.Fatalf("ComputeReport: %v", err)
	}
	for label, got := range map[string]*decimal.Decimal{"xirr": report.Summary.XIRR, "cagr": report.Summary.CAGR, "twr": report.Summary.TWR} {
		if got == nil {
			t.Errorf("%s = nil, want ~0.15", label)
		} else if got.Sub(dec("0.15")).Abs().GreaterThan(dec("0.0005")) {
			t.Errorf("%s = %s, want ~0.15", label, got.String())
		}
	}
}

// --- pin-41v4: ADJUSTMENT/INTEREST symmetry in TWR -------------------------
//
// Regression: an XTB CFD Swap FEE (+external CF) paired with a Close
// Trade ADJUSTMENT profit (previously 0 external CF) produced a
// spurious -17.1% one-day TWR crash. Positive ADJUSTMENT must act
// like a dividend (negative external CF) and negative ADJUSTMENT
// like a fee/loss (positive external CF); INTEREST likewise.

func seedHoldings10000(t *testing.T, mgr *db.DBManager, accID int64, instID int64) {
	t.Helper()
	mustTx(t, mgr, db.TransactionInput{AccountID: accID, InstrumentID: &instID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: dec("100"), Price: dec("100"), GrossAmount: dec("10000"), Currency: "PLN"})
	seedMarketPrice(t, mgr, instID, "2025-01-01", 100_000_000, "PLN")
	seedMarketPrice(t, mgr, instID, "2025-01-10", 100_000_000, "PLN")
}

func computePLN(t *testing.T, mgr *db.DBManager, asOf string) *portfolio.PortfolioReport {
	t.Helper()
	report, err := portfolio.ComputeReport(context.Background(), mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr(asOf)})
	if err != nil {
		t.Fatalf("ComputeReport: %v", err)
	}
	return report
}

func TestTWRPairedCFDSwapFeeAndCloseProfit(t *testing.T) {
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB PLN", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "HOLD", Name: "Holdings", AssetClass: "EQUITY", Currency: "PLN"})
	seedHoldings10000(t, mgr, acc.ID, inst.ID)
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "FEE", TradeDate: "2025-01-10", Fee: dec("1500.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "ADJUSTMENT", TradeDate: "2025-01-10", GrossAmount: dec("2250.00"), Currency: "PLN"})

	report := computePLN(t, mgr, "2025-01-10")
	decPtrEq(t, "twr", report.Summary.TWR, "0.075000")
	decEq(t, "realized_gain (close profit)", report.Summary.RealizedGain, "2250.00")
	decEq(t, "fees (swap)", report.Summary.Fees, "1500.00")
	decEq(t, "total_return (net CFD profit)", report.Summary.TotalReturn, "750.00")
	if report.Summary.XIRR == nil || report.Summary.XIRR.LessThanOrEqual(dec("0")) {
		t.Errorf("xirr = %v, want positive", report.Summary.XIRR)
	}
	if report.Summary.CAGR == nil || report.Summary.CAGR.LessThanOrEqual(dec("0")) {
		t.Errorf("cagr = %v, want positive (same sign as twr)", report.Summary.CAGR)
	}
	if len(report.Positions) != 1 {
		t.Fatalf("positions = %d, want 1", len(report.Positions))
	}
	decEq(t, "position realized_gain", report.Positions[0].RealizedGain, "2250.00")
}

func TestTWRNegativeAdjustmentLoss(t *testing.T) {
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB PLN", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "HOLD", Name: "Holdings", AssetClass: "EQUITY", Currency: "PLN"})
	seedHoldings10000(t, mgr, acc.ID, inst.ID)
	// Nil-instrument CFD close loss of 2000 PLN: pre-CF value 8000/10000.
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "ADJUSTMENT", TradeDate: "2025-01-10", GrossAmount: dec("-2000"), Currency: "PLN"})

	report := computePLN(t, mgr, "2025-01-10")
	decPtrEq(t, "twr", report.Summary.TWR, "-0.200000")
	decEq(t, "realized_gain (account-level loss)", report.Summary.RealizedGain, "-2000.00")
	decEq(t, "total_return", report.Summary.TotalReturn, "-2000.00")
}

func TestTWRGuardStandaloneLossExceedsHoldings(t *testing.T) {
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB PLN", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "HOLD", Name: "Holdings", AssetClass: "EQUITY", Currency: "PLN"})
	seedHoldings10000(t, mgr, acc.ID, inst.ID)
	// Loss (15000) exceeds holdings (10000): pre_cf_val < 0 must be
	// guarded (period skipped), not a negative growth factor.
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "ADJUSTMENT", TradeDate: "2025-01-10", GrossAmount: dec("-15000"), Currency: "PLN"})

	report := computePLN(t, mgr, "2025-01-10")
	decPtrEq(t, "twr (guarded, unchanged)", report.Summary.TWR, "0.000000")
	// The loss is still fully visible in accounting totals.
	decEq(t, "realized_gain", report.Summary.RealizedGain, "-15000.00")
	decEq(t, "total_return", report.Summary.TotalReturn, "-15000.00")

	series, err := portfolio.GetPerformanceSeries(context.Background(), mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-01-10")})
	if err != nil {
		t.Fatalf("GetPerformanceSeries: %v", err)
	}
	if len(series) == 0 {
		t.Fatal("empty series")
	}
	decEq(t, "last series twr_pct", series[len(series)-1].TwrPct, "0.00")
}

func TestInterestAndTaxTWRConsistency(t *testing.T) {
	for _, tc := range []struct {
		name           string
		withInstrument bool
		wantDividends  string
		wantFees       string
	}{
		{name: "nil instrument", withInstrument: false, wantDividends: "0.00", wantFees: "100.00"},
		{name: "with instrument", withInstrument: true, wantDividends: "-100.00", wantFees: "0.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newTestManager(t)
			acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB PLN", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"})
			inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "HOLD", Name: "Holdings", AssetClass: "EQUITY", Currency: "PLN"})
			seedHoldings10000(t, mgr, acc.ID, inst.ID)
			var instPtr *int64
			if tc.withInstrument {
				instPtr = &inst.ID
			}
			mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: instPtr, TxType: "INTEREST", TradeDate: "2025-01-10", GrossAmount: dec("500"), Currency: "PLN"})
			mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: instPtr, TxType: "TAX", TradeDate: "2025-01-10", Tax: dec("100"), Currency: "PLN"})

			report := computePLN(t, mgr, "2025-01-10")
			// Net day cash flow -500 (interest) + 100 (tax) = -400;
			// pre-CF value 10400/10000 = +4%. Dividends differ by
			// attribution: instrument TAX reduces dividends_net,
			// account-level TAX surfaces in fees.
			decPtrEq(t, "twr", report.Summary.TWR, "0.040000")
			decEq(t, "dividends_net", report.Summary.DividendsNet, tc.wantDividends)
			decEq(t, "fees", report.Summary.Fees, tc.wantFees)
			decEq(t, "total_return", report.Summary.TotalReturn, "400.00")
		})
	}
}

// pin-m5j4: a standalone FEE, TAX, or negative ADJUSTMENT on a day with
// zero open holdings (priorValue == 0, totalValue == 0) must not enter
// the initial-deployment branch and multiply cumulativeTWR by 0/dailyCF,
// which previously stuck TWR at -100% forever and left CAGR nil.
func TestZeroHoldingsOutflowDoesNotZeroTWRAndCAGR(t *testing.T) {
	for _, tc := range []struct {
		name string
		tx   func(accID, instID int64) db.TransactionInput
	}{
		{
			name: "negative_adjustment",
			tx: func(accID, instID int64) db.TransactionInput {
				return db.TransactionInput{AccountID: accID, InstrumentID: &instID, TxType: "ADJUSTMENT", TradeDate: "2024-05-03", GrossAmount: dec("-14.39"), Currency: "PLN"}
			},
		},
		{
			name: "standalone_fee",
			tx: func(accID, _ int64) db.TransactionInput {
				return db.TransactionInput{AccountID: accID, TxType: "FEE", TradeDate: "2024-05-03", Fee: dec("25"), Currency: "PLN"}
			},
		},
		{
			name: "standalone_tax",
			tx: func(accID, _ int64) db.TransactionInput {
				return db.TransactionInput{AccountID: accID, TxType: "TAX", TradeDate: "2024-05-03", Tax: dec("10"), Currency: "PLN"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newTestManager(t)
			acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB PLN", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"})
			inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt", AssetClass: "EQUITY", Currency: "PLN"})
			// Deposit + pre-holding outflow before any BUY.
			mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2024-01-01", GrossAmount: dec("2000"), Currency: "PLN"})
			mustTx(t, mgr, tc.tx(acc.ID, inst.ID))
			// First BUY + 20% appreciation.
			mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2024-06-01", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "PLN"})
			seedMarketPrice(t, mgr, inst.ID, "2024-06-01", 100_000_000, "PLN")
			seedMarketPrice(t, mgr, inst.ID, "2025-06-01", 120_000_000, "PLN")

			report := computePLN(t, mgr, "2025-06-01")
			decPtrEq(t, "twr", report.Summary.TWR, "0.200000")
			if report.Summary.CAGR == nil || !report.Summary.CAGR.GreaterThan(decimal.Zero) {
				t.Fatalf("expected positive CAGR, got %v", report.Summary.CAGR)
			}
		})
	}
}

func TestCalculateTWRZeroHoldingsOutflowIgnored(t *testing.T) {
	got := portfolio.CalculateTWR([]portfolio.TwrPeriod{
		{Date: date("2024-05-03"), EndingValue: decimal.Zero, NetCashFlow: dec("14.39")},
		{Date: date("2024-06-01"), EndingValue: dec("1000"), NetCashFlow: dec("1000")},
		{Date: date("2025-06-01"), EndingValue: dec("1200"), NetCashFlow: decimal.Zero},
	})
	decPtrEq(t, "twr", got, "0.200000")
}

// Splits: pin-1rq9 requires retroactive adjustment of pre-split lots.
// The Python engine ignores market_splits, but the golden fixture is
// invariant under the adjustment (see TestGoldenPortfolioParity).
func TestSplitAdjustsOpenLotsChronologically(t *testing.T) {
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "XTB USD", Broker: "XTB", AccountType: "BROKERAGE", Currency: "USD"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XNAS", Ticker: "AAPL", Name: "Apple Inc.", AssetClass: "EQUITY", Currency: "USD"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "USD"})
	seedSplit(t, mgr, inst.ID, "2025-06-01", 2_000_000)
	seedMarketPrice(t, mgr, inst.ID, "2025-12-31", 60_000_000, "USD")

	detail, err := portfolio.GetPositionDetail(context.Background(), mgr.Queries(), inst.ID, portfolio.ReportOptions{ReportingCurrency: "USD", AsOfDate: asOfPtr("2025-12-31")})
	if err != nil {
		t.Fatalf("GetPositionDetail: %v", err)
	}
	decEq(t, "split quantity", detail.Quantity, "20")
	decEq(t, "split cost_basis", detail.CostBasis, "1000.00")
	decEq(t, "split avg_unit_cost", detail.AvgUnitCost, "50.00")
	decEq(t, "split market_value", detail.MarketValue, "1200.00")
	if len(detail.OpenLots) != 1 {
		t.Fatalf("open lots = %d, want 1", len(detail.OpenLots))
	}
	decEq(t, "split lot original", detail.OpenLots[0].OriginalQuantity, "20")
}

func TestPositionDetailNotFound(t *testing.T) {
	mgr := newTestManager(t)
	detail, err := portfolio.GetPositionDetail(context.Background(), mgr.Queries(), 99999, portfolio.ReportOptions{})
	if err != nil {
		t.Fatalf("GetPositionDetail: %v", err)
	}
	if detail != nil {
		t.Errorf("detail = %+v, want nil", detail)
	}
}

// --- Golden-master parity --------------------------------------------------

type goldenPoint struct {
	Date      string `json:"date"`
	Value     string `json:"value"`
	CostBasis string `json:"cost_basis"`
	TwrPct    string `json:"twr_pct"`
}

type goldenAccount struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Broker     string `json:"broker"`
	TaxWrapper string `json:"tax_wrapper"`
	Currency   string `json:"currency"`
}

type goldenPosition struct {
	InstrumentID      int64    `json:"instrument_id"`
	Ticker            string   `json:"ticker"`
	Name              string   `json:"name"`
	ExchangeMIC       string   `json:"exchange_mic"`
	AssetClass        string   `json:"asset_class"`
	NativeCurrency    string   `json:"native_currency"`
	AccountIDs        []int64  `json:"account_ids"`
	AccountNames      []string `json:"account_names"`
	TaxWrappers       []string `json:"tax_wrappers"`
	Quantity          string   `json:"quantity"`
	AvgUnitCost       string   `json:"avg_unit_cost"`
	CostBasis         string   `json:"cost_basis"`
	UnitPrice         *string  `json:"unit_price"`
	MarketValue       string   `json:"market_value"`
	UnrealizedGain    string   `json:"unrealized_gain"`
	UnrealizedGainPct *string  `json:"unrealized_gain_pct"`
	RealizedGain      string   `json:"realized_gain"`
	DividendsNet      string   `json:"dividends_net"`
	Fees              string   `json:"fees"`
	WeightPct         string   `json:"weight_pct"`
	PriceSource       string   `json:"price_source"`
	PriceDate         *string  `json:"price_date"`
	IsManualPrice     bool     `json:"is_manual_price"`
}

type goldenSummary struct {
	Currency           string  `json:"currency"`
	TotalValue         string  `json:"total_value"`
	CostBasis          string  `json:"cost_basis"`
	UnrealizedGain     string  `json:"unrealized_gain"`
	UnrealizedGainPct  *string `json:"unrealized_gain_pct"`
	RealizedGain       string  `json:"realized_gain"`
	DividendsNet       string  `json:"dividends_net"`
	Fees               string  `json:"fees"`
	TotalReturn        string  `json:"total_return"`
	XIRR               *string `json:"xirr"`
	CAGR               *string `json:"cagr"`
	TWR                *string `json:"twr"`
	OpenPositionsCount int     `json:"open_positions_count"`
}

type goldenReport struct {
	AsOfDate          string           `json:"as_of_date"`
	ReportingCurrency string           `json:"reporting_currency"`
	AccountID         *int64           `json:"account_id"`
	TaxWrapper        string           `json:"tax_wrapper"`
	GroupBy           string           `json:"group_by"`
	Summary           goldenSummary    `json:"summary"`
	Positions         []goldenPosition `json:"positions"`
	Groups            []any            `json:"groups"`
	Accounts          []goldenAccount  `json:"accounts"`
	LatestPriceDate   *string          `json:"latest_price_date"`
	LatestFXDate      *string          `json:"latest_fx_date"`
	MissingFX         []string         `json:"missing_fx_currencies"`
}

type goldenSet struct {
	Report goldenReport  `json:"report"`
	Series []goldenPoint `json:"performance_series"`
}

type goldenFile struct {
	AsOf    string               `json:"as_of"`
	Reports map[string]goldenSet `json:"reports"`
}

func loadGolden(t *testing.T) goldenFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "portfolio.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var g goldenFile
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	return g
}

func openGoldenDB(t *testing.T) *db.DBManager {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("golden fixture: %v", err)
	}
	mgr, err := db.OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly golden: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func TestGoldenPortfolioParity(t *testing.T) {
	golden := loadGolden(t)
	mgr := openGoldenDB(t)
	ctx := context.Background()
	asOfStr := golden.AsOf

	for _, ccy := range []string{"PLN", "USD"} {
		set := golden.Reports[ccy]
		opts := portfolio.ReportOptions{ReportingCurrency: ccy, AsOfDate: asOfPtr(asOfStr)}
		report, err := portfolio.ComputeReport(ctx, mgr.Queries(), opts)
		if err != nil {
			t.Fatalf("%s ComputeReport: %v", ccy, err)
		}
		want := set.Report

		if report.AsOfDate.Format("2006-01-02") != want.AsOfDate {
			t.Errorf("%s as_of = %v, want %s", ccy, report.AsOfDate, want.AsOfDate)
		}
		if string(report.ReportingCurrency) != want.ReportingCurrency {
			t.Errorf("%s currency = %q, want %q", ccy, report.ReportingCurrency, want.ReportingCurrency)
		}
		if report.TaxWrapper != want.TaxWrapper || string(report.GroupBy) != want.GroupBy {
			t.Errorf("%s wrapper/group = %q/%q, want %q/%q", ccy, report.TaxWrapper, report.GroupBy, want.TaxWrapper, want.GroupBy)
		}
		if len(report.Accounts) != len(want.Accounts) {
			t.Errorf("%s accounts = %d, want %d", ccy, len(report.Accounts), len(want.Accounts))
		} else {
			for i, wa := range want.Accounts {
				ga := report.Accounts[i]
				if ga.ID != wa.ID || ga.Name != wa.Name || ga.Broker != wa.Broker || ga.TaxWrapper != wa.TaxWrapper || ga.Currency != wa.Currency {
					t.Errorf("%s account[%d] = %+v, want %+v", ccy, i, ga, wa)
				}
			}
		}
		if len(report.Positions) != len(want.Positions) {
			t.Fatalf("%s positions = %d, want %d", ccy, len(report.Positions), len(want.Positions))
		}
		for i, wp := range want.Positions {
			gp := report.Positions[i]
			prefix := ccy + " pos[" + wp.Ticker + "]"
			if gp.InstrumentID != wp.InstrumentID || gp.Ticker != wp.Ticker || gp.Name != wp.Name ||
				gp.ExchangeMIC != wp.ExchangeMIC || gp.AssetClass != wp.AssetClass || gp.NativeCurrency != wp.NativeCurrency {
				t.Errorf("%s identity = %+v, want %+v", prefix, gp, wp)
			}
			decEq(t, prefix+" quantity", gp.Quantity, wp.Quantity)
			decEq(t, prefix+" avg_unit_cost", gp.AvgUnitCost, wp.AvgUnitCost)
			decEq(t, prefix+" cost_basis", gp.CostBasis, wp.CostBasis)
			if (gp.UnitPrice == nil) != (wp.UnitPrice == nil) {
				t.Errorf("%s unit_price nil mismatch: got %v want %v", prefix, gp.UnitPrice, wp.UnitPrice)
			} else if gp.UnitPrice != nil {
				decEq(t, prefix+" unit_price", *gp.UnitPrice, *wp.UnitPrice)
			}
			decEq(t, prefix+" market_value", gp.MarketValue, wp.MarketValue)
			decEq(t, prefix+" unrealized_gain", gp.UnrealizedGain, wp.UnrealizedGain)
			if (gp.UnrealizedGainPct == nil) != (wp.UnrealizedGainPct == nil) {
				t.Errorf("%s unrealized_gain_pct nil mismatch", prefix)
			} else if gp.UnrealizedGainPct != nil {
				decEq(t, prefix+" unrealized_gain_pct", *gp.UnrealizedGainPct, *wp.UnrealizedGainPct)
			}
			decEq(t, prefix+" realized_gain", gp.RealizedGain, wp.RealizedGain)
			decEq(t, prefix+" dividends_net", gp.DividendsNet, wp.DividendsNet)
			decEq(t, prefix+" fees", gp.Fees, wp.Fees)
			decEq(t, prefix+" weight_pct", gp.WeightPct, wp.WeightPct)
			if string(gp.PriceSource) != wp.PriceSource || gp.IsManualPrice != wp.IsManualPrice {
				t.Errorf("%s source = %q/%v, want %q/%v", prefix, gp.PriceSource, gp.IsManualPrice, wp.PriceSource, wp.IsManualPrice)
			}
			if (gp.PriceDate == nil) != (wp.PriceDate == nil) {
				t.Errorf("%s price_date nil mismatch", prefix)
			} else if gp.PriceDate != nil && gp.PriceDate.Format("2006-01-02") != *wp.PriceDate {
				t.Errorf("%s price_date = %v, want %s", prefix, gp.PriceDate, *wp.PriceDate)
			}
		}

		ws := want.Summary
		gs := report.Summary
		decEq(t, ccy+" total_value", gs.TotalValue, ws.TotalValue)
		decEq(t, ccy+" cost_basis", gs.CostBasis, ws.CostBasis)
		decEq(t, ccy+" unrealized_gain", gs.UnrealizedGain, ws.UnrealizedGain)
		decEq(t, ccy+" realized_gain", gs.RealizedGain, ws.RealizedGain)
		decEq(t, ccy+" dividends_net", gs.DividendsNet, ws.DividendsNet)
		decEq(t, ccy+" fees", gs.Fees, ws.Fees)
		decEq(t, ccy+" total_return", gs.TotalReturn, ws.TotalReturn)
		if gs.OpenPositionsCount != ws.OpenPositionsCount {
			t.Errorf("%s open_positions_count = %d, want %d", ccy, gs.OpenPositionsCount, ws.OpenPositionsCount)
		}
		for label, pair := range map[string][2]*string{
			"xirr": {strPtrOf(gs.XIRR), ws.XIRR}, "cagr": {strPtrOf(gs.CAGR), ws.CAGR}, "twr": {strPtrOf(gs.TWR), ws.TWR},
		} {
			if (pair[0] == nil) != (pair[1] == nil) {
				t.Errorf("%s %s nil mismatch: got %v want %v", ccy, label, pair[0], pair[1])
			} else if pair[0] != nil {
				decEq(t, ccy+" "+label, mustDec(t, *pair[0]), *pair[1])
			}
		}

		series, err := portfolio.GetPerformanceSeries(ctx, mgr.Queries(), opts)
		if err != nil {
			t.Fatalf("%s GetPerformanceSeries: %v", ccy, err)
		}
		if len(series) != len(set.Series) {
			t.Fatalf("%s series len = %d, want %d", ccy, len(series), len(set.Series))
		}
		for i, wp := range set.Series {
			gp := series[i]
			if gp.Date.Format("2006-01-02") != wp.Date {
				t.Errorf("%s series[%d] date = %v, want %s", ccy, i, gp.Date, wp.Date)
			}
			decEq(t, ccy+" series value", gp.Value, wp.Value)
			decEq(t, ccy+" series cost_basis", gp.CostBasis, wp.CostBasis)
			decEq(t, ccy+" series twr_pct", gp.TwrPct, wp.TwrPct)
		}
	}
}

// TestPriceHistoryCarryForwardWeekendFirstTx (pin-k6cz): first tx on a
// Sunday whose last market price is Friday's must still value at the
// Friday close (seed <= fromDate), manual prices in (fromDate, asOf]
// override same-day market prices, and pre-first-tx dates (other than
// the seed lookup) produce no series points.
func TestPriceHistoryCarryForwardWeekendFirstTx(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, mgr, db.AccountInput{Name: "Broker", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XAMS", Ticker: "IWDA", Name: "iShares", AssetClass: "ETF", Currency: "PLN"})
	seedMarketPrice(t, mgr, inst.ID, "2023-12-07", 90_000_000, "PLN")
	seedMarketPrice(t, mgr, inst.ID, "2023-12-08", 100_000_000, "PLN") // Friday
	seedMarketPrice(t, mgr, inst.ID, "2023-12-11", 110_000_000, "PLN") // Monday
	seedMarketPrice(t, mgr, inst.ID, "2023-12-12", 120_000_000, "PLN")
	if _, err := db.CreateManualPrice(ctx, mgr.Queries(), db.ManualPriceInput{InstrumentID: inst.ID, PriceDate: "2023-12-12", Price: dec("220"), Currency: "PLN"}); err != nil {
		t.Fatalf("CreateManualPrice: %v", err)
	}
	mustTx(t, mgr, db.TransactionInput{
		AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2023-12-10", // Sunday
		Quantity: dec("10"), GrossAmount: dec("1000.00"), Currency: "PLN",
	})
	series, err := portfolio.GetPerformanceSeries(ctx, mgr.Queries(), portfolio.ReportOptions{
		ReportingCurrency: "PLN", AsOfDate: asOfPtr("2023-12-12"),
	})
	if err != nil {
		t.Fatalf("GetPerformanceSeries: %v", err)
	}
	want := []struct{ date, value string }{
		{"2023-12-10", "1000"}, // Sunday: Friday close carried forward
		{"2023-12-11", "1100"},
		{"2023-12-12", "2200"}, // manual overrides market 120
	}
	if len(series) != len(want) {
		t.Fatalf("series len = %d, want %d (%v)", len(series), len(want), series)
	}
	for i, w := range want {
		if got := series[i].Date.Format("2006-01-02"); got != w.date {
			t.Errorf("series[%d] date = %s, want %s", i, got, w.date)
		}
		decEq(t, "series value "+w.date, series[i].Value, w.value)
	}
}

func TestFXCarryForwardWeekendAndHolidayBeforeFirstTx(t *testing.T) {
	cases := []struct {
		name       string
		firstTx    string
		asOf       string
		seedDate   string
		seedRate   int64
		rangeDate  string
		rangeRate  int64
		wantCost   string
		wantMarket string
		wantSeries []struct{ date, value string }
	}{
		{
			name:       "weekend",
			firstTx:    "2023-12-10",
			asOf:       "2023-12-11",
			seedDate:   "2023-12-08",
			seedRate:   4_000_000,
			rangeDate:  "2023-12-11",
			rangeRate:  4_200_000,
			wantCost:   "4000.00",
			wantMarket: "4200.00",
			wantSeries: []struct{ date, value string }{
				{"2023-12-10", "4000.00"},
				{"2023-12-11", "4200.00"},
			},
		},
		{
			name:       "holiday",
			firstTx:    "2024-01-01",
			asOf:       "2024-01-02",
			seedDate:   "2023-12-29",
			seedRate:   4_000_000,
			rangeDate:  "2024-01-02",
			rangeRate:  4_100_000,
			wantCost:   "4000.00",
			wantMarket: "4100.00",
			wantSeries: []struct{ date, value string }{
				{"2024-01-01", "4000.00"},
				{"2024-01-02", "4100.00"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newTestManager(t)
			ctx := context.Background()
			acc := mustAccount(t, mgr, db.AccountInput{Name: "Broker USD", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD"})
			inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XNAS", Ticker: "AAPL", Name: "Apple Inc.", AssetClass: "EQUITY", Currency: "USD"})
			seedFXRate(t, mgr, "2023-12-07", "USD", 3_900_000)
			seedFXRate(t, mgr, tc.seedDate, "USD", tc.seedRate)
			seedFXRate(t, mgr, tc.rangeDate, "USD", tc.rangeRate)
			seedFXRate(t, mgr, "2024-01-03", "USD", 4_900_000)
			seedMarketPrice(t, mgr, inst.ID, tc.asOf, 100_000_000, "USD")
			mustTx(t, mgr, db.TransactionInput{
				AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: tc.firstTx,
				Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "USD",
			})
			opts := portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr(tc.asOf)}
			report, err := portfolio.ComputeReport(ctx, mgr.Queries(), opts)
			if err != nil {
				t.Fatalf("ComputeReport: %v", err)
			}
			if len(report.Positions) != 1 {
				t.Fatalf("positions = %d, want 1", len(report.Positions))
			}
			decEq(t, "cost_basis", report.Positions[0].CostBasis, tc.wantCost)
			decEq(t, "market_value", report.Positions[0].MarketValue, tc.wantMarket)
			series, err := portfolio.GetPerformanceSeries(ctx, mgr.Queries(), opts)
			if err != nil {
				t.Fatalf("GetPerformanceSeries: %v", err)
			}
			if len(series) != len(tc.wantSeries) {
				t.Fatalf("series len = %d, want %d (%v)", len(series), len(tc.wantSeries), series)
			}
			for i, want := range tc.wantSeries {
				if got := series[i].Date.Format("2006-01-02"); got != want.date {
					t.Errorf("series[%d] date = %s, want %s", i, got, want.date)
				}
				decEq(t, "series value "+want.date, series[i].Value, want.value)
			}
		})
	}
}

func TestFXEarliestDateFromCashBalance(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	cashAcc := mustAccount(t, mgr, db.AccountInput{Name: "Cash USD", Broker: "Bank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "USD"})
	tradeAcc := mustAccount(t, mgr, db.AccountInput{Name: "Broker PLN", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	seedFXRate(t, mgr, "2023-12-08", "USD", 4_000_000)
	seedFXRate(t, mgr, "2023-12-11", "USD", 4_200_000)
	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{AccountID: cashAcc.ID, AsOfDate: "2023-12-10", Currency: "USD", Balance: dec("1000.00")}); err != nil {
		t.Fatalf("CreateCashBalance: %v", err)
	}
	mustTx(t, mgr, db.TransactionInput{AccountID: tradeAcc.ID, TxType: "DEPOSIT", TradeDate: "2023-12-11", GrossAmount: dec("100.00"), Currency: "PLN"})
	asOf := date("2023-12-11")
	history, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: &asOf})
	if err != nil {
		t.Fatalf("ComputeNetWorthHistory: %v", err)
	}
	var got *portfolio.NetWorthHistoryPoint
	for i := range history {
		if history[i].Date.Format("2006-01-02") == "2023-12-10" {
			got = &history[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("history missing 2023-12-10: %v", history)
	}
	decEq(t, "cash 2023-12-10", got.Cash, "4000.00")
	decEq(t, "total 2023-12-10", got.Total, "4000.00")
}

func TestFXEarliestDateFromBondPurchase(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	bondAcc := mustAccount(t, mgr, db.AccountInput{Name: "PKO Obligacje", Broker: "PKO BP", AccountType: "BOND", TaxWrapper: "STANDARD", Currency: "PLN"})
	tradeAcc := mustAccount(t, mgr, db.AccountInput{Name: "Broker PLN", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	seedFXRate(t, mgr, "2023-12-08", "USD", 4_000_000)
	seedFXRate(t, mgr, "2023-12-11", "USD", 4_200_000)
	mustBondLot(t, mgr, bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "OTS1223", SeriesType: bonds.SeriesOTS,
		PurchaseDate: date("2023-12-10"), Quantity: 10, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 300,
	})
	mustTx(t, mgr, db.TransactionInput{AccountID: tradeAcc.ID, TxType: "DEPOSIT", TradeDate: "2023-12-11", GrossAmount: dec("100.00"), Currency: "PLN"})
	asOf := date("2023-12-11")
	history, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "USD", AsOfDate: &asOf})
	if err != nil {
		t.Fatalf("ComputeNetWorthHistory: %v", err)
	}
	var got *portfolio.NetWorthHistoryPoint
	for i := range history {
		if history[i].Date.Format("2006-01-02") == "2023-12-10" {
			got = &history[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("history missing 2023-12-10: %v", history)
	}
	decEq(t, "bonds 2023-12-10", got.Bonds, "250.00")
}

func TestFXBoundedConverterEmptyAndFutureOnlyCurrencies(t *testing.T) {
	cases := []struct {
		name        string
		seedDate    string
		seedRate    int64
		firstTx     string
		asOf        string
		wantCost    string
		wantMarket  string
		wantLatest  string
		wantMissing []string
	}{
		{
			name:        "no_fx_rates",
			firstTx:     "2023-12-10",
			asOf:        "2023-12-11",
			wantCost:    "0.00",
			wantMarket:  "0.00",
			wantMissing: []string{"USD"},
		},
		{
			name:       "future_only_rate",
			seedDate:   "2023-12-11",
			seedRate:   4_200_000,
			firstTx:    "2023-12-10",
			asOf:       "2023-12-11",
			wantCost:   "4200.00",
			wantMarket: "4200.00",
			wantLatest: "2023-12-11",
		},
		{
			name:       "prior_only_rate",
			seedDate:   "2023-12-08",
			seedRate:   4_000_000,
			firstTx:    "2023-12-10",
			asOf:       "2023-12-11",
			wantCost:   "4000.00",
			wantMarket: "4000.00",
			wantLatest: "2023-12-08",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newTestManager(t)
			ctx := context.Background()
			acc := mustAccount(t, mgr, db.AccountInput{Name: "Broker USD", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD"})
			inst := mustInstrument(t, mgr, db.InstrumentInput{ExchangeMIC: "XNAS", Ticker: "AAPL", Name: "Apple Inc.", AssetClass: "EQUITY", Currency: "USD"})
			if tc.seedDate != "" {
				seedFXRate(t, mgr, tc.seedDate, "USD", tc.seedRate)
			}
			seedMarketPrice(t, mgr, inst.ID, tc.asOf, 100_000_000, "USD")
			mustTx(t, mgr, db.TransactionInput{
				AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: tc.firstTx,
				Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "USD",
			})
			report, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr(tc.asOf)})
			if err != nil {
				t.Fatalf("ComputeReport: %v", err)
			}
			if len(report.Positions) != 1 {
				t.Fatalf("positions = %d, want 1", len(report.Positions))
			}
			decEq(t, "cost_basis", report.Positions[0].CostBasis, tc.wantCost)
			decEq(t, "market_value", report.Positions[0].MarketValue, tc.wantMarket)
			if tc.wantLatest == "" {
				if report.LatestFXDate != nil {
					t.Errorf("LatestFXDate = %v, want nil", report.LatestFXDate)
				}
			} else if report.LatestFXDate == nil || report.LatestFXDate.Format("2006-01-02") != tc.wantLatest {
				t.Errorf("LatestFXDate = %v, want %s", report.LatestFXDate, tc.wantLatest)
			}
			if len(report.MissingFXCurrencies) != len(tc.wantMissing) {
				t.Errorf("MissingFXCurrencies = %v, want %v", report.MissingFXCurrencies, tc.wantMissing)
			} else {
				for i, want := range tc.wantMissing {
					if report.MissingFXCurrencies[i] != want {
						t.Errorf("MissingFXCurrencies[%d] = %q, want %q", i, report.MissingFXCurrencies[i], want)
					}
				}
			}
		})
	}
}

func strPtrOf(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

func BenchmarkComputeReportGolden(b *testing.B) {
	path := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	mgr, err := db.OpenReadOnly(path)
	if err != nil {
		b.Fatalf("OpenReadOnly golden: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	opts := portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")}
	b.ResetTimer()
	for range b.N {
		if _, err := portfolio.ComputeReport(ctx, mgr.Queries(), opts); err != nil {
			b.Fatalf("ComputeReport: %v", err)
		}
	}
}
