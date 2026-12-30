package portfolio_test

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/db"
	"pingfin/internal/portfolio"
)

func mustBondLot(t *testing.T, mgr *db.DBManager, in bonds.BondPurchaseInput) {
	t.Helper()
	if _, err := bonds.CreateBondPurchase(context.Background(), mgr.Queries(), in); err != nil {
		t.Fatalf("CreateBondPurchase: %v", err)
	}
}

func TestStatutoryContributionLimitsTable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		year int
		ike  string
		std  string
		jdg  string
	}{
		{2024, "23472.00", "9388.80", "14083.20"},
		{2025, "26019.00", "10407.60", "15611.40"},
		{2026, "28260.00", "11304.00", "16956.00"},
	}
	for _, c := range cases {
		got, ok := portfolio.StatutoryLimitsForYear(c.year)
		if !ok {
			t.Fatalf("year %d missing from statutory table", c.year)
		}
		if !got.IKE.Equal(mustDec(t, c.ike)) || !got.IKZEStandard.Equal(mustDec(t, c.std)) || !got.IKZEJDG.Equal(mustDec(t, c.jdg)) {
			t.Errorf("year %d limits = %+v", c.year, got)
		}
	}
	if _, ok := portfolio.StatutoryLimitsForYear(2023); ok {
		t.Error("2023 should not be in statutory table")
	}
}

func TestContributionLimitsStandardIKEWithoutDoubleCounting(t *testing.T) {
	t.Parallel()
	mgr := newTestManager(t)
	ikeBrokerage := mustAccount(t, mgr, db.AccountInput{Name: "IKE Brokerage", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	ikeCash := mustAccount(t, mgr, db.AccountInput{Name: "IKE Cash", Broker: "Bank", AccountType: "CASH", TaxWrapper: "IKE", Currency: "PLN"})
	ikeBonds := mustAccount(t, mgr, db.AccountInput{Name: "IKE Bonds", Broker: "PKO", AccountType: "BOND", TaxWrapper: "IKE", Currency: "PLN"})
	stdBrokerage := mustAccount(t, mgr, db.AccountInput{Name: "Std Brokerage", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: ikeBrokerage.ID, TxType: "DEPOSIT", TradeDate: "2024-01-15", GrossAmount: dec("10000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: ikeCash.ID, TxType: "DEPOSIT", TradeDate: "2024-02-01", GrossAmount: dec("1000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: ikeBrokerage.ID, TxType: "DEPOSIT", TradeDate: "2023-12-31", GrossAmount: dec("5000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: ikeBrokerage.ID, TxType: "DEPOSIT", TradeDate: "2024-07-01", GrossAmount: dec("5000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: ikeBrokerage.ID, TxType: "WITHDRAWAL", TradeDate: "2024-03-01", GrossAmount: dec("500.00"), Currency: "PLN"})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{EmissionCode: "EDO0124", SeriesType: bonds.SeriesEDO, PurchaseDate: date("2024-02-10"), Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 600})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{AccountID: &ikeBonds.ID, EmissionCode: "TOS0124", SeriesType: bonds.SeriesTOS, PurchaseDate: date("2024-03-01"), Quantity: 5, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 500})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{AccountID: &ikeBrokerage.ID, EmissionCode: "OTS0124", SeriesType: bonds.SeriesOTS, PurchaseDate: date("2024-04-01"), Quantity: 20, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 400})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{AccountID: &stdBrokerage.ID, EmissionCode: "OTS0224", SeriesType: bonds.SeriesOTS, PurchaseDate: date("2024-04-02"), Quantity: 7, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 400})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{AccountID: &ikeBonds.ID, EmissionCode: "OTS0323", SeriesType: bonds.SeriesOTS, PurchaseDate: date("2023-12-31"), Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 400})
	got, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30")})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Visible() || !got.HasIKE || got.HasIKZE {
		t.Fatalf("presence flags = %+v", got)
	}
	if !got.IKE.Contributed.Equal(dec("12500.00")) {
		t.Errorf("IKE contributed = %s, want 12500.00", got.IKE.Contributed)
	}
	if !got.IKE.Limit.Equal(dec("23472.00")) {
		t.Errorf("IKE limit = %s, want 23472.00", got.IKE.Limit)
	}
	if !got.IKE.Remaining.Equal(dec("10972.00")) {
		t.Errorf("IKE remaining = %s, want 10972.00", got.IKE.Remaining)
	}
	if !got.IKE.PercentUsed.Equal(dec("53.25")) {
		t.Errorf("IKE percent = %s, want 53.25", got.IKE.PercentUsed)
	}
	if got.IKE.OverLimit {
		t.Error("IKE should not be over limit")
	}
}

func TestContributionLimitsIKZEStandardAndJDG(t *testing.T) {
	t.Parallel()
	mgr := newTestManager(t)
	ikze := mustAccount(t, mgr, db.AccountInput{Name: "IKZE", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKZE", Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: ikze.ID, TxType: "DEPOSIT", TradeDate: "2024-02-01", GrossAmount: dec("5000.00"), Currency: "PLN"})
	standard, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30"), IKZEMode: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	if !standard.IKZE.Limit.Equal(dec("9388.80")) || !standard.IKZE.Remaining.Equal(dec("4388.80")) || !standard.IKZE.PercentUsed.Equal(dec("53.25")) {
		t.Fatalf("standard IKZE = %+v", standard.IKZE)
	}
	jdg, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30"), IKZEMode: "jdg"})
	if err != nil {
		t.Fatal(err)
	}
	if !jdg.Visible() || !jdg.HasIKZE || jdg.HasIKE {
		t.Fatalf("jdg presence = %+v", jdg)
	}
	if !jdg.IKZE.Limit.Equal(dec("14083.20")) || !jdg.IKZE.Remaining.Equal(dec("9083.20")) || !jdg.IKZE.PercentUsed.Equal(dec("35.50")) {
		t.Fatalf("JDG IKZE = %+v", jdg.IKZE)
	}
	if !jdg.IKE.Limit.Equal(dec("23472.00")) {
		t.Fatalf("JDG should not change IKE limit: %s", jdg.IKE.Limit)
	}
	if jdg.IKZEMode != portfolio.IKZELimitModeJDG {
		t.Errorf("IKZEMode = %q", jdg.IKZEMode)
	}
}

func TestContributionLimitsMultiCurrencyDeposits(t *testing.T) {
	t.Parallel()
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "IKE Multi", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	seedFXRate(t, mgr, "2024-02-01", "USD", 3_900_000)
	seedFXRate(t, mgr, "2024-02-01", "EUR", 4_300_000)
	usdRate := dec("4.000000")
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2024-02-10", GrossAmount: dec("1000.00"), Currency: "USD", FxRate: &usdRate})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2024-03-15", GrossAmount: dec("500.00"), Currency: "EUR"})
	eurRate := dec("4.500000")
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2024-03-15", GrossAmount: dec("100.00"), Currency: "EUR", FxRate: &eurRate})
	got, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30")})
	if err != nil {
		t.Fatal(err)
	}
	if !got.IKE.Contributed.Equal(dec("6600.00")) {
		t.Errorf("multi-currency IKE contributed = %s, want 6600.00", got.IKE.Contributed)
	}
}

func TestContributionLimitsYearBoundariesAndCustomOverride(t *testing.T) {
	t.Parallel()
	mgr := newTestManager(t)
	acc := mustAccount(t, mgr, db.AccountInput{Name: "IKE Year", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2023-12-31", GrossAmount: dec("1000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2024-01-01", GrossAmount: dec("2000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2024-12-31", GrossAmount: dec("3000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2025-01-01", GrossAmount: dec("4000.00"), Currency: "PLN"})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{EmissionCode: "EDO12", SeriesType: bonds.SeriesEDO, PurchaseDate: date("2023-12-31"), Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 600})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{EmissionCode: "EDO13", SeriesType: bonds.SeriesEDO, PurchaseDate: date("2024-01-01"), Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 600})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{EmissionCode: "EDO14", SeriesType: bonds.SeriesEDO, PurchaseDate: date("2024-12-31"), Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 600})
	mustBondLot(t, mgr, bonds.BondPurchaseInput{EmissionCode: "EDO15", SeriesType: bonds.SeriesEDO, PurchaseDate: date("2025-01-01"), Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 600})
	custom := dec("30000.00")
	cases := []struct {
		asOf   string
		want   string
		limit  string
		custom *decimal.Decimal
	}{
		{"2023-12-31", "2000.00", "30000.00", &custom},
		{"2024-06-30", "3000.00", "23472.00", nil},
		{"2024-12-31", "7000.00", "23472.00", nil},
		{"2025-01-01", "5000.00", "26019.00", nil},
	}
	for _, c := range cases {
		got, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr(c.asOf), IKECustomLimit: c.custom})
		if err != nil {
			t.Fatal(err)
		}
		if got.Year != date(c.asOf).Year() {
			t.Errorf("as_of %s year = %d", c.asOf, got.Year)
		}
		if !got.IKE.Contributed.Equal(mustDec(t, c.want)) {
			t.Errorf("as_of %s contributed = %s, want %s", c.asOf, got.IKE.Contributed, c.want)
		}
		if !got.IKE.Limit.Equal(mustDec(t, c.limit)) {
			t.Errorf("as_of %s limit = %s, want %s", c.asOf, got.IKE.Limit, c.limit)
		}
	}
	futureIKE := dec("50000.00")
	futureIKZE := dec("25000.00")
	future, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{
		AsOfDate: asOfPtr("2027-05-01"), IKECustomLimit: &futureIKE, IKZECustomLimit: &futureIKZE,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !future.IKE.Limit.Equal(dec("50000.00")) || !future.IKZE.Limit.Equal(dec("25000.00")) {
		t.Errorf("future custom limits = IKE %s IKZE %s", future.IKE.Limit, future.IKZE.Limit)
	}
}

func TestContributionLimitsHiddenAndOverLimit(t *testing.T) {
	t.Parallel()
	mgr := newTestManager(t)
	std := mustAccount(t, mgr, db.AccountInput{Name: "Std", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: std.ID, TxType: "DEPOSIT", TradeDate: "2024-02-01", GrossAmount: dec("1000.00"), Currency: "PLN"})
	empty, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30")})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Visible() || empty.HasIKE || empty.HasIKZE {
		t.Fatalf("standard-only portfolio should hide limits: %+v", empty)
	}
	ikze := mustAccount(t, mgr, db.AccountInput{Name: "IKZE Over", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKZE", Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{AccountID: ikze.ID, TxType: "DEPOSIT", TradeDate: "2024-02-01", GrossAmount: dec("10000.00"), Currency: "PLN"})
	over, err := portfolio.ComputeContributionLimits(context.Background(), mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30")})
	if err != nil {
		t.Fatal(err)
	}
	if !over.Visible() || !over.HasIKZE || over.HasIKE {
		t.Fatalf("over presence = %+v", over)
	}
	if !over.IKZE.OverLimit || !over.IKZE.Remaining.Equal(dec("-611.20")) || !over.IKZE.PercentUsed.Equal(dec("106.51")) {
		t.Fatalf("over IKZE = %+v", over.IKZE)
	}
}

func TestContributionLimitsNilQueries(t *testing.T) {
	t.Parallel()
	got, err := portfolio.ComputeContributionLimits(context.Background(), nil, portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Visible() || got.Year != 2024 || !got.IKE.Limit.Equal(dec("23472.00")) || !got.IKZE.Limit.Equal(dec("9388.80")) {
		t.Fatalf("nil queries result = %+v", got)
	}
}

func TestOKIThresholdsMarketValueAndSubLimit(t *testing.T) {
	t.Parallel()
	mgr := newTestManager(t)
	ctx := context.Background()

	okiBroker := mustAccount(t, mgr, db.AccountInput{Name: "OKI Broker", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "OKI", Currency: "PLN"})
	okiCash := mustAccount(t, mgr, db.AccountInput{Name: "OKI Cash", Broker: "mBank", AccountType: "CASH", TaxWrapper: "OKI", Currency: "PLN"})
	inst := mustInstrument(t, mgr, db.InstrumentInput{Ticker: "OKIET", Name: "OKI ETF", AssetClass: "ETF", ExchangeMIC: "XWAR", Currency: "PLN"})

	mustTx(t, mgr, db.TransactionInput{AccountID: okiBroker.ID, TxType: "DEPOSIT", TradeDate: "2024-01-10", GrossAmount: dec("60000.00"), Currency: "PLN"})
	mustTx(t, mgr, db.TransactionInput{
		AccountID: okiBroker.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2024-01-15",
		Quantity: dec("100"), Price: dec("600.00"), GrossAmount: dec("60000.00"), Currency: "PLN",
	})
	if _, err := db.CreateManualPrice(ctx, mgr.Queries(), db.ManualPriceInput{InstrumentID: inst.ID, PriceDate: "2024-02-01", Price: dec("650.00"), Currency: "PLN"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateManualPrice(ctx, mgr.Queries(), db.ManualPriceInput{InstrumentID: inst.ID, PriceDate: "2024-06-01", Price: dec("800.00"), Currency: "PLN"}); err != nil {
		t.Fatal(err)
	}

	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{
		AccountID: okiCash.ID, AsOfDate: "2024-02-01", Currency: "PLN", Balance: dec("10000.00"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := bonds.CreateBondPurchase(ctx, mgr.Queries(), bonds.BondPurchaseInput{
		EmissionCode: "EDO0324OKI", SeriesType: bonds.SeriesEDO,
		PurchaseDate: *asOfPtr("2024-03-01"), Quantity: 160, PurchasePriceMinor: 10_000,
		TaxWrapper: bonds.TaxOKI, FirstPeriodRateBps: 600, MarginBps: 150, EarlyRedemptionFeeMinor: 0,
	}); err != nil {
		t.Fatal(err)
	}

	early, err := portfolio.ComputeContributionLimits(ctx, mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-02-15")})
	if err != nil {
		t.Fatal(err)
	}
	if !early.Visible() || !early.HasOKI {
		t.Fatalf("expected HasOKI on 2024-02-15: %+v", early)
	}
	if !early.OKI.PositionsValue.Equal(dec("65000.00")) || !early.OKI.CashValue.Equal(dec("10000.00")) || !early.OKI.BondsValue.Equal(dec("0.00")) {
		t.Fatalf("early OKI breakdown = %+v", early.OKI)
	}
	if !early.OKI.TotalValue.Equal(dec("75000.00")) || early.OKI.TotalOver || early.OKI.CashBondsOver {
		t.Fatalf("early OKI totals = %+v", early.OKI)
	}

	later, err := portfolio.ComputeContributionLimits(ctx, mgr.Queries(), portfolio.LimitOptions{AsOfDate: asOfPtr("2024-06-30")})
	if err != nil {
		t.Fatal(err)
	}
	if !later.OKI.PositionsValue.Equal(dec("80000.00")) || !later.OKI.CashValue.Equal(dec("10000.00")) {
		t.Fatalf("later OKI positions/cash = %+v", later.OKI)
	}
	if !later.OKI.BondsValue.GreaterThanOrEqual(dec("16000.00")) {
		t.Fatalf("later OKI bonds = %s, want >= 16000.00", later.OKI.BondsValue)
	}
	if !later.OKI.TotalOver || !later.OKI.CashBondsOver {
		t.Fatalf("expected both OKI thresholds exceeded: %+v", later.OKI)
	}
}
