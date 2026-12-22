package imports

import (
	"context"
	"path/filepath"
	"testing"

	"pingfin/internal/db"
)

func mbankTestImporter(t *testing.T, id string) Importer {
	t.Helper()
	imp := DefaultRegistry().ImporterByID(id)
	if imp == nil {
		t.Fatalf("importer %q not registered in DefaultRegistry", id)
	}
	return imp
}

func mbankTradesCSV() string {
	return "Czas transakcji;Papier;Giełda;K/S;Liczba;Kurs;Waluta;Prowizja;Waluta;Wartość;Waluta\n" +
		"29.12.2025 12:49;IZ0836;WWA-GPW;K;3;990,29;PLN;5,64;PLN;2 970,87;PLN\n" +
		"30.12.2025 09:30;AAPL;USA-NASDAQ;K;2;1 250,50;USD;0,00;USD;2 501,00;USD\n" +
		"31.12.2025 10:15;AZN;GBR-LSE;K;10;12,00;GBX;5,00;GBX;120,00;GBX\n" +
		"02.01.2026 11:00;AZN;GBR-LSE;S;5;15,00;GBX;2,50;GBX;75,00;GBX\n" +
		"Suma;;;;;;;;;;\n"
}

func mbankCashCSV() string {
	return "Data operacji;Opis operacji;Kwota operacji;Waluta;Podatek;Papier;Szczegóły\n" +
		"15.01.2026;Dywidenda;180,00;PLN;30,00;CDR;Dywidenda CDR\n" +
		"16.01.2026;Podatek od dywidendy;-30,00;PLN;;CDR;WHT\n" +
		"17.01.2026;Opłata za prowadzenie;-10,00;PLN;;;Opłata\n" +
		"18.01.2026;Wpłata;1 000,00;PLN;;;Wpłata\n" +
		"19.01.2026;Wypłata;-200,00;PLN;;;Wypłata\n" +
		"Suma;;;;;;\n"
}

func mbankMustExtractCSV(t *testing.T, filename, content string) ExtractedFile {
	t.Helper()
	file, err := ExtractCSV(filename, []byte(content))
	if err != nil {
		t.Fatalf("ExtractCSV %s: %v", filename, err)
	}
	return file
}

func mbankRunImport(t *testing.T, payload string) *db.DBManager {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	imp := mbankTestImporter(t, "mbank_trades")
	file := mbankMustExtractCSV(t, "trades.csv", payload)
	if _, err := imp.Commit(context.Background(), mgr, []ExtractedFile{file}, CommitOptions{}); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	return mgr
}

func TestMBankTradesProfileParseAndImport(t *testing.T) {
	ctx := context.Background()
	imp := mbankTestImporter(t, "mbank_trades")
	file := mbankMustExtractCSV(t, "mbank_trades.csv", mbankTradesCSV())
	rows, warnings, err := imp.Parse(file)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}
	buy := rows[0]
	if buy.TradeDate != "2025-12-29" || buy.TxType != "BUY" || buy.Ticker != "IZ0836" || buy.ExchangeMIC != "XWAR" ||
		buy.Quantity.String() != "3" || buy.UnitPrice.String() != "990.29" || buy.GrossAmount.String() != "2970.87" ||
		buy.Fee.String() != "5.64" || buy.NetAmount.String() != "-2976.51" || buy.Currency != "PLN" {
		t.Errorf("IZ0836 buy row = %+v", buy)
	}
	us := rows[1]
	if us.Currency != "USD" || us.ExchangeMIC != "XNAS" || us.GrossAmount.String() != "2501" || us.NetAmount.String() != "-2501" || us.Ticker != "AAPL" {
		t.Errorf("AAPL row = %+v", us)
	}
	gbxBuy := rows[2]
	if gbxBuy.Currency != "GBP" || gbxBuy.ExchangeMIC != "XLON" || gbxBuy.UnitPrice.String() != "0.12" ||
		gbxBuy.GrossAmount.String() != "1.2" || gbxBuy.Fee.String() != "0.05" || gbxBuy.NetAmount.String() != "-1.25" {
		t.Errorf("AZN GBX buy row = %+v", gbxBuy)
	}
	gbxSell := rows[3]
	if gbxSell.TxType != "SELL" || gbxSell.Currency != "GBP" || gbxSell.GrossAmount.String() != "0.75" ||
		gbxSell.Fee.String() != "0.025" || gbxSell.NetAmount.String() != "0.725" {
		t.Errorf("AZN GBX sell row = %+v", gbxSell)
	}

	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	result, err := imp.Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if result.Inserted != 4 || result.CreatedAccounts != 1 || result.CreatedInstruments != 3 {
		t.Fatalf("result = %+v", result)
	}
	checkSymbol := func(ticker, yf, stooq string) {
		t.Helper()
		var gotYF, gotStooq string
		if err := mgr.DB().QueryRowContext(ctx, "SELECT yfinance_symbol, stooq_symbol FROM instruments WHERE ticker = ?", ticker).Scan(&gotYF, &gotStooq); err != nil {
			t.Fatalf("instrument %s: %v", ticker, err)
		}
		if gotYF != yf || gotStooq != stooq {
			t.Errorf("instrument %s symbols = %q/%q, want %q/%q", ticker, gotYF, gotStooq, yf, stooq)
		}
	}
	checkSymbol("IZ0836", "IZ0836.WA", "iz0836")
	checkSymbol("AAPL", "AAPL", "aapl.us")
	checkSymbol("AZN", "AZN.L", "azn.uk")
	var accountName string
	if err := mgr.DB().QueryRowContext(ctx, "SELECT name FROM accounts").Scan(&accountName); err != nil {
		t.Fatal(err)
	}
	if accountName != "mBank eMakler" {
		t.Errorf("account name = %q", accountName)
	}
	result2, err := imp.Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
	if err != nil {
		t.Fatalf("re-commit: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 4 || result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 {
		t.Errorf("re-commit = %+v", result2)
	}
}

func TestMBankTradesCP1250AndUTF8BOMImportIdentically(t *testing.T) {
	csvText := "Czas transakcji;Papier;Giełda;K/S;Liczba;Kurs;Waluta;Prowizja;Waluta;Wartość;Waluta\n" +
		"29.12.2025 12:49;IZ0836;WWA-GPW;Sprzedaż;3;990,29;PLN;5,64;PLN;2 970,87;PLN\n"
	cp1250 := encodeTableText(csvText, &windows1250Table)
	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte(csvText)...)

	fileWin, err := ExtractCSV("win.csv", cp1250)
	if err != nil {
		t.Fatalf("ExtractCSV cp1250: %v", err)
	}
	fileBOM, err := ExtractCSV("bom.csv", bom)
	if err != nil {
		t.Fatalf("ExtractCSV bom: %v", err)
	}
	if fileWin.Tables[0].Encoding != EncodingWindows1250 || fileBOM.Tables[0].Encoding != EncodingUTF8BOM {
		t.Fatalf("encodings = %q / %q", fileWin.Tables[0].Encoding, fileBOM.Tables[0].Encoding)
	}
	imp := mbankTestImporter(t, "mbank_trades")
	rowsWin, _, err := imp.Parse(fileWin)
	if err != nil {
		t.Fatalf("Parse cp1250: %v", err)
	}
	rowsBOM, _, err := imp.Parse(fileBOM)
	if err != nil {
		t.Fatalf("Parse bom: %v", err)
	}
	if len(rowsWin) != 1 || len(rowsBOM) != 1 {
		t.Fatalf("row counts = %d / %d", len(rowsWin), len(rowsBOM))
	}
	w, b := rowsWin[0], rowsBOM[0]
	if w.TxType != "SELL" || b.TxType != "SELL" || w.TradeDate != b.TradeDate || w.Ticker != b.Ticker ||
		w.Currency != b.Currency || !w.NetAmount.Equal(b.NetAmount) || !w.GrossAmount.Equal(b.GrossAmount) ||
		w.ExchangeMIC != b.ExchangeMIC {
		t.Errorf("parsed rows differ: win=%+v bom=%+v", w, b)
	}
	mgrWin := mbankRunImport(t, string(cp1250))
	mgrBOM := mbankRunImport(t, string(bom))
	var winNet, bomNet int64
	if err := mgrWin.DB().QueryRow("SELECT net_amount_minor FROM transactions").Scan(&winNet); err != nil {
		t.Fatal(err)
	}
	if err := mgrBOM.DB().QueryRow("SELECT net_amount_minor FROM transactions").Scan(&bomNet); err != nil {
		t.Fatal(err)
	}
	if winNet != bomNet || winNet != 296523 {
		t.Errorf("net amounts win=%d bom=%d, want equal 296523", winNet, bomNet)
	}
}

func TestMBankCashHistoryProfile(t *testing.T) {
	ctx := context.Background()
	imp := mbankTestImporter(t, "mbank_cash")
	file := mbankMustExtractCSV(t, "cash.csv", mbankCashCSV())
	rows, warnings, err := imp.Parse(file)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want 5", len(rows))
	}
	wantTypes := []string{"DIVIDEND", "TAX", "FEE", "DEPOSIT", "WITHDRAWAL"}
	for i, want := range wantTypes {
		if rows[i].TxType != want {
			t.Errorf("row %d TxType = %q, want %q", i, rows[i].TxType, want)
		}
	}
	div := rows[0]
	if div.GrossAmount.String() != "180" || div.Tax.String() != "30" || div.NetAmount.String() != "150" || div.Ticker != "CDR" {
		t.Errorf("dividend = %+v", div)
	}
	tax := rows[1]
	if tax.Tax.String() != "30" || tax.NetAmount.String() != "-30" {
		t.Errorf("standalone tax = %+v", tax)
	}
	fee := rows[2]
	if fee.Fee.String() != "10" || fee.NetAmount.String() != "-10" {
		t.Errorf("fee = %+v", fee)
	}
	if rows[3].NetAmount.String() != "1000" || rows[4].NetAmount.String() != "-200" {
		t.Errorf("deposit/withdrawal net = %s / %s", rows[3].NetAmount, rows[4].NetAmount)
	}

	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	result, err := imp.Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if result.Inserted != 5 || result.CreatedAccounts != 1 || result.CreatedInstruments != 1 {
		t.Fatalf("result = %+v", result)
	}
	result2, err := imp.Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 5 {
		t.Errorf("re-commit = %+v", result2)
	}
}

func TestMBankCombinedTradesAndCashMultiFile(t *testing.T) {
	ctx := context.Background()
	tradesImp := mbankTestImporter(t, "mbank_trades")
	cashImp := mbankTestImporter(t, "mbank_cash")
	tradesFile := mbankMustExtractCSV(t, "mbank_trades.csv", mbankTradesCSV())
	cashFile := mbankMustExtractCSV(t, "mbank_cash.csv", mbankCashCSV())
	tradesRows, _, err := tradesImp.Parse(tradesFile)
	if err != nil {
		t.Fatal(err)
	}
	cashRows, _, err := cashImp.Parse(cashFile)
	if err != nil {
		t.Fatal(err)
	}
	combined := append(append([]*CanonicalRow{}, tradesRows...), cashRows...)
	if len(combined) != 9 {
		t.Fatalf("combined rows = %d, want 9", len(combined))
	}

	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "mbank", "mBank", "MBANK", combined, PreviewOptions{})
	if err != nil {
		t.Fatalf("PreviewCanonicalRows: %v", err)
	}
	if preview.Total != 9 || preview.New != 9 || preview.Warnings != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.AccountsToCreate) != 1 || preview.AccountsToCreate[0] != "mBank eMakler" {
		t.Errorf("accounts to create = %v", preview.AccountsToCreate)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "mbank", "mBank", "MBANK", combined, CommitOptions{})
	if err != nil {
		t.Fatalf("CommitCanonicalRows: %v", err)
	}
	if result.Inserted != 9 || result.CreatedAccounts != 1 || result.CreatedInstruments != 4 {
		t.Fatalf("result = %+v", result)
	}
	var accountCount int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts").Scan(&accountCount); err != nil || accountCount != 1 {
		t.Errorf("accounts = %d err=%v, want 1", accountCount, err)
	}

	retryTrades, _, err := tradesImp.Parse(tradesFile)
	if err != nil {
		t.Fatal(err)
	}
	retryCash, _, err := cashImp.Parse(cashFile)
	if err != nil {
		t.Fatal(err)
	}
	retryCombined := append(append([]*CanonicalRow{}, retryTrades...), retryCash...)
	retryPreview, err := PreviewCanonicalRows(ctx, mgr.DB(), "mbank", "mBank", "MBANK", retryCombined, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if retryPreview.New != 0 || retryPreview.Duplicates != 9 || len(retryPreview.AccountsToCreate) != 0 || len(retryPreview.InstrumentsToCreate) != 0 {
		t.Errorf("retry preview = %+v", retryPreview)
	}
	result2, err := CommitCanonicalRows(ctx, mgr, "mbank", "mBank", "MBANK", retryCombined, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 9 || result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 {
		t.Errorf("retry result = %+v", result2)
	}
}
