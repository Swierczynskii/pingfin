package db

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func mustAccount(t *testing.T, ctx context.Context, mgr *DBManager, in AccountInput) *Account {
	t.Helper()
	a, err := CreateAccount(ctx, mgr.Queries(), in)
	if err != nil {
		t.Fatalf("CreateAccount(%s): %v", in.Name, err)
	}
	return a
}

func mustInstrument(t *testing.T, ctx context.Context, mgr *DBManager, in InstrumentInput) *Instrument {
	t.Helper()
	v, err := CreateInstrument(ctx, mgr.Queries(), in)
	if err != nil {
		t.Fatalf("CreateInstrument(%s): %v", in.Ticker, err)
	}
	return v
}

func TestAccountsCRUDAndConflicts(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	for _, w := range TaxWrappers {
		mustAccount(t, ctx, mgr, AccountInput{
			Name: "Portfolio " + w, Broker: "DM BOŚ", AccountType: "brokerage",
			TaxWrapper: strings.ToLower(w), Currency: "pln", Notes: "n",
		})
	}
	accounts, err := ListAccounts(ctx, mgr.Queries(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 4 {
		t.Fatalf("accounts = %d", len(accounts))
	}
	ike := accounts[0]
	for _, a := range accounts {
		if a.TaxWrapper == "IKE" {
			ike = a
		}
	}
	if ike.Currency != "PLN" || !ike.Active || ike.IsArchived {
		t.Fatalf("ike account = %+v", ike)
	}
	_, err = CreateAccount(ctx, mgr.Queries(), AccountInput{Name: ike.Name, Broker: "X", AccountType: "CASH", Currency: "PLN"})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate err = %v, want ErrConflict", err)
	}
	if _, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "Bad", Broker: "X", AccountType: "CASH", TaxWrapper: "ROTH", Currency: "PLN"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad wrapper err = %v", err)
	}
	if _, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "Bad2", Broker: "  ", AccountType: "CASH", Currency: "PLN"}); err == nil || !strings.Contains(err.Error(), "broker is required.") {
		t.Fatalf("missing broker err = %v", err)
	}
	archived := false
	updated, err := UpdateAccount(ctx, mgr.Queries(), ike.ID, AccountInput{
		Name: "Renamed", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKZE",
		Currency: "EUR", Notes: "", Active: &archived,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "Renamed" || updated.TaxWrapper != "IKZE" || updated.Active || !updated.IsArchived {
		t.Fatalf("updated = %+v", updated)
	}
	active, err := ListAccounts(ctx, mgr.Queries(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 3 {
		t.Fatalf("active count = %d", len(active))
	}
	if _, err := UpdateAccount(ctx, mgr.Queries(), 99999, AccountInput{Name: "X", Broker: "Y", AccountType: "CASH", Currency: "PLN"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing err = %v", err)
	}
	if got, err := GetAccount(ctx, mgr.Queries(), 99999); got != nil || err != nil {
		t.Fatalf("get missing = %v %v", got, err)
	}
	if err := DeleteAccount(ctx, mgr.Queries(), 99999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing err = %v", err)
	}
}

func TestInstrumentsCRUDAndValidation(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	isin := "plopttc00011"
	inst := mustInstrument(t, ctx, mgr, InstrumentInput{
		ISIN: &isin, ExchangeMIC: "xwar", Ticker: "CDR", Name: "CD Projekt S.A.",
		AssetClass: "equity", Currency: "pln", PreferredProvider: "",
	})
	if inst.ISIN == nil || *inst.ISIN != "PLOPTTC00011" || inst.ExchangeMIC != "XWAR" {
		t.Fatalf("inst = %+v", inst)
	}
	if _, err := CreateInstrument(ctx, mgr.Queries(), InstrumentInput{ExchangeMIC: "XWAR", Ticker: "CDR", Name: "Dup", AssetClass: "ETF", Currency: "PLN"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup err = %v", err)
	}
	badIsin := "BAD"
	if _, err := CreateInstrument(ctx, mgr.Queries(), InstrumentInput{ISIN: &badIsin, ExchangeMIC: "WA", Ticker: "X", Name: "Y", AssetClass: "ETF", Currency: "PLN"}); err == nil ||
		!strings.Contains(err.Error(), "ISIN must be 12") {
		t.Fatalf("bad isin err = %v", err)
	}
	if _, err := CreateInstrument(ctx, mgr.Queries(), InstrumentInput{ExchangeMIC: "WA", Ticker: "X", Name: "Y", AssetClass: "ETF", Currency: "PLN"}); err == nil ||
		!strings.Contains(err.Error(), "Exchange MIC must be a 4-character code") {
		t.Fatalf("bad mic err = %v", err)
	}
	updated, err := UpdateInstrument(ctx, mgr.Queries(), inst.ID, InstrumentInput{
		ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt Updated", AssetClass: "EQUITY",
		Currency: "PLN", PreferredProvider: "YFINANCE",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ISIN != nil || updated.PreferredProvider != "YFINANCE" {
		t.Fatalf("updated = %+v", updated)
	}
	if err := DeleteInstrument(ctx, mgr.Queries(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetInstrument(ctx, mgr.Queries(), inst.ID); got != nil {
		t.Fatalf("deleted instrument still present: %+v", got)
	}
}

func TestInstrumentQuantityUnitGoldAndCacheClear(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()

	if _, err := CreateInstrument(ctx, q, InstrumentInput{
		ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold (g)", AssetClass: "GOLD",
		Currency: "USD", QuantityUnit: "ounce",
	}); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "quantity_unit") {
		t.Fatalf("bad quantity_unit err = %v", err)
	}

	defaultUnit := mustInstrument(t, ctx, mgr, InstrumentInput{
		ExchangeMIC: "XNAS", Ticker: "AAPL", Name: "Apple", AssetClass: "EQUITY", Currency: "USD",
	})
	if defaultUnit.QuantityUnit != "UNIT" {
		t.Fatalf("default quantity_unit = %q, want UNIT", defaultUnit.QuantityUnit)
	}

	gold := mustInstrument(t, ctx, mgr, InstrumentInput{
		ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold (g)", AssetClass: "GOLD",
		Currency: "USD", QuantityUnit: " gram ",
	})
	if gold.AssetClass != "GOLD" || gold.QuantityUnit != "GRAM" {
		t.Fatalf("gold instrument = %+v", gold)
	}
	if _, err := mgr.DB().ExecContext(ctx,
		"INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2026-01-02', 100000000, 'USD', 'YFINANCE')", gold.ID); err != nil {
		t.Fatalf("seed market price: %v", err)
	}
	if _, err := WriteLiveQuotes(ctx, mgr, []LiveQuoteInput{{
		InstrumentID: gold.ID, PriceMicros: 100_000_000, Currency: "USD", Source: "YFINANCE",
		QuotedAt: "2026-01-02T15:00:00Z", FetchedAt: "2026-01-02T15:00:05Z",
	}}); err != nil {
		t.Fatalf("seed live quote: %v", err)
	}
	countCaches := func() (int, int) {
		t.Helper()
		var prices, quotes int
		if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM market_prices WHERE instrument_id = ?", gold.ID).Scan(&prices); err != nil {
			t.Fatal(err)
		}
		if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM live_quotes WHERE instrument_id = ?", gold.ID).Scan(&quotes); err != nil {
			t.Fatal(err)
		}
		return prices, quotes
	}

	updated, err := UpdateInstrument(ctx, q, gold.ID, InstrumentInput{
		ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold Renamed", AssetClass: "GOLD",
		Currency: "USD", QuantityUnit: "GRAM", PreferredProvider: "AUTO",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.QuantityUnit != "GRAM" {
		t.Fatalf("updated = %+v", updated)
	}
	if prices, quotes := countCaches(); prices != 1 || quotes != 1 {
		t.Fatalf("same-unit update cleared caches: prices=%d quotes=%d", prices, quotes)
	}

	updated, err = UpdateInstrument(ctx, q, gold.ID, InstrumentInput{
		ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold (g)", AssetClass: "GOLD",
		Currency: "USD", QuantityUnit: "TROY_OZ", PreferredProvider: "AUTO",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.QuantityUnit != "TROY_OZ" {
		t.Fatalf("updated unit = %q, want TROY_OZ", updated.QuantityUnit)
	}
	if prices, quotes := countCaches(); prices != 0 || quotes != 0 {
		t.Fatalf("unit change did not clear caches: prices=%d quotes=%d", prices, quotes)
	}
}

func TestTransactionsScaledIntsAndGuards(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, ctx, mgr, AccountInput{Name: "Bossa IKE", Broker: "DM BOŚ", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	inst := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XETR", Ticker: "VWCE", Name: "Vanguard FTSE All-World", AssetClass: "ETF", Currency: "EUR"})

	fx := decimalDec("4.251234")
	created, err := CreateTransaction(ctx, mgr.Queries(), TransactionInput{
		AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "buy",
		TradeDate: "2026-12-01", SettlementDate: strPtrForTest("2026-12-03"),
		Quantity: decimalDec("12.34567890"), Price: decimalDec("145.678901"),
		GrossAmount: decimalDec("1798.51"), Fee: decimalDec("4.99"), Tax: decimalDec("0.00"),
		Currency: "eur", FxRate: &fx, Notes: "Zakup ETF",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.QuantityE8 != 1_234_567_890 || created.UnitPriceMicros != 145_678_901 ||
		created.GrossAmountMinor != 179_851 || created.FeeMinor != 499 || created.TaxMinor != 0 ||
		created.NetAmountMinor != 179_352 || created.FxRateE6 == nil || *created.FxRateE6 != 4_251_234 ||
		created.Source != "MANUAL" {
		t.Fatalf("created = %+v", created)
	}
	if created.InstrumentLabel == nil || *created.InstrumentLabel != "VWCE (XETR)" {
		t.Fatalf("label = %+v", created.InstrumentLabel)
	}
	if err := DeleteAccount(ctx, mgr.Queries(), acc.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete referenced account err = %v", err)
	}
	if _, err := CreateTransaction(ctx, mgr.Queries(), TransactionInput{
		AccountID: 777, TxType: "DEPOSIT", TradeDate: "2026-12-02",
		GrossAmount: decimalDec("1"), Currency: "PLN",
	}); err == nil || !strings.Contains(err.Error(), "Account 777 does not exist") {
		t.Fatalf("fk err = %v", err)
	}
	gross, err := ParseDecimalValue("1000,50", "gross_amount", 2, true, true, new(decimal.Decimal))
	if err != nil || !gross.Equal(decimalDec("1000.50")) {
		t.Fatalf("comma parse = %v err=%v", gross, err)
	}
	if _, err := ParseDecimalValue("not-a-decimal", "gross_amount", 2, true, true, nil); err == nil {
		t.Fatal("expected invalid decimal error")
	}
	if _, err := ParseDecimalValue("-5.00", "fee", 2, false, true, nil); err == nil || !strings.Contains(err.Error(), "must be >= 0") {
		t.Fatalf("negative fee err = %v", err)
	}
	if _, err := ParseDecimalValue("1.234", "gross_amount", 2, true, true, nil); err == nil || !strings.Contains(err.Error(), "at most 2 decimal places") {
		t.Fatalf("too many places err = %v", err)
	}
	updated, err := UpdateTransaction(ctx, mgr.Queries(), created.ID, TransactionInput{
		AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2026-12-02",
		GrossAmount: gross, Currency: "PLN", Notes: "Wpłata własna",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.InstrumentID != nil || updated.GrossAmountMinor != 100_050 || updated.NetAmountMinor != 100_050 || updated.FxRateE6 != nil {
		t.Fatalf("updated = %+v", updated)
	}
	if err := DeleteTransaction(ctx, mgr.Queries(), created.ID); err != nil {
		t.Fatal(err)
	}
	if err := DeleteTransaction(ctx, mgr.Queries(), created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("re-delete err = %v", err)
	}
}

func TestCashBalancesAndManualPrices(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, ctx, mgr, AccountInput{Name: "Cash Vault", Broker: "PKO", AccountType: "CASH", Currency: "PLN"})
	cb, err := CreateCashBalance(ctx, mgr.Queries(), CashBalanceInput{
		AccountID: acc.ID, AsOfDate: "2026-12-04", Currency: "PLN",
		Balance: decimalDec("15420.75"), Notes: "Month end",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cb.BalanceMinor != 1_542_075 || !cb.Balance.Equal(decimalDec("15420.75")) {
		t.Fatalf("cb = %+v", cb)
	}
	if _, err := CreateCashBalance(ctx, mgr.Queries(), CashBalanceInput{
		AccountID: acc.ID, AsOfDate: "2026-12-04", Currency: "PLN", Balance: decimalDec("100.00"),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup cash err = %v", err)
	}
	updated, err := UpdateCashBalance(ctx, mgr.Queries(), cb.ID, CashBalanceInput{
		AccountID: acc.ID, AsOfDate: "2026-12-04", Currency: "PLN", Balance: decimalDec("16000.00"), Notes: "Reconciled",
	})
	if err != nil || updated.BalanceMinor != 1_600_000 {
		t.Fatalf("updated = %+v err=%v", updated, err)
	}
	if err := DeleteCashBalance(ctx, mgr.Queries(), cb.ID); err != nil {
		t.Fatal(err)
	}

	cdr := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt", AssetClass: "EQUITY", Currency: "PLN"})
	if _, err := CreateManualPrice(ctx, mgr.Queries(), ManualPriceInput{
		InstrumentID: cdr.ID, PriceDate: "2026-12-04", Price: decimal.Zero, Currency: "PLN",
	}); err == nil || !strings.Contains(err.Error(), "must be non-zero") {
		t.Fatalf("zero price err = %v", err)
	}
	mp, err := CreateManualPrice(ctx, mgr.Queries(), ManualPriceInput{
		InstrumentID: cdr.ID, PriceDate: "2026-12-04", Price: decimalDec("161.250000"), Currency: "PLN",
	})
	if err != nil {
		t.Fatal(err)
	}
	if mp.PriceMicros != 161_250_000 || !mp.Price.Equal(decimalDec("161.25")) {
		t.Fatalf("mp = %+v", mp)
	}
	if _, err := CreateManualPrice(ctx, mgr.Queries(), ManualPriceInput{
		InstrumentID: cdr.ID, PriceDate: "2026-12-04", Price: decimalDec("1"), Currency: "PLN",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup mp err = %v", err)
	}
	upd, err := UpdateManualPrice(ctx, mgr.Queries(), mp.ID, ManualPriceInput{
		InstrumentID: cdr.ID, PriceDate: "2026-12-04", Price: decimalDec("163.50"), Currency: "PLN",
	})
	if err != nil || !upd.Price.Equal(decimalDec("163.5")) {
		t.Fatalf("upd = %+v err=%v", upd, err)
	}
	if err := DeleteManualPrice(ctx, mgr.Queries(), mp.ID); err != nil {
		t.Fatal(err)
	}
}

func TestEffectivePricePrecedence(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	cdr := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt", AssetClass: "EQUITY", Currency: "PLN"})
	pko := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "PKO", Name: "PKO BP", AssetClass: "EQUITY", Currency: "PLN"})
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source, fetched_at) VALUES
			(?, '2026-12-03', 150000000, 'PLN', 'YFINANCE', '2026-12-03T18:00:00Z'),
			(?, '2026-12-04', 152000000, 'PLN', 'YFINANCE', '2026-12-04T18:00:00Z'),
			(?, '2026-12-04', 58500000,  'PLN', 'YFINANCE', '2026-12-04T18:05:00Z')`,
		cdr.ID, cdr.ID, pko.ID); err != nil {
		t.Fatalf("seed market prices: %v", err)
	}
	effFor := func(asOf string, id int64) *EffectivePrice {
		t.Helper()
		rows, err := GetLatestEffectivePrices(ctx, mgr.Queries(), asOf)
		if err != nil {
			t.Fatalf("effective prices asof %q: %v", asOf, err)
		}
		for i := range rows {
			if rows[i].InstrumentID == id {
				return &rows[i]
			}
		}
		return nil
	}
	before := effFor("2026-12-04", cdr.ID)
	if before == nil || !before.Price.Equal(decimalDec("152")) || before.Source != "YFINANCE" || before.IsManual {
		t.Fatalf("before = %+v", before)
	}
	if _, err := CreateManualPrice(ctx, mgr.Queries(), ManualPriceInput{
		InstrumentID: cdr.ID, PriceDate: "2026-12-04", Price: decimalDec("161.250000"),
		Currency: "PLN", Notes: "OTC override",
	}); err != nil {
		t.Fatal(err)
	}
	eff := effFor("2026-12-04", cdr.ID)
	if eff == nil || !eff.Price.Equal(decimalDec("161.25")) || eff.PriceMicros != 161_250_000 || eff.Source != "MANUAL" || !eff.IsManual {
		t.Fatalf("eff = %+v", eff)
	}
	prev := effFor("2026-12-03", cdr.ID)
	if prev == nil || !prev.Price.Equal(decimalDec("150")) || prev.IsManual {
		t.Fatalf("prev = %+v", prev)
	}
	if got := effFor("2026-12-01", cdr.ID); got != nil {
		t.Fatalf("early asof = %v, want nil", got)
	}
	latest := effFor("", cdr.ID)
	if latest == nil || !latest.IsManual || !latest.Price.Equal(decimalDec("161.25")) {
		t.Fatalf("latest CDR = %+v", latest)
	}
	pkoEff := effFor("", pko.ID)
	if pkoEff == nil || pkoEff.IsManual || !pkoEff.Price.Equal(decimalDec("58.5")) || pkoEff.Source != "YFINANCE" {
		t.Fatalf("latest PKO = %+v", pkoEff)
	}
	var count int
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM market_prices").Scan(&count); err != nil || count != 3 {
		t.Fatalf("market_prices count = %d err=%v", count, err)
	}
}

func TestFormatDecimalParity(t *testing.T) {
	cases := map[string]string{
		"161.250000":  "161.25",
		"152":         "152.00",
		"12.34567890": "12.3456789",
		"0.5":         "0.50",
		"1000.50":     "1000.50",
	}
	for in, want := range cases {
		if got := FormatDecimalPlaces(decimalDec(in), 2, 8); got != want {
			t.Errorf("FormatDecimalPlaces(%s, 2, 8) = %q want %q", in, got, want)
		}
	}
}

func strPtrForTest(s string) *string { return &s }

var _ = errors.Is
