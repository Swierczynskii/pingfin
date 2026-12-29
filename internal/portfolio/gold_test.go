package portfolio_test

import (
	"context"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/portfolio"
)

func TestGoldPositionRollsIntoReportNetWorthAndTWR(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, mgr, db.AccountInput{Name: "Gold Broker", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD"})
	gold := mustInstrument(t, mgr, db.InstrumentInput{
		ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold (g)", AssetClass: "GOLD",
		Currency: "USD", QuantityUnit: "GRAM",
	})
	mustTx(t, mgr, db.TransactionInput{
		AccountID: acc.ID, InstrumentID: &gold.ID, TxType: "BUY", TradeDate: "2025-01-01",
		Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "USD",
	})
	seedMarketPrice(t, mgr, gold.ID, "2025-01-01", 100_000_000, "USD")
	seedMarketPrice(t, mgr, gold.ID, "2025-12-31", 120_000_000, "USD")
	seedFXRate(t, mgr, "2025-01-01", "USD", 4_000_000)
	seedFXRate(t, mgr, "2025-12-31", "USD", 4_000_000)

	asOf := asOfPtr("2025-12-31")
	report, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOf, GroupBy: "asset_class"})
	if err != nil {
		t.Fatalf("ComputeReport: %v", err)
	}
	if len(report.Positions) != 1 {
		t.Fatalf("positions = %+v", report.Positions)
	}
	pos := report.Positions[0]
	if pos.AssetClass != "GOLD" || pos.QuantityUnit != "GRAM" {
		t.Fatalf("position metadata = class:%q unit:%q", pos.AssetClass, pos.QuantityUnit)
	}
	decEq(t, "gold quantity", pos.Quantity, "10")
	decEq(t, "gold cost basis", pos.CostBasis, "4000.00")
	decEq(t, "gold market value", pos.MarketValue, "4800.00")
	decEq(t, "gold unrealized", pos.UnrealizedGain, "800.00")
	decPtrEq(t, "gold TWR", report.Summary.TWR, "0.200000")
	if len(report.Groups) != 1 || report.Groups[0].Key != "asset_class-GOLD" || report.Groups[0].Label != "GOLD" {
		t.Fatalf("gold groups = %+v", report.Groups)
	}

	detail, err := portfolio.GetPositionDetail(ctx, mgr.Queries(), gold.ID, portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOf})
	if err != nil {
		t.Fatalf("GetPositionDetail: %v", err)
	}
	if detail == nil || detail.QuantityUnit != "GRAM" || len(detail.OpenLots) != 1 {
		t.Fatalf("detail = %+v", detail)
	}
	decEq(t, "detail quantity", detail.Quantity, "10")

	snap, err := portfolio.ComputeNetWorthSnapshot(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: asOf})
	if err != nil {
		t.Fatalf("ComputeNetWorthSnapshot: %v", err)
	}
	decEq(t, "net worth investments", snap.InvestmentsTotal, "4800.00")
	decEq(t, "net worth total", snap.TotalNetWorth, "4800.00")
	decPtrEq(t, "net worth TWR", snap.TWR, "0.200000")

	history, err := portfolio.ComputeNetWorthHistory(ctx, mgr.Queries(), portfolio.NetWorthOptions{ReportingCurrency: "PLN", AsOfDate: asOf})
	if err != nil {
		t.Fatalf("ComputeNetWorthHistory: %v", err)
	}
	if len(history) == 0 {
		t.Fatal("history is empty")
	}
	last := history[len(history)-1]
	decEq(t, "history investments", last.Investments, "4800.00")
	decEq(t, "history total", last.Total, "4800.00")
}

func TestGoldPositionMissingQuoteAndFX(t *testing.T) {
	mgr := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, mgr, db.AccountInput{Name: "Gold Broker", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD"})
	gold := mustInstrument(t, mgr, db.InstrumentInput{
		ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold (g)", AssetClass: "GOLD",
		Currency: "USD", QuantityUnit: "GRAM",
	})
	mustTx(t, mgr, db.TransactionInput{
		AccountID: acc.ID, InstrumentID: &gold.ID, TxType: "BUY", TradeDate: "2025-01-01",
		Quantity: dec("10"), Price: dec("100"), GrossAmount: dec("1000"), Currency: "USD",
	})

	report, err := portfolio.ComputeReport(ctx, mgr.Queries(), portfolio.ReportOptions{ReportingCurrency: "PLN", AsOfDate: asOfPtr("2025-12-31")})
	if err != nil {
		t.Fatalf("ComputeReport missing quote/FX: %v", err)
	}
	if len(report.Positions) != 1 {
		t.Fatalf("positions = %+v", report.Positions)
	}
	pos := report.Positions[0]
	if pos.PriceSource != portfolio.PriceSourceCost {
		t.Errorf("price source = %q, want COST", pos.PriceSource)
	}
	if pos.QuantityUnit != "GRAM" {
		t.Errorf("quantity unit = %q, want GRAM", pos.QuantityUnit)
	}
	decEq(t, "missing fx cost basis", pos.CostBasis, "0.00")
	decEq(t, "missing fx market value", pos.MarketValue, "0.00")
	if len(report.MissingFXCurrencies) != 1 || report.MissingFXCurrencies[0] != "USD" {
		t.Errorf("missing FX = %v, want [USD]", report.MissingFXCurrencies)
	}
}
