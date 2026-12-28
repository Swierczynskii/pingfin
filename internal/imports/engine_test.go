package imports

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/testdb"
)

func engineDec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("decimal %q: %v", s, err)
	}
	return d
}

func engineOpenSeededDB(t *testing.T) *db.DBManager {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pingfin.db")
	if err := testdb.Create(context.Background(), path); err != nil {
		t.Fatalf("testdb.Create: %v", err)
	}
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func TestInferMarketSymbols(t *testing.T) {
	cases := []struct {
		ticker string
		mic    string
		yf     string
		stooq  *string
	}{
		{"cdr", "xwar", "CDR.WA", strPtr("cdr")},
		{"SAP", "XETR", "SAP.DE", strPtr("sap.de")},
		{"SAP", "XFRA", "SAP.DE", strPtr("sap.de")},
		{"AZN", "XLON", "AZN.L", strPtr("azn.uk")},
		{"MC", "XPAR", "MC.PA", strPtr("mc.fr")},
		{"ASML", "XAMS", "ASML.AS", strPtr("asml.nl")},
		{"AAPL", "XNAS", "AAPL", strPtr("aapl.us")},
		{"IBM", "XNYS", "IBM", strPtr("ibm.us")},
		{"SPY", "ARCX", "SPY", strPtr("spy.us")},
		{"BITCOIN", "XXXX", "BTC-USD", nil},
		{"BTC", "", "BTC-USD", nil},
		{"Ethereum", "XXXX", "ETH-USD", nil},
		{"BTC-USD", "XXXX", "BTC-USD", nil},
		{"DASH", "XNAS", "DASH", strPtr("dash.us")},
		{"XYZ", "XXXX", "XYZ", nil},
		{"XYZ", "", "XYZ", nil},
		{"", "XWAR", "", nil},
	}
	for _, tc := range cases {
		yf, stooq := InferMarketSymbols(tc.ticker, tc.mic)
		if tc.yf == "" {
			if yf != nil || stooq != nil {
				t.Errorf("InferMarketSymbols(%q,%q) = %v,%v want nil,nil", tc.ticker, tc.mic, yf, stooq)
			}
			continue
		}
		if yf == nil || *yf != tc.yf {
			t.Errorf("InferMarketSymbols(%q,%q) yf = %v want %q", tc.ticker, tc.mic, yf, tc.yf)
		}
		if tc.stooq == nil {
			if stooq != nil {
				t.Errorf("InferMarketSymbols(%q,%q) stooq = %q want nil", tc.ticker, tc.mic, *stooq)
			}
		} else if stooq == nil || *stooq != *tc.stooq {
			t.Errorf("InferMarketSymbols(%q,%q) stooq = %v want %q", tc.ticker, tc.mic, stooq, *tc.stooq)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestGetOrCreateCryptoInstrumentDefaults(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	row := &CanonicalRow{
		RowNumber:      2,
		TxType:         "BUY",
		Ticker:         "BITCOIN",
		InstrumentName: "BITCOIN",
		Currency:       "PLN",
		Quantity:       decimal.RequireFromString("1"),
		UnitPrice:      decimal.RequireFromString("100"),
		GrossAmount:    decimal.RequireFromString("100"),
		NetAmount:      decimal.RequireFromString("-100"),
	}
	id, created, err := GetOrCreateInstrument(ctx, mgr.DB(), row)
	if err != nil {
		t.Fatalf("GetOrCreateInstrument: %v", err)
	}
	if id == nil || !created {
		t.Fatalf("id=%v created=%v", id, created)
	}
	var mic, assetClass, currency, yfSymbol, stooqSymbol string
	if err := mgr.DB().QueryRowContext(ctx,
		"SELECT exchange_mic, asset_class, currency, COALESCE(yfinance_symbol, ''), COALESCE(stooq_symbol, '') FROM instruments WHERE id = ?",
		*id).Scan(&mic, &assetClass, &currency, &yfSymbol, &stooqSymbol); err != nil {
		t.Fatal(err)
	}
	if mic != "XXXX" || assetClass != "CRYPTO" || currency != "PLN" || yfSymbol != "BTC-USD" || stooqSymbol != "" {
		t.Fatalf("crypto instrument = mic:%q asset:%q ccy:%q yf:%q stooq:%q", mic, assetClass, currency, yfSymbol, stooqSymbol)
	}
}

func TestCryptoAssetClassImportHelpers(t *testing.T) {
	if got := bossaInferAssetClass("ETH", "Ethereum"); got != "CRYPTO" {
		t.Errorf("bossa crypto asset = %q, want CRYPTO", got)
	}
	if got := xtbMapAssetClass("CRYPTO"); got != "CRYPTO" {
		t.Errorf("xtb crypto asset = %q, want CRYPTO", got)
	}
	if got := bossaInferAssetClass("DASH", "DoorDash Inc."); got != "EQUITY" {
		t.Errorf("equity ticker colliding with crypto alias = %q, want EQUITY", got)
	}
}

func TestPreviewCommitCanonicalRowsWithSymbolInference(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	rows := []*CanonicalRow{{
		RowNumber:       2,
		SourceFile:      "mbank_trades.csv",
		TradeDate:       "2026-01-02",
		TxType:          "BUY",
		AccountName:     "mBank eMakler",
		BrokerName:      "BM mBanku",
		TaxWrapper:      "STANDARD",
		AccountCurrency: "PLN",
		InstrumentName:  "CD Projekt",
		Ticker:          "CDR",
		ISIN:            "PLCDR0000013",
		ExchangeMIC:     "XWAR",
		Quantity:        engineDec(t, "10"),
		UnitPrice:       engineDec(t, "100"),
		GrossAmount:     engineDec(t, "1000"),
		Fee:             engineDec(t, "5"),
		NetAmount:       engineDec(t, "-1005"),
		Currency:        "PLN",
		SourceSlug:      "MBANK",
		ExternalID:      "mbank:order:1",
		Notes:           "Kupno CDR",
	}}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "mbank_trades", "mBank Trades", "MBANK", rows, PreviewOptions{})
	if err != nil {
		t.Fatalf("PreviewCanonicalRows: %v", err)
	}
	if preview.Total != 1 || preview.New != 1 || preview.Duplicates != 0 || preview.Warnings != 0 {
		t.Fatalf("preview counts = %+v", preview)
	}
	if len(preview.AccountsToCreate) != 1 || preview.AccountsToCreate[0] != "mBank eMakler" {
		t.Errorf("accounts to create = %v", preview.AccountsToCreate)
	}
	if len(preview.InstrumentsToCreate) != 1 || preview.InstrumentsToCreate[0] != "CDR" {
		t.Errorf("instruments to create = %v", preview.InstrumentsToCreate)
	}
	var before int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts WHERE name='mBank eMakler'").Scan(&before); err != nil || before != 0 {
		t.Fatalf("preview mutated accounts: before=%d err=%v", before, err)
	}

	result, err := CommitCanonicalRows(ctx, mgr, "mbank_trades", "mBank Trades", "MBANK", rows, CommitOptions{})
	if err != nil {
		t.Fatalf("CommitCanonicalRows: %v", err)
	}
	if result.Inserted != 1 || result.SkippedDuplicates != 0 || result.CreatedAccounts != 1 || result.CreatedInstruments != 1 {
		t.Fatalf("result = %+v", result)
	}
	if len(result.CreatedInstrumentIDs) != 1 || len(result.CreatedInstrumentTickers) != 1 || result.CreatedInstrumentTickers[0] != "CDR" {
		t.Errorf("created instruments = %+v", result)
	}
	var yf, stooq string
	if err := mgr.DB().QueryRowContext(ctx, "SELECT yfinance_symbol, stooq_symbol FROM instruments WHERE ticker='CDR'").Scan(&yf, &stooq); err != nil {
		t.Fatalf("query inferred instrument: %v", err)
	}
	if yf != "CDR.WA" || stooq != "cdr" {
		t.Errorf("symbols = %q/%q, want CDR.WA/cdr", yf, stooq)
	}
	var source string
	if err := mgr.DB().QueryRowContext(ctx, "SELECT source FROM transactions WHERE external_id='mbank:order:1'").Scan(&source); err != nil || source != "MBANK" {
		t.Errorf("tx source = %q err=%v, want MBANK", source, err)
	}

	preview2, err := PreviewCanonicalRows(ctx, mgr.DB(), "mbank_trades", "mBank Trades", "MBANK", rows, PreviewOptions{})
	if err != nil {
		t.Fatalf("re-preview: %v", err)
	}
	if preview2.New != 0 || preview2.Duplicates != 1 || len(preview2.AccountsToCreate) != 0 || len(preview2.InstrumentsToCreate) != 0 {
		t.Errorf("re-preview = %+v", preview2)
	}
	result2, err := CommitCanonicalRows(ctx, mgr, "mbank_trades", "mBank Trades", "MBANK", rows, CommitOptions{})
	if err != nil {
		t.Fatalf("re-commit: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 1 || result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 {
		t.Errorf("re-commit = %+v", result2)
	}
	var txCount int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE external_id='mbank:order:1'").Scan(&txCount); err != nil || txCount != 1 {
		t.Errorf("txCount = %d err=%v, want 1", txCount, err)
	}
}

func TestCanonicalOccurrenceIndexOfIdenticalRows(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	makeRow := func() *CanonicalRow {
		return &CanonicalRow{
			RowNumber:       2,
			TradeDate:       "2026-01-05",
			TxType:          "DEPOSIT",
			AccountName:     "Generic Cash",
			BrokerName:      "Generic Broker",
			TaxWrapper:      "STANDARD",
			AccountCurrency: "PLN",
			GrossAmount:     engineDec(t, "500"),
			NetAmount:       engineDec(t, "500"),
			Currency:        "PLN",
			SourceSlug:      "GENERIC_CSV",
			Notes:           "Wpłata",
		}
	}
	rows := []*CanonicalRow{makeRow(), makeRow()}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic_csv", "Generic CSV", "GENERIC_CSV", rows, PreviewOptions{})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.New != 2 || rows[0].OccurrenceIndex != 0 || rows[1].OccurrenceIndex != 1 {
		t.Fatalf("occurrences = %d,%d preview=%+v", rows[0].OccurrenceIndex, rows[1].OccurrenceIndex, preview)
	}
	if rows[0].ImportHash == rows[1].ImportHash || rows[0].ImportHash == "" {
		t.Fatalf("hashes must differ and be non-empty: %q %q", rows[0].ImportHash, rows[1].ImportHash)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic_csv", "Generic CSV", "GENERIC_CSV", rows, CommitOptions{})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if result.Inserted != 2 || result.CreatedAccounts != 1 || result.CreatedInstruments != 0 {
		t.Errorf("commit result = %+v", result)
	}
	result2, err := CommitCanonicalRows(ctx, mgr, "generic_csv", "Generic CSV", "GENERIC_CSV", rows, CommitOptions{})
	if err != nil {
		t.Fatalf("re-commit: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 2 {
		t.Errorf("re-commit result = %+v", result2)
	}
}

func TestCanonicalCommitAccountIDOverride(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	accountID := int64(1)
	row := &CanonicalRow{
		RowNumber:   2,
		TradeDate:   "2026-02-01",
		TxType:      "DEPOSIT",
		AccountName: "Should Not Be Created",
		BrokerName:  "Should Not Matter",
		GrossAmount: engineDec(t, "100"),
		NetAmount:   engineDec(t, "100"),
		Currency:    "PLN",
		SourceSlug:  "GENERIC_CSV",
	}
	rows := []*CanonicalRow{row}
	opts := CommitOptions{AccountID: &accountID, TaxWrapper: "IKE"}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic_csv", "Generic CSV", "GENERIC_CSV", rows, PreviewOptions{AccountID: &accountID, TaxWrapper: "IKE"})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.AccountsToCreate) != 0 {
		t.Errorf("AccountsToCreate = %v, want empty", preview.AccountsToCreate)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic_csv", "Generic CSV", "GENERIC_CSV", rows, opts)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if result.Inserted != 1 || result.CreatedAccounts != 0 || len(result.CreatedAccountNames) != 0 {
		t.Errorf("result = %+v", result)
	}
	var insertedAccountID int64
	if err := mgr.DB().QueryRowContext(ctx, "SELECT account_id FROM transactions WHERE import_hash = ?", row.ImportHash).Scan(&insertedAccountID); err != nil {
		t.Fatalf("query tx: %v", err)
	}
	if insertedAccountID != accountID {
		t.Errorf("account_id = %d, want %d", insertedAccountID, accountID)
	}
	var shouldNotCreate int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts WHERE name='Should Not Be Created'").Scan(&shouldNotCreate); err != nil || shouldNotCreate != 0 {
		t.Errorf("override account created: count=%d err=%v", shouldNotCreate, err)
	}
}

func TestCanonicalWarningsAndSkippedRows(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	rows := []*CanonicalRow{
		{RowNumber: 2, TradeDate: "2026-03-01", TxType: "DEPOSIT", AccountName: "Warn Account", GrossAmount: engineDec(t, "10"), NetAmount: engineDec(t, "10"), Currency: "PLN", SourceSlug: "GENERIC_CSV", Warning: "unknown action"},
		{RowNumber: 3, TradeDate: "2026-03-01", TxType: "DEPOSIT", AccountName: "Warn Account", GrossAmount: engineDec(t, "10"), NetAmount: engineDec(t, "10"), Currency: "PLN", SourceSlug: "GENERIC_CSV", Status: RowStatusSkipped},
	}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic_csv", "Generic CSV", "GENERIC_CSV", rows, PreviewOptions{})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.Warnings != 1 || preview.Skipped != 1 || preview.New != 0 || len(preview.WarningMessages) != 1 {
		t.Errorf("preview = %+v", preview)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic_csv", "Generic CSV", "GENERIC_CSV", rows, CommitOptions{})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if result.Inserted != 0 || result.SkippedWarnings != 2 || len(result.Warnings) != 1 {
		t.Errorf("result = %+v", result)
	}
}
