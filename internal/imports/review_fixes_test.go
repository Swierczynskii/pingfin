package imports

import (
	"context"
	"strings"
	"testing"
	"unicode/utf16"

	"pingfin/internal/db"
)

func TestReviewCurrencyTransformCaseSensitive(t *testing.T) {
	profile := syntheticProfile(t)
	csv := "Data;WALOR;Giełda;Typ;Liczba;Kurs;Waluta;Prowizja;Waluta;Podatek;Waluta;Wartość;Nazwa Instrumentu;Opis\n" +
		"02.01.2026;CDR;;kupno;10;12,00;GBP;5,00;GBP;0,00;GBP;120,00;CD Projekt;GBP buy\n"
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := imp.Parse(extractSyntheticFile(t, csv))
	if err != nil || len(rows) != 1 {
		t.Fatalf("parse rows=%d err=%v", len(rows), err)
	}
	row := rows[0]
	if row.Currency != "GBP" || row.UnitPrice.String() != "12" || row.GrossAmount.String() != "120" || row.Fee.String() != "5" {
		t.Errorf("GBP row corrupted: %+v", row)
	}
}

func TestReviewBossaAdapterMatchesLegacyAccountByAlias(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES ('IKE 111111', 'DM BOŚ', 'BROKERAGE', 'IKE', 'PLN', '')`); err != nil {
		t.Fatal(err)
	}
	var beforeAccounts int
	if err := mgr.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE broker = 'DM BOŚ'`).Scan(&beforeAccounts); err != nil {
		t.Fatal(err)
	}
	file, err := ExtractCSV("bossa.csv", buildFullSyntheticBossaCSV(false, false))
	if err != nil {
		t.Fatal(err)
	}
	preview, err := (BossaAdapter{}).Preview(ctx, mgr.DB(), []ExtractedFile{file}, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.AccountsToCreate) != 2 {
		t.Fatalf("accounts to create = %v, want 2", preview.AccountsToCreate)
	}
	result, err := (BossaAdapter{}).Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.CreatedAccounts != 2 {
		t.Fatalf("created accounts = %d, want 2", result.CreatedAccounts)
	}
	var duplicateCanonical, totalAccounts int
	if err := mgr.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE name = 'BOSSA IKE 111111'`).Scan(&duplicateCanonical); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE broker = 'DM BOŚ'`).Scan(&totalAccounts); err != nil {
		t.Fatal(err)
	}
	if duplicateCanonical != 0 || totalAccounts != beforeAccounts+2 {
		t.Fatalf("duplicateCanonical=%d totalAccounts=%d, want 0/%d", duplicateCanonical, totalAccounts, beforeAccounts+2)
	}
}

func TestReviewXTBAdapterMatchesLegacyAccountHints(t *testing.T) {
	for _, tc := range []struct {
		name  string
		acct  string
		notes string
	}{
		{name: "alias", acct: "XTB 99900001"},
		{name: "notes marker", acct: "Old XTB", notes: "Auto-created from XTB import (account_number=99900001)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := engineOpenSeededDB(t)
			ctx := context.Background()
			if _, err := mgr.DB().ExecContext(ctx, `
				INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
				VALUES (?, 'XTB', 'BROKERAGE', 'STANDARD', 'USD', ?)`, tc.acct, tc.notes); err != nil {
				t.Fatal(err)
			}
			var beforeAccounts int
			if err := mgr.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE broker = 'XTB'`).Scan(&beforeAccounts); err != nil {
				t.Fatal(err)
			}
			usd := "USD"
			rows := [][]any{
				{"Deposit", "", "", "", xtbDate(2026, 1, 5, 10, 0), 2000.0, "910000001", "Initial deposit", "My Trades", ""},
			}
			content := xtbBuildSyntheticWorkbook(t, "99900001", &usd, true, true, rows, true)
			file, err := ExtractFile("USD_99900001.xlsx", content)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := (XTBAdapter{}).Preview(ctx, mgr.DB(), []ExtractedFile{file}, PreviewOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(preview.AccountsToCreate) != 0 {
				t.Fatalf("accounts to create = %v, want none", preview.AccountsToCreate)
			}
			result, err := (XTBAdapter{}).Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if result.CreatedAccounts != 0 || result.Inserted != 1 {
				t.Fatalf("result = %+v, want createdAccounts=0 inserted=1", result)
			}
			var accounts int
			if err := mgr.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE broker = 'XTB'`).Scan(&accounts); err != nil {
				t.Fatal(err)
			}
			if accounts != beforeAccounts {
				t.Fatalf("accounts = %d, want %d", accounts, beforeAccounts)
			}
		})
	}
}

func TestReviewWarningSkippedDoNotPoisonDedup(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	mk := func(status, warning, notes string) *CanonicalRow {
		return &CanonicalRow{
			RowNumber: 2, TradeDate: "2026-01-05", TxType: "DEPOSIT", AccountName: "Account",
			BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
			GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
			SourceSlug: "GENERIC_CSV", ImportHash: "same-hash", Status: status, Warning: warning, Notes: notes,
		}
	}
	rows := []*CanonicalRow{
		mk(RowStatusSkipped, "", "skipped"),
		mk(RowStatusNew, "bad row", "warning"),
		mk(RowStatusNew, "", "valid"),
	}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic_csv", "Generic CSV", "GENERIC_CSV", rows, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 1 || preview.Warnings != 1 || preview.Skipped != 1 || preview.Duplicates != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic_csv", "Generic CSV", "GENERIC_CSV", rows, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 1 || result.SkippedDuplicates != 0 || result.SkippedWarnings != 2 {
		t.Fatalf("result = %+v", result)
	}
}

func TestReviewMultiFileOccurrenceIdempotency(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	mk := func(file string, ordinal int) *CanonicalRow {
		return &CanonicalRow{
			RowNumber: 2, SourceFile: file, FileOrdinal: ordinal, TradeDate: "2026-01-05", TxType: "DEPOSIT",
			AccountName: "Account", BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
			GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
			SourceSlug: "GENERIC_CSV", Notes: "same",
		}
	}
	rows := []*CanonicalRow{mk("file.csv", 1), mk("file.csv", 2)}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic_csv", "Generic CSV", "GENERIC_CSV", rows, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 1 || preview.Duplicates != 1 {
		t.Fatalf("same-file duplicate preview = %+v", preview)
	}
	rows2 := []*CanonicalRow{mk("a.csv", 1), mk("b.csv", 2)}
	preview2, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic_csv", "Generic CSV", "GENERIC_CSV", rows2, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview2.New != 1 || preview2.Duplicates != 1 {
		t.Fatalf("cross-file duplicate preview = %+v", preview2)
	}
}

func TestReviewSingleLetterActionKeysDoNotMatchSubstrings(t *testing.T) {
	actionMap := map[string]string{"k": "BUY", "s": "SELL", "kupno": "BUY", "sprzedaz": "SELL"}
	for _, raw := range []string{"korekta", "podatek", "transfer"} {
		if tx, ok := mapProfileAction(raw, actionMap, ""); ok {
			t.Errorf("action %q matched %q, want no match", raw, tx)
		}
	}
	if tx, ok := mapProfileAction("K", actionMap, ""); !ok || tx != "BUY" {
		t.Errorf("exact K = %q/%v", tx, ok)
	}
	tie := map[string]string{"ab": "BUY", "ac": "SELL"}
	for i := 0; i < 20; i++ {
		if tx, ok := mapProfileAction("xabac", tie, ""); !ok || tx != "BUY" {
			t.Fatalf("tie match = %q/%v, want deterministic BUY", tx, ok)
		}
	}
}

func TestReviewDecimalMixedSeparatorsAndExponentBounds(t *testing.T) {
	if _, err := parseProfileDecimal("1,234.56", "pl"); err == nil {
		t.Error("pl mixed separators should fail")
	}
	if _, err := parseProfileDecimal("1.234,56", "en"); err == nil {
		t.Error("en mixed separators should fail")
	}
	if _, err := parseProfileDecimal("1e999", "auto"); err == nil {
		t.Error("huge exponent should fail")
	}
	if d, err := parseProfileDecimal("1.234,56", "pl"); err != nil || d.String() != "1234.56" {
		t.Errorf("pl grouped decimal = %v err=%v", d, err)
	}
	if d, err := parseProfileDecimal("1,234.56", "en"); err != nil || d.String() != "1234.56" {
		t.Errorf("en grouped decimal = %v err=%v", d, err)
	}
}

func TestReviewEncodingGoldenTablesAndUTF16(t *testing.T) {
	win, _, err := DecodeTextBytes([]byte{0x88, 0x98, 0xBD, 0xCF})
	if err != nil {
		t.Fatal(err)
	}
	if win != "\u0088\u0098\u02DD\u010E" {
		t.Errorf("windows-1250 golden decode = %q", win)
	}
	iso, _, err := DecodeTextBytes([]byte{0xA1, 0xA6, 0xAC, 0xB1, 0xB6, 0xBC})
	if err != nil {
		t.Fatal(err)
	}
	if iso != "ĄŚŹąśź" {
		t.Errorf("iso-8859-2 golden decode = %q", iso)
	}
	text := "Data;Waluta\n2026-01-02;PLN\n"
	units := utf16.Encode([]rune(text))
	le := []byte{0xFF, 0xFE}
	for _, u := range units {
		le = append(le, byte(u), byte(u>>8))
	}
	decoded, enc, err := DecodeTextBytes(le)
	if err != nil {
		t.Fatal(err)
	}
	if enc != EncodingUTF16LE || strings.TrimSpace(decoded) != strings.TrimSpace(text) {
		t.Errorf("utf16le enc=%q text=%q", enc, decoded)
	}
	be := []byte{0xFE, 0xFF}
	for _, u := range units {
		be = append(be, byte(u>>8), byte(u))
	}
	decoded, enc, err = DecodeTextBytes(be)
	if err != nil || enc != EncodingUTF16BE || strings.TrimSpace(decoded) != strings.TrimSpace(text) {
		t.Errorf("utf16be enc=%q text=%q err=%v", enc, decoded, err)
	}
}

func TestReviewSkipRowsEmptyAndNullRejected(t *testing.T) {
	profile := syntheticProfile(t)
	profile.SkipRows = []SkipRowRule{{Contains: []string{""}}}
	if err := ValidateBrokerProfile(profile); err == nil {
		t.Error("empty skip pattern should be rejected")
	}
	var rule SkipRowRule
	if err := rule.UnmarshalJSON([]byte("null")); err == nil {
		t.Error("null skip rule should be rejected")
	}
	if err := rule.UnmarshalJSON([]byte(`{"prefixes":[""]}`)); err == nil {
		t.Error("empty prefix should be rejected")
	}
}

func TestReviewDateLayoutNoSubstringValidation(t *testing.T) {
	if _, err := BuildGenericCSVProfile(GenericCSVMapping{
		DateCol: "Date", NetAmountCol: "Amount", DefaultTxType: "DEPOSIT", DateLayout: "garbage 2006 01 02",
	}); err == nil {
		t.Error("bogus date layout containing digits should be rejected")
	}
	profile := syntheticProfile(t)
	profile.DateLayouts = []string{"garbage 2006"}
	if err := ValidateBrokerProfile(profile); err == nil {
		t.Error("invalid profile date layout should be rejected")
	}
}

func TestReviewWarningRowNumbersAfterBlankLines(t *testing.T) {
	csv := "Data;WALOR;Giełda;Typ;Liczba;Kurs;Waluta;Prowizja;Waluta;Podatek;Waluta;Wartość;Nazwa Instrumentu;Opis\n" +
		"\n" +
		"02.01.2026;CDR;;kupno;10;100,00;PLN;5,00;PLN;0,00;PLN;1000,00;CDR;ok\n" +
		"\n" +
		"not-a-date;CDR;;kupno;1;10,00;PLN;0;PLN;0;PLN;10,00;CDR;bad\n"
	profile := syntheticProfile(t)
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := imp.Parse(extractSyntheticFile(t, csv))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	if rows[0].RowNumber != 3 || rows[1].RowNumber != 5 {
		t.Errorf("row numbers = %d, %d want 3,5", rows[0].RowNumber, rows[1].RowNumber)
	}
}

func TestReviewDuplicateHeaderSelectors(t *testing.T) {
	headers := []string{"Amount", " amount ", "Price#1"}
	index := buildHeaderIndex(headers)
	if got := resolveProfileColumn(index, []string{"amount#1"}); got != 1 {
		t.Errorf("amount#1 resolved to %d, want 1", got)
	}
	if got := resolveProfileColumn(index, []string{"price#1#0"}); got != 2 {
		t.Errorf("literal price#1 resolved to %d, want 2", got)
	}
}

func TestReviewBossaAdapterOverridesSymbolsAndSkippedWarnings(t *testing.T) {
	ctx := context.Background()
	payload := []byte("Data;Rachunek;Waluta;Tytuł operacji;Wartość\n" +
		"02.01.2025;RACHUNEK 999999;PLN;Przelew do DM BOŚ;5000,00\n" +
		"05.01.2025;RACHUNEK 999999;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 10.000000 x 120.000000 PLN nr 100000000001;-1205,00\n" +
		"06.01.2025;RACHUNEK 999999;PLN;Przelew do DM BOŚ;-10,00\n" +
		"07.01.2025;RACHUNEK 999999;PLN;Nieznana operacja;1,00\n")
	file, err := ExtractCSV("bossa.csv", payload)
	if err != nil {
		t.Fatal(err)
	}
	mgr := openBossaTestDB(t)
	adapter := BossaAdapter{}
	preview, err := adapter.Preview(ctx, mgr.DB(), []ExtractedFile{file, file}, PreviewOptions{TaxWrapper: "IKE"})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 2 || preview.Duplicates != 2 || preview.Warnings != 4 || preview.Skipped != 0 {
		t.Fatalf("preview counts = %+v", preview)
	}
	if len(preview.AccountsToCreate) != 1 || preview.AccountsToCreate[0] != "BOSSA RACHUNEK 999999" {
		t.Errorf("accounts to create = %v", preview.AccountsToCreate)
	}
	result, err := adapter.Commit(ctx, mgr, []ExtractedFile{file, file}, CommitOptions{TaxWrapper: "IKE"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 2 || result.SkippedDuplicates != 2 || result.SkippedWarnings != 4 || result.CreatedAccounts != 1 {
		t.Fatalf("commit result = %+v", result)
	}
	var wrapper string
	if err := mgr.DB().QueryRow("SELECT tax_wrapper FROM accounts").Scan(&wrapper); err != nil || wrapper != "IKE" {
		t.Errorf("account wrapper = %q err=%v", wrapper, err)
	}
	var yf, stooq *string
	if err := mgr.DB().QueryRow("SELECT yfinance_symbol, stooq_symbol FROM instruments WHERE ticker='KTY'").Scan(&yf, &stooq); err != nil {
		t.Fatal(err)
	}
	if yf == nil || *yf != "KTY.WA" || stooq == nil || *stooq != "kty" {
		t.Errorf("BOSSA symbols = %v/%v", yf, stooq)
	}

	var accountID int64
	if err := mgr.DB().QueryRow("SELECT id FROM accounts LIMIT 1").Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	mgr2 := openBossaTestDB(t)
	res2, err := db.CreateAccount(ctx, mgr2.Queries(), db.AccountInput{Name: "Target Account", Broker: "X", AccountType: "BROKERAGE", Currency: "PLN"})
	if err != nil {
		t.Fatal(err)
	}
	targetID := res2.ID
	overridePreview, err := adapter.Preview(ctx, mgr2.DB(), []ExtractedFile{file}, PreviewOptions{AccountID: &targetID})
	if err != nil {
		t.Fatal(err)
	}
	if len(overridePreview.AccountsToCreate) != 0 {
		t.Errorf("override preview accounts = %v", overridePreview.AccountsToCreate)
	}
	overrideResult, err := adapter.Commit(ctx, mgr2, []ExtractedFile{file}, CommitOptions{AccountID: &targetID})
	if err != nil {
		t.Fatal(err)
	}
	if overrideResult.CreatedAccounts != 0 {
		t.Errorf("override result = %+v", overrideResult)
	}
	var accountsCount int
	_ = mgr2.DB().QueryRow("SELECT COUNT(*) FROM accounts").Scan(&accountsCount)
	if accountsCount != 1 {
		t.Errorf("accounts count = %d, want 1", accountsCount)
	}
	var targetTx int
	_ = mgr2.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE account_id = ?", targetID).Scan(&targetTx)
	if targetTx == 0 {
		t.Error("override account did not receive transactions")
	}
	_ = accountID
}

func TestReviewXTBAdapterOverridesMultiFileAndSymbols(t *testing.T) {
	ctx := context.Background()
	usd := "USD"
	rows := [][]any{
		{"Stock purchase", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 1, 10, 14, 30), -1000.0, "900000001", "OPEN BUY 4 @ 250.00", "My Trades", "800000001"},
		{"Stock purchase", "Acme PL", "ACME.PL", "STOCK", xtbDate(2026, 1, 11, 14, 30), -500.0, "900000002", "OPEN BUY 1 @ 500.00", "My Trades", "800000002"},
	}
	content := xtbBuildSyntheticWorkbook(t, "99900001", &usd, true, true, rows, false)
	filename := "USD_99900001_STANDARD_2026.xlsx"
	file, err := ExtractFile(filename, content)
	if err != nil {
		t.Fatal(err)
	}
	mgr := openBossaTestDB(t)
	adapter := XTBAdapter{}
	preview, err := adapter.Preview(ctx, mgr.DB(), []ExtractedFile{file, file}, PreviewOptions{TaxWrapper: "IKE"})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 2 || preview.Duplicates != 2 || preview.Total != 4 {
		t.Fatalf("preview counts = %+v", preview)
	}
	if len(preview.InstrumentsToCreate) != 2 {
		t.Errorf("instruments to create = %v, want 2 distinct MICs", preview.InstrumentsToCreate)
	}
	if len(preview.AccountsToCreate) != 1 || preview.AccountsToCreate[0] != "XTB IKE 99900001" {
		t.Errorf("accounts to create = %v, want [XTB IKE 99900001]", preview.AccountsToCreate)
	}
	result, err := adapter.Commit(ctx, mgr, []ExtractedFile{file, file}, CommitOptions{TaxWrapper: "IKE"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 2 || result.SkippedDuplicates != 2 || result.CreatedAccounts != 1 || result.CreatedInstruments != 2 {
		t.Fatalf("commit result = %+v", result)
	}
	var count int
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM instruments WHERE ticker='ACME'").Scan(&count); err != nil || count != 2 {
		t.Errorf("instruments same ticker diff MIC count=%d err=%v", count, err)
	}
	var shelfYF, shelfStooq *string
	if err := mgr.DB().QueryRow("SELECT yfinance_symbol, stooq_symbol FROM instruments WHERE ticker='ACME' AND exchange_mic='XNAS'").Scan(&shelfYF, &shelfStooq); err != nil {
		t.Fatal(err)
	}
	if shelfYF == nil || *shelfYF != "ACME" || shelfStooq == nil || *shelfStooq != "acme.us" {
		t.Errorf("XTB symbols = %v/%v", shelfYF, shelfStooq)
	}
	var wrapper string
	if err := mgr.DB().QueryRow("SELECT tax_wrapper FROM accounts").Scan(&wrapper); err != nil || wrapper != "IKE" {
		t.Errorf("wrapper = %q err=%v", wrapper, err)
	}
	preview2, err := adapter.Preview(ctx, mgr.DB(), []ExtractedFile{file}, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview2.New != 0 || preview2.Duplicates != 2 || len(preview2.InstrumentsToCreate) != 0 {
		t.Errorf("re-preview = %+v", preview2)
	}

	mgr2 := openBossaTestDB(t)
	target, err := db.CreateAccount(ctx, mgr2.Queries(), db.AccountInput{Name: "XTB Target", Broker: "XTB", AccountType: "BROKERAGE", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	targetID := target.ID
	overrideResult, err := adapter.Commit(ctx, mgr2, []ExtractedFile{file}, CommitOptions{AccountID: &targetID})
	if err != nil {
		t.Fatal(err)
	}
	if overrideResult.CreatedAccounts != 0 {
		t.Errorf("override result = %+v", overrideResult)
	}
	var accounts, targetTx int
	_ = mgr2.DB().QueryRow("SELECT COUNT(*) FROM accounts").Scan(&accounts)
	_ = mgr2.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE account_id = ?", targetID).Scan(&targetTx)
	if accounts != 1 || targetTx != 2 {
		t.Errorf("override accounts=%d tx=%d", accounts, targetTx)
	}
}

func TestReviewBossaAdapterCP1250AndTxPreviewExecutor(t *testing.T) {
	ctx := context.Background()
	text := "Data;Rachunek;Waluta;Tytuł operacji;Wartość\n" +
		"02.01.2025;RACHUNEK 1;PLN;Przelew do DM BOŚ;100,00\n" +
		"05.01.2025;RACHUNEK 1;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 1.000000 x 120.000000 PLN nr 1;-120,00\n"
	raw := encodeTableText(text, &windows1250Table)
	file, err := ExtractCSV("bossa_cp1250.csv", raw)
	if err != nil {
		t.Fatal(err)
	}
	if file.Tables[0].Encoding != EncodingWindows1250 {
		t.Fatalf("encoding = %q", file.Tables[0].Encoding)
	}
	adapter := BossaAdapter{}
	if score := adapter.Detect(file); score < 95 {
		t.Fatalf("detect score = %d", score)
	}
	mgr := openBossaTestDB(t)
	tx, err := mgr.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := adapter.Preview(ctx, tx, []ExtractedFile{file}, PreviewOptions{})
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("BOSSA preview failed with tx executor: %v", err)
	}
	if preview.New != 2 {
		t.Errorf("preview new = %d, want 2", preview.New)
	}
}

func TestReviewDelimiterTieAndPreamble(t *testing.T) {
	if got := DetectCSVDelimiter("a\tb;c\n1\t2;3\n"); got != '\t' {
		t.Errorf("tsv with semicolon tie = %q, want tab", got)
	}
	csv := "Report;generated\nDate,Value\n2026-01-01,100\n2026-01-02,200\n"
	if got := DetectCSVDelimiter(csv); got != ',' {
		t.Errorf("preamble delimiter = %q, want comma", got)
	}
}

func TestReviewInferSymbolsNoDoubleSuffix(t *testing.T) {
	yf, stooq := InferMarketSymbols("CDR.WA", "XWAR")
	if yf == nil || *yf != "CDR.WA" || stooq == nil || *stooq != "cdr" {
		t.Errorf("CDR.WA symbols = %v/%v", yf, stooq)
	}
	yf, stooq = InferMarketSymbols("SAP.DE", "XETR")
	if yf == nil || *yf != "SAP.DE" || stooq == nil || *stooq != "sap.de" {
		t.Errorf("SAP.DE symbols = %v/%v", yf, stooq)
	}
}

func TestReviewISOSharedMarkerAndUTF16(t *testing.T) {
	text, enc, err := DecodeTextBytes([]byte{0xA5, 0xA6})
	if err != nil {
		t.Fatal(err)
	}
	if enc != EncodingISO8859_2 || text != "ĽŚ" {
		t.Errorf("shared marker decode enc=%q text=%q", enc, text)
	}
}

func TestReviewXTBDetectRequiresCashHeaders(t *testing.T) {
	adapter := XTBAdapter{}
	fake := ExtractedFile{
		Filename: "fake.xlsx", Format: FileFormatXLSX,
		Tables: []ExtractedTable{{SheetName: "Cash Operations", Rows: [][]string{{"foo", "bar"}}}},
	}
	if score := adapter.Detect(fake); score != 0 {
		t.Errorf("sheet-name-only result = %d, want 0", score)
	}
	good := ExtractedFile{
		Filename: "xtb.xlsx", Format: FileFormatXLSX,
		Tables: []ExtractedTable{{SheetName: "Cash Operations", Rows: [][]string{{"Type", "Time", "Amount", "ID"}}}},
	}
	if score := adapter.Detect(good); score < 90 {
		t.Errorf("valid result = %d, want >= 90", score)
	}
}

func TestReviewProfileDetectDoesNotMutateSheetNames(t *testing.T) {
	sheetNames := make([]string, 1, 4)
	sheetNames[0] = "Data"
	profile := syntheticProfile(t)
	profile.Detect.SheetNames = sheetNames
	profile.Detect.RequiredHeaders = []string{"Data"}
	profile.SheetName = "Data"
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	file := ExtractedFile{Filename: "x.csv", Format: FileFormatCSV, Tables: []ExtractedTable{{SheetName: "Data", Rows: [][]string{{"Data"}}}}}
	_ = imp.Detect(file)
	if len(sheetNames) != 1 || cap(sheetNames) != 4 {
		t.Errorf("sheet names len/cap changed: %d/%d", len(sheetNames), cap(sheetNames))
	}
	if string(sheetNames[:2][1]) != "" {
		t.Errorf("sheet names backing array mutated: %v", sheetNames[:2])
	}
}

func TestReviewCanonicalHashIncludesMICAndFX(t *testing.T) {
	base := &CanonicalRow{
		TradeDate: "2026-01-02", TxType: "BUY", Ticker: "CDR", Currency: "PLN",
		ExchangeMIC: "XWAR", Quantity: engineDec(t, "1"), UnitPrice: engineDec(t, "10"),
		GrossAmount: engineDec(t, "10"), NetAmount: engineDec(t, "-10"), SourceSlug: "MBANK",
	}
	other := *base
	other.ExchangeMIC = "XETR"
	if canonicalPayload(base) == canonicalPayload(&other) {
		t.Error("canonical payload should include ExchangeMIC")
	}
	fx1 := engineDec(t, "4.1")
	fx2 := engineDec(t, "4.2")
	base.FxRate = &fx1
	other = *base
	other.FxRate = &fx2
	if canonicalPayload(base) == canonicalPayload(&other) {
		t.Error("canonical payload should include FxRate")
	}
}

func TestReviewISINOnlyInstrumentAndInvalidCurrency(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	row := &CanonicalRow{
		RowNumber: 2, TradeDate: "2026-01-02", TxType: "BUY", AccountName: "Account",
		BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
		ISIN: "PL0000000001", Quantity: engineDec(t, "1"), UnitPrice: engineDec(t, "10"),
		GrossAmount: engineDec(t, "10"), NetAmount: engineDec(t, "-10"), Currency: "PLN", SourceSlug: "MBANK",
	}
	result, err := CommitCanonicalRows(ctx, mgr, "mbank_trades", "mBank", "MBANK", []*CanonicalRow{row}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.CreatedInstruments != 1 {
		t.Fatalf("result = %+v", result)
	}
	var ticker, name string
	if err := mgr.DB().QueryRow("SELECT ticker, name FROM instruments").Scan(&ticker, &name); err != nil {
		t.Fatal(err)
	}
	if ticker == "" || name == "" {
		t.Errorf("ISIN-only instrument ticker/name = %q/%q", ticker, name)
	}
	bad := *row
	bad.ISIN = ""
	bad.Ticker = "BADCCY"
	bad.ImportHash = ""
	bad.ExternalID = ""
	bad.Notes = "new bad row"
	bad.AccountCurrency = "INVALID"
	if _, err := CommitCanonicalRows(ctx, mgr, "mbank_trades", "mBank", "MBANK", []*CanonicalRow{&bad}, CommitOptions{}); err == nil {
		t.Error("invalid account currency should fail")
	}
}

func TestReviewXTBAccountsDistinctAndMarkerExact(t *testing.T) {
	mgr := openBossaTestDB(t)
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES ('Old XTB', 'XTB', 'BROKERAGE', 'STANDARD', 'USD', 'Auto-created from XTB import (account_number=999000010)')`); err != nil {
		t.Fatal(err)
	}
	usd := "USD"
	importOne := func(accountNumber, rowID string) *UnifiedCommitResult {
		rows := [][]any{
			{"Deposit", "", "", "", xtbDate(2026, 1, 5, 10, 0), 1000.0, rowID, "Deposit", "My Trades", ""},
		}
		content := xtbBuildSyntheticWorkbook(t, accountNumber, &usd, false, false, rows, false)
		file, err := ExtractFile("USD_"+accountNumber+"_2026.xlsx", content)
		if err != nil {
			t.Fatal(err)
		}
		result, err := (XTBAdapter{}).Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	r1 := importOne("99900001", "930000001")
	r2 := importOne("99900002", "930000002")
	if r1.CreatedAccounts != 1 || r2.CreatedAccounts != 1 {
		t.Fatalf("created accounts = %d/%d, want 1/1", r1.CreatedAccounts, r2.CreatedAccounts)
	}
	var count int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts WHERE broker = 'XTB'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("XTB accounts = %d, want 3", count)
	}
	for _, name := range []string{"Old XTB", "XTB 99900001", "XTB 99900002"} {
		var found int
		if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts WHERE name = ?", name).Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found != 1 {
			t.Errorf("account %q count = %d, want 1", name, found)
		}
	}
	var oldTx int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions t JOIN accounts a ON a.id = t.account_id WHERE a.name = 'Old XTB'").Scan(&oldTx); err != nil {
		t.Fatal(err)
	}
	if oldTx != 0 {
		t.Errorf("old XTB account received %d transactions, want 0", oldTx)
	}
}

func TestReviewCanonicalDedupKeyedByResolvedAccount(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	res, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES ('Shared', 'Broker', 'BROKERAGE', 'STANDARD', 'PLN', '')`)
	if err != nil {
		t.Fatal(err)
	}
	accountID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	mk := func(rowNumber int, marker, notes string) *CanonicalRow {
		return &CanonicalRow{
			RowNumber: rowNumber, TradeDate: "2026-01-05", TxType: "DEPOSIT", AccountName: "Shared",
			BrokerName: "Broker", AccountMarker: marker, TaxWrapper: "STANDARD", AccountCurrency: "PLN",
			GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
			SourceSlug: "GENERIC_CSV", ExternalID: "dup-ext", Notes: notes,
		}
	}
	rows := []*CanonicalRow{
		mk(2, "marker_one", "first"),
		mk(3, "marker_two", "second"),
	}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic", "Generic", "GENERIC_CSV", rows, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 1 || preview.Duplicates != 1 {
		t.Fatalf("preview new=%d duplicates=%d, want 1/1", preview.New, preview.Duplicates)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", rows, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 1 || result.SkippedDuplicates != 1 {
		t.Fatalf("commit result = %+v, want inserted=1 dup=1", result)
	}
	var txCount int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE account_id = ?", accountID).Scan(&txCount); err != nil {
		t.Fatal(err)
	}
	if txCount != 1 {
		t.Errorf("transactions = %d, want 1", txCount)
	}
}

func TestReviewProfileDecimalExponentWithGrouping(t *testing.T) {
	for _, tc := range []struct {
		raw, locale, want string
	}{
		{"1.000e3", "pl", "1000000"},
		{"1,000e3", "en", "1000000"},
		{"1,234.5e2", "en", "123450"},
		{"1.234,5e2", "pl", "123450"},
		{"-2,5E2", "pl", "-250"},
	} {
		got, err := parseProfileDecimal(tc.raw, tc.locale)
		if err != nil {
			t.Errorf("parse %q (%s): %v", tc.raw, tc.locale, err)
			continue
		}
		if got.String() != tc.want {
			t.Errorf("parse %q (%s) = %s, want %s", tc.raw, tc.locale, got.String(), tc.want)
		}
	}
	for _, malformed := range []struct{ raw, locale string }{
		{"1.0e3", "pl"},
		{"1,0e3", "en"},
	} {
		if _, err := parseProfileDecimal(malformed.raw, malformed.locale); err == nil {
			t.Errorf("parse %q (%s) should fail invalid grouping", malformed.raw, malformed.locale)
		}
	}
}

func TestReviewXTBPreviewCommitSurfaceParserWarnings(t *testing.T) {
	mgr := openBossaTestDB(t)
	ctx := context.Background()
	usd := "USD"
	rows := [][]any{
		{"Mystery bonus", "", "", "", xtbDate(2026, 3, 2, 8, 0), 25.0, "940000001", "Unknown promo", "My Trades", ""},
	}
	content := xtbBuildSyntheticWorkbook(t, "99900003", &usd, false, false, rows, false)
	file, err := ExtractFile("USD_99900003_2026.xlsx", content)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := (XTBAdapter{}).Preview(ctx, mgr.DB(), []ExtractedFile{file}, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.WarningMessages) != 1 || !strings.Contains(preview.WarningMessages[0], "Mystery bonus") {
		t.Errorf("preview warnings = %v, want Mystery bonus warning", preview.WarningMessages)
	}
	result, err := (XTBAdapter{}).Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "Mystery bonus") {
		t.Errorf("commit warnings = %v, want Mystery bonus warning", result.Warnings)
	}
}

func TestReviewBossaDetectHeaderCaseMatchesParser(t *testing.T) {
	csv := "data;Rachunek;Waluta;Tytuł operacji;Wartość\n2026-01-02;123;PLN;Deposit;10\n"
	file := mustExtractCSV(t, "bossa.csv", []byte(csv))
	if conf := (BossaAdapter{}).Detect(file); conf != 0 {
		t.Errorf("BossaAdapter.Detect lowercase header = %d, want 0", conf)
	}
}

func TestReviewCommitRejectsEmptyTxTypeAndPrestDuplicate(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	base := &CanonicalRow{
		RowNumber: 2, TradeDate: "2026-01-05", AccountName: "Acct", BrokerName: "Broker",
		TaxWrapper: "STANDARD", AccountCurrency: "USD", GrossAmount: engineDec(t, "10"),
		NetAmount: engineDec(t, "10"), Currency: "USD", SourceSlug: "GENERIC_CSV",
	}
	emptyTx := *base
	emptyTx.TxType = ""
	if _, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{&emptyTx}, CommitOptions{}); err == nil {
		t.Error("empty tx type should fail commit")
	}
	preDup := *base
	preDup.TxType = "DEPOSIT"
	preDup.Status = RowStatusDuplicate
	preDup.ImportHash = "pre-dup-hash"
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{&preDup}, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 0 || preview.Duplicates != 1 {
		t.Fatalf("preview new=%d duplicates=%d, want 0/1", preview.New, preview.Duplicates)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{&preDup}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 0 || result.SkippedDuplicates != 1 {
		t.Errorf("commit result = %+v, want inserted=0 dup=1", result)
	}
}

func TestReviewProfileValidationRejectsMalformedSpecsAndTransforms(t *testing.T) {
	base := syntheticProfile(t)
	badSpec := base
	badSpec.Detect.RequiredHeaders = []string{"|||"}
	if err := ValidateBrokerProfile(badSpec); err == nil {
		t.Error("empty header alias alternative should fail validation")
	}
	badDivisor := base
	badDivisor.CurrencyTransforms = map[string]CurrencyTransform{"X": {To: "PLN", Divisor: "0.5"}}
	if err := ValidateBrokerProfile(badDivisor); err == nil {
		t.Error("currency transform divisor below 1 should fail validation")
	}
	badSkip := base
	patterns := make([]string, 65)
	for i := range patterns {
		patterns[i] = "x"
	}
	badSkip.SkipRows = []SkipRowRule{{Prefixes: patterns}}
	if err := ValidateBrokerProfile(badSkip); err == nil {
		t.Error("too many skip-row patterns should fail validation")
	}
}

func TestReviewProfileFinalAmountBounds(t *testing.T) {
	profile := syntheticProfile(t)
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	csv := "Data;WALOR;Giełda;Typ;Liczba;Kurs;Waluta;Prowizja;Waluta;Podatek;Waluta;Wartość;Nazwa Instrumentu;Opis\n" +
		"02.01.2026;CDR;;kupno;10000000000;1000000000000;PLN;0;PLN;0;PLN;;CD Projekt;big\n"
	file := extractSyntheticFile(t, csv)
	rows, _, err := imp.Parse(file)
	if err != nil || len(rows) != 1 {
		t.Fatalf("parse rows=%d err=%v", len(rows), err)
	}
	if rows[0].Status != RowStatusWarning || !strings.Contains(rows[0].Warning, "gross_amount") || !strings.Contains(rows[0].Warning, "net_amount") {
		t.Errorf("row status=%q warning=%q, want derived amount warnings", rows[0].Status, rows[0].Warning)
	}
}

func TestReviewProfileExchangeRejectsInvalidMIC(t *testing.T) {
	profile := syntheticProfile(t)
	profile.DefaultExchangeMIC = "XWAR"
	if got := resolveProfileExchange("X SN", profile); got != "XWAR" {
		t.Errorf("invalid MIC resolved to %q, want fallback XWAR", got)
	}
	if got := resolveProfileExchange("XNYS", profile); got != "XNYS" {
		t.Errorf("valid MIC resolved to %q, want XNYS", got)
	}
}

func TestReviewGenericProfileDateLayoutAndLongID(t *testing.T) {
	name := strings.Repeat("a", 100)
	profile, err := BuildGenericCSVProfile(GenericCSVMapping{
		DateCol:         "Date",
		NetAmountCol:    "Amount",
		DefaultTxType:   "DEPOSIT",
		DateLayout:      "DD/MM/YYYY",
		PresetName:      name,
		DefaultCurrency: "PLN",
	})
	if err != nil {
		t.Fatalf("BuildGenericCSVProfile: %v", err)
	}
	if len(profile.ID) > maxProfileIDLen {
		t.Errorf("profile ID length = %d, want <= %d", len(profile.ID), maxProfileIDLen)
	}
	if len(profile.DateLayouts) != 1 || profile.DateLayouts[0] != "02/01/2006" {
		t.Errorf("DD/MM/YYYY layouts = %v", profile.DateLayouts)
	}
}

func TestReviewCommitCustomProfileAtomicRollback(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	profile := syntheticProfile(t)
	profile.ID = "bossa_csv"
	row := &CanonicalRow{
		RowNumber: 2, TradeDate: "2026-01-05", TxType: "DEPOSIT", AccountName: "Atomic",
		BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
		GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
		SourceSlug: "GENERIC_CSV", ExternalID: "atomic-ext",
	}
	var beforeTransactions, beforeAccounts int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions").Scan(&beforeTransactions); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts").Scan(&beforeAccounts); err != nil {
		t.Fatal(err)
	}
	if _, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{row}, CommitOptions{CustomProfile: &profile}); err == nil {
		t.Fatal("commit with builtin profile ID should fail")
	}
	var transactions, accounts int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions").Scan(&transactions); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts").Scan(&accounts); err != nil {
		t.Fatal(err)
	}
	if transactions != beforeTransactions || accounts != beforeAccounts {
		t.Errorf("rollback left transactions=%d accounts=%d, want %d/%d", transactions, accounts, beforeTransactions, beforeAccounts)
	}
}

func TestReviewOccurrenceHashIndependentOfAccountOrder(t *testing.T) {
	mk := func(account string) *CanonicalRow {
		return &CanonicalRow{
			RowNumber: 2, SourceFile: "multi.csv", FileOrdinal: 1, TradeDate: "2026-01-05", TxType: "DEPOSIT",
			AccountName: account, BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
			GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN", SourceSlug: "GENERIC_CSV",
		}
	}
	rows := []*CanonicalRow{mk("Account A"), mk("Account B")}
	mgr := engineOpenSeededDB(t)
	preview, err := PreviewCanonicalRows(context.Background(), mgr.DB(), "generic", "Generic", "GENERIC_CSV", rows, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Rows) != 2 || preview.Rows[0].ImportHash == "" || preview.Rows[0].ImportHash != preview.Rows[1].ImportHash {
		t.Errorf("occurrence hashes = %q/%q, want independent account hashes equal", preview.Rows[0].ImportHash, preview.Rows[1].ImportHash)
	}
}

func TestReviewMICInferenceAndISINTickerFallback(t *testing.T) {
	if got := inferExchangeMIC("IE00B4L5Y983", "EUR"); got != "XETR" {
		t.Errorf("IE EUR MIC = %q, want XETR", got)
	}
	if got := inferExchangeMIC("IE00B4L5Y983", "GBP"); got != "XLON" {
		t.Errorf("IE GBP MIC = %q, want XLON", got)
	}
	if got := inferExchangeMIC("ZZ0000000001", "PLN"); got != "XWAR" {
		t.Errorf("unknown ISIN prefix MIC = %q, want currency fallback XWAR", got)
	}
	yf, stooq := InferMarketSymbols("ABC", "XWBO")
	if yf == nil || *yf != "ABC.VI" || stooq == nil || *stooq != "abc.at" {
		t.Errorf("XWBO symbols = %v/%v, want ABC.VI/abc.at", yf, stooq)
	}
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	row := &CanonicalRow{
		RowNumber: 2, TradeDate: "2026-01-02", TxType: "BUY", AccountName: "Account",
		BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
		ISIN: "PL0000000001", Quantity: engineDec(t, "1"), UnitPrice: engineDec(t, "10"),
		GrossAmount: engineDec(t, "10"), NetAmount: engineDec(t, "-10"), Currency: "PLN", SourceSlug: "MBANK",
	}
	result, err := CommitCanonicalRows(ctx, mgr, "mbank_trades", "mBank", "MBANK", []*CanonicalRow{row}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.CreatedInstrumentTickers) != 1 || result.CreatedInstrumentTickers[0] != "PL0000000001" {
		t.Errorf("created instrument tickers = %v, want ISIN fallback", result.CreatedInstrumentTickers)
	}
}

func TestReviewAccountBrokerConflictDoesNotMerge(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	res, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES ('Broker Shared', 'Broker A', 'BROKERAGE', 'STANDARD', 'PLN', '')`)
	if err != nil {
		t.Fatal(err)
	}
	existingID, _ := res.LastInsertId()
	row := &CanonicalRow{
		RowNumber: 2, TradeDate: "2026-01-05", TxType: "DEPOSIT", AccountName: "Broker Shared",
		BrokerName: "Broker B", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
		GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN", SourceSlug: "GENERIC_CSV",
	}
	if _, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{row}, PreviewOptions{}); err == nil {
		t.Fatal("cross-broker account name conflict should fail preview")
	}
	if _, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{row}, CommitOptions{}); err == nil {
		t.Fatal("cross-broker account name conflict should fail commit")
	}
	var txCount int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE account_id = ?", existingID).Scan(&txCount); err != nil {
		t.Fatal(err)
	}
	if txCount != 0 {
		t.Errorf("existing account received %d transactions, want 0", txCount)
	}
}

func TestReviewUnresolvedAccountDedupMergesHints(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	mk := func(rowNumber int, marker, notes string) *CanonicalRow {
		return &CanonicalRow{
			RowNumber: rowNumber, TradeDate: "2026-01-05", TxType: "DEPOSIT", AccountName: "Pending Shared",
			BrokerName: "Broker", AccountMarker: marker, TaxWrapper: "STANDARD", AccountCurrency: "PLN",
			GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
			SourceSlug: "GENERIC_CSV", ExternalID: "same-unresolved-ext", Notes: notes,
		}
	}
	rows := []*CanonicalRow{mk(2, "marker_one", "first"), mk(3, "marker_two", "second")}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic", "Generic", "GENERIC_CSV", rows, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 1 || preview.Duplicates != 1 {
		t.Fatalf("unresolved preview new=%d dup=%d, want 1/1", preview.New, preview.Duplicates)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", rows, CommitOptions{})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if result.Inserted != 1 || result.SkippedDuplicates != 1 {
		t.Fatalf("unresolved commit = %+v, want inserted=1 dup=1", result)
	}
}

func TestReviewInvalidISINWarnsInsteadOfRollback(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	deposit := &CanonicalRow{
		RowNumber: 2, TradeDate: "2026-01-05", TxType: "DEPOSIT", AccountName: "ISIN Account",
		BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
		GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
		SourceSlug: "GENERIC_CSV", ExternalID: "isin-valid-row",
	}
	buy := &CanonicalRow{
		RowNumber: 3, TradeDate: "2026-01-06", TxType: "BUY", AccountName: "ISIN Account",
		BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
		ISIN: "BADISIN", Ticker: "ABC", Quantity: engineDec(t, "1"), UnitPrice: engineDec(t, "10"),
		GrossAmount: engineDec(t, "10"), NetAmount: engineDec(t, "-10"), Currency: "PLN",
		SourceSlug: "GENERIC_CSV", ExternalID: "isin-invalid-row",
	}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{deposit, buy}, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if buy.Status != RowStatusWarning || !strings.Contains(buy.Warning, "invalid ISIN") || preview.New != 1 || preview.Warnings != 1 {
		t.Fatalf("invalid ISIN preview: status=%q warning=%q new=%d warnings=%d", buy.Status, buy.Warning, preview.New, preview.Warnings)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{deposit, buy}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 1 || result.SkippedWarnings != 1 {
		t.Errorf("invalid ISIN commit = %+v, want inserted=1 skippedWarnings=1", result)
	}
}

func TestReviewUnicodeAccountNameMatching(t *testing.T) {
	mgr := engineOpenSeededDB(t)
	ctx := context.Background()
	res, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES ('Łukasz', 'Broker', 'BROKERAGE', 'STANDARD', 'PLN', '')`)
	if err != nil {
		t.Fatal(err)
	}
	existingID, _ := res.LastInsertId()
	row := &CanonicalRow{
		RowNumber: 2, TradeDate: "2026-01-05", TxType: "DEPOSIT", AccountName: "łukasz",
		BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
		GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
		SourceSlug: "GENERIC_CSV", ExternalID: "unicode-acct",
	}
	preview, err := PreviewCanonicalRows(ctx, mgr.DB(), "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{row}, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.AccountsToCreate) != 0 {
		t.Fatalf("unicode account should match existing, to create=%v", preview.AccountsToCreate)
	}
	result, err := CommitCanonicalRows(ctx, mgr, "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{row}, CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.CreatedAccounts != 0 || result.Inserted != 1 {
		t.Fatalf("unicode account commit = %+v", result)
	}
	var txCount int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE account_id = ?", existingID).Scan(&txCount); err != nil {
		t.Fatal(err)
	}
	if txCount != 1 {
		t.Errorf("unicode account transactions = %d, want 1", txCount)
	}
}

func TestReviewCanonicalHashDistinguishesExternalIDs(t *testing.T) {
	mk := func(extID, notes string) *CanonicalRow {
		return &CanonicalRow{
			RowNumber: 2, SourceFile: "a.csv", FileOrdinal: 1, TradeDate: "2026-01-05", TxType: "DEPOSIT",
			AccountName: "Acct", BrokerName: "Broker", TaxWrapper: "STANDARD", AccountCurrency: "PLN",
			GrossAmount: engineDec(t, "100"), NetAmount: engineDec(t, "100"), Currency: "PLN",
			SourceSlug: "GENERIC_CSV", ExternalID: extID, Notes: notes,
		}
	}
	mgr := engineOpenSeededDB(t)
	a := mk("ext-one", "one")
	b := mk("ext-two", "two")
	preview, err := PreviewCanonicalRows(context.Background(), mgr.DB(), "generic", "Generic", "GENERIC_CSV", []*CanonicalRow{a, b}, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.New != 2 || a.ImportHash == "" || a.ImportHash == b.ImportHash {
		t.Errorf("distinct external IDs hashed identically: new=%d hashes=%q/%q", preview.New, a.ImportHash, b.ImportHash)
	}
}

func TestReviewProfileCurrencyTransformsPerAmountAndSigns(t *testing.T) {
	profile := syntheticProfile(t)
	profile.ActionMap["adjust"] = "ADJUSTMENT"
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	csv := "Data;WALOR;Giełda;Typ;Liczba;Kurs;Waluta;Prowizja;Waluta;Podatek;Waluta;Wartość;Nazwa Instrumentu;Opis\n" +
		"02.01.2026;CDR;;kupno;10;12,00;GBP;5,00;GBP;0,00;GBX;120,00;CD Projekt;mixed\n" +
		"02.01.2026;CDR;;kupno;10;12,00;gbx;5,00;gbx;0,00;gbx;120,00;CD Projekt;lower\n" +
		"02.01.2026;CDR;;adjust;0;0;PLN;0;PLN;0;PLN;-25,00;CD Projekt;neg\n" +
		"02.01.2026;CDR;;adjust;0;0;PLN;0;PLN;0;PLN;25,00;CD Projekt;pos\n"
	rows, _, err := imp.Parse(extractSyntheticFile(t, csv))
	if err != nil || len(rows) != 4 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	mixed := rows[0]
	if mixed.Currency != "GBP" || mixed.UnitPrice.String() != "12" || mixed.GrossAmount.String() != "1.2" ||
		mixed.Fee.String() != "5" || mixed.NetAmount.String() != "-6.2" || mixed.Warning != "" {
		t.Errorf("mixed currency row = %+v", mixed)
	}
	lower := rows[1]
	if lower.Currency != "GBP" || lower.UnitPrice.String() != "0.12" || lower.GrossAmount.String() != "1.2" ||
		lower.Fee.String() != "0.05" || lower.NetAmount.String() != "-1.25" || lower.Warning != "" {
		t.Errorf("lowercase transform row = %+v", lower)
	}
	if rows[2].NetAmount.String() != "-25" || rows[3].NetAmount.String() != "25" {
		t.Errorf("adjustment signs = %s/%s, want -25/25", rows[2].NetAmount.String(), rows[3].NetAmount.String())
	}
}

func TestReviewProfileInvalidOptionalFieldsWarn(t *testing.T) {
	profile := syntheticProfile(t)
	profile.Columns.AssetClass = []string{"Klasa"}
	profile.Columns.TaxWrapper = []string{"Wrapper"}
	profile.Columns.AccountCurrency = []string{"AccCcy"}
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	csv := "Data;WALOR;Typ;Liczba;Kurs;Waluta;Wartość;Klasa;Wrapper;AccCcy\n" +
		"02.01.2026;CDR;kupno;1;10,00;PLN;10,00;BADCLASS;BADWRAP;BADCCY\n"
	rows, _, err := imp.Parse(extractSyntheticFile(t, csv))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	row := rows[0]
	if row.Status != RowStatusWarning {
		t.Fatalf("status = %q warning=%q, want warning", row.Status, row.Warning)
	}
	for _, want := range []string{"invalid asset class", "invalid tax wrapper", "invalid account currency"} {
		if !strings.Contains(row.Warning, want) {
			t.Errorf("warning %q missing %q", row.Warning, want)
		}
	}
}

func TestReviewMBankTradeCurrencyFallbackSelectors(t *testing.T) {
	defs, err := LoadEmbeddedProfiles()
	if err != nil {
		t.Fatal(err)
	}
	var profile BrokerProfile
	for _, def := range defs {
		if def.ID == "mbank_trades" {
			profile = def
		}
	}
	if profile.ID == "" {
		t.Fatal("mbank_trades profile missing")
	}
	header := []string{"Czas transakcji", "Papier", "Giełda", "K/S", "Liczba", "Kurs", "Prowizja", "Wartość", "Waluta"}
	cols := resolveProfileColumns(buildHeaderIndex(header), profile.Columns)
	if cols.currency < 0 || cols.priceCurrency < 0 || cols.feeCurrency < 0 {
		t.Fatalf("fallback currency columns = %d/%d/%d", cols.priceCurrency, cols.feeCurrency, cols.currency)
	}
	header3 := append(append([]string(nil), header[:8]...), "Waluta", "Waluta")
	header3 = append(header3, "Waluta")
	cols3 := resolveProfileColumns(buildHeaderIndex(header3), profile.Columns)
	if cols3.priceCurrency != 8 || cols3.feeCurrency != 9 || cols3.currency != 10 {
		t.Errorf("three-currency columns = %d/%d/%d, want 8/9/10", cols3.priceCurrency, cols3.feeCurrency, cols3.currency)
	}
}

func TestReviewSignRulesValidation(t *testing.T) {
	base := syntheticProfile(t)
	badTx := base
	badTx.SignRules = SignRuleSpec{InflowTxTypes: []string{"NOT_A_TYPE"}}
	if err := ValidateBrokerProfile(badTx); err == nil {
		t.Error("invalid sign_rules tx type should fail validation")
	}
	overlap := base
	overlap.SignRules = SignRuleSpec{InflowTxTypes: []string{"BUY"}, OutflowTxTypes: []string{"BUY"}}
	if err := ValidateBrokerProfile(overlap); err == nil {
		t.Error("overlapping sign_rules should fail validation")
	}
	dup := base
	dup.SignRules = SignRuleSpec{InflowTxTypes: []string{"BUY", "buy"}}
	if err := ValidateBrokerProfile(dup); err == nil {
		t.Error("duplicate sign_rules should fail validation")
	}
}
