package imports

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	pingdb "pingfin/internal/db"
)

var bossaUTF8BOM = []byte{0xEF, 0xBB, 0xBF}

func buildFullSyntheticBossaCSV(crlf bool, trailingNewline bool) []byte {
	lines := []string{
		"Data;Rachunek;Waluta;Tytuł operacji;Wartość",
		"02.01.2025;IKE 111111;PLN;Przelew do DM BOŚ;5000,00",
		"02.01.2025;IKE 111111;PLN;Przelew do DM BOŚ;5000,00",
		"03.01.2025;IKZE 222222;PLN;Przelew do DM BOŚ;3000,00",
		"03.01.2025;RACHUNEK 333333;PLN;Przelew do DM BOŚ;4000,00",
		"05.01.2025;IKE 111111;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 10.000000 x 120.000000 PLN nr 100000000001;-1205,00",
		"05.01.2025;IKE 111111;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 2.000000 x 120.000000 PLN nr 100000000002;-240,00",
		"10.01.2025;IKZE 222222;PLN;Rozliczenie transakcji kupna: iShares S&P 500 Tech ETF (IE00B3WJKG14) IUIT 8.000000 x 410.125250 PLN nr Z20000000001;-3281,00",
		"12.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-2125,00",
		"12.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;500,00",
		"15.01.2025;IKE 111111;EUR;Rozliczenie transakcji kupna: Deutsche Bank AG (DE0005140008) DBK 20.000000 x 15.000000 EUR nr Z20000000002;-304,00",
		"16.01.2025;RACHUNEK 333333;PLN;Wymiana waluty PLN/USD 4.0000;-2000,00",
		"16.01.2025;RACHUNEK 333333;USD;Wymiana waluty PLN/USD 4.0000;500,00",
		"17.01.2025;RACHUNEK 333333;USD;Rozliczenie transakcji kupna: iShares S&P 500 Tech ETF (IE00B3WJKG14) IUIT 5.000000 x 60.000000 USD nr Z20000000003;-300,00",
		"20.02.2025;IKE 111111;PLN;Wypłata dywidendy KETY;150,00",
		"25.02.2025;IKE 111111;EUR;Wypłata dywidendy netto DBK 73.62% EUR;73,62",
		"26.02.2025;IKE 111111;EUR;Odwołanie przez emitenta wypłaconej dywidendy DBK EUR;-73,62",
		"27.02.2025;IKE 111111;EUR;Wypłata dywidendy netto DBK 73.62% EUR;73,62",
		"01.03.2025;IKE 111111;PLN;Rozliczenie transakcji sprzedaży: KETY (PLKETY000011) KTY 5.000000 x 140.000000 PLN nr 100000000003;695,50",
		"02.03.2025;IKE 111111;EUR;Wymiana waluty EUR/PLN 4.2000;-100,00",
		"02.03.2025;IKE 111111;PLN;Wymiana waluty EUR/PLN 4.2000;420,00",
	}
	sep := "\n"
	if crlf {
		sep = "\r\n"
	}
	text := strings.Join(lines, sep)
	if trailingNewline {
		text += sep
	}
	out := append([]byte{}, bossaUTF8BOM...)
	return append(out, []byte(text)...)
}

func bossaGoldenPayload() []byte {
	lines := []string{
		"Data;Rachunek;Waluta;Tytuł operacji;Wartość",
		"02.01.2025;IKE 111111;PLN;Przelew do DM BOŚ;5000,00",
		"02.01.2025;IKE 111111;PLN;Przelew do DM BOŚ;5000,00",
		"05.01.2025;IKE 111111;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 10.000000 x 120.000000 PLN nr 100000000001;-1205,00",
		"12.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-2125,00",
		"12.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;500,00",
		"20.02.2025;IKE 111111;PLN;Wypłata dywidendy KETY;150,00",
		"01.03.2025;IKE 111111;PLN;Rozliczenie transakcji sprzedaży: KETY (PLKETY000011) KTY 5.000000 x 140.000000 PLN nr 100000000003;695,50",
	}
	out := append([]byte{}, bossaUTF8BOM...)
	return append(out, []byte(strings.Join(lines, "\n"))...)
}

func bossaMustDec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("decimal %q: %v", s, err)
	}
	return d
}

func TestDetectBossaTaxWrapper(t *testing.T) {
	cases := map[string]string{
		"IKE 111111":      "IKE",
		"IKZE 222222":     "IKZE",
		"OKI 333333":      "OKI",
		"RACHUNEK 444444": "STANDARD",
		"12345678":        "STANDARD",
	}
	for in, want := range cases {
		if got := DetectBossaTaxWrapper(in); got != want {
			t.Errorf("DetectBossaTaxWrapper(%q)=%q want %q", in, got, want)
		}
	}
}

func parseBossaCSVForTest(content []byte) ([]*BossaParsedRow, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return nil, bossaErrf("BOSSA CSV payload is empty.")
	}
	textBytes := bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(textBytes) {
		return nil, bossaErrf("BOSSA CSV must be valid UTF-8 text.")
	}
	return parseBossaCSVText(string(textBytes))
}

func TestParseBossaCSVHandlesAllOperationTypes(t *testing.T) {
	for _, tc := range []struct {
		crlf, trailing bool
	}{{false, false}, {false, true}, {true, false}, {true, true}} {
		rows, err := parseBossaCSVForTest(buildFullSyntheticBossaCSV(tc.crlf, tc.trailing))
		if err != nil {
			t.Fatalf("crlf=%v trailing=%v: %v", tc.crlf, tc.trailing, err)
		}
		if len(rows) != 20 {
			t.Fatalf("crlf=%v trailing=%v: len=%d want 20", tc.crlf, tc.trailing, len(rows))
		}
		if tc.crlf || tc.trailing {
			continue
		}
		dep0, dep1 := rows[0], rows[1]
		if dep0.TxType == nil || *dep0.TxType != "DEPOSIT" || dep0.TradeDate != "2025-01-02" || dep0.TaxWrapper != "IKE" {
			t.Fatalf("dep0=%+v", dep0)
		}
		if !dep0.NetAmount.Equal(bossaMustDec(t, "5000.00")) || dep0.OccurrenceIndex != 0 || dep1.OccurrenceIndex != 1 {
			t.Fatalf("dep amounts/occ: %v %d %d", dep0.NetAmount, dep0.OccurrenceIndex, dep1.OccurrenceIndex)
		}
		if dep0.ImportHash == nil || dep1.ImportHash == nil || *dep0.ImportHash == *dep1.ImportHash {
			t.Fatalf("identical deposit hashes must differ")
		}
		buy := rows[4]
		if buy.TxType == nil || *buy.TxType != "BUY" || bossaStrVal(buy.ISIN) != "PLKETY000011" || bossaStrVal(buy.Ticker) != "KTY" ||
			!buy.Quantity.Equal(bossaMustDec(t, "10.000000")) || !buy.UnitPrice.Equal(bossaMustDec(t, "120.000000")) ||
			!buy.GrossAmount.Equal(bossaMustDec(t, "1200.00")) || !buy.Fee.Equal(bossaMustDec(t, "5.00")) ||
			!buy.NetAmount.Equal(bossaMustDec(t, "-1205.00")) || bossaStrVal(buy.ExternalID) != "bossa:order:100000000001" {
			t.Fatalf("buy=%+v", buy)
		}
		etfPLN := rows[6]
		if etfPLN.TaxWrapper != "IKZE" || bossaStrVal(etfPLN.OrderID) != "Z20000000001" || !etfPLN.Fee.Equal(bossaMustDec(t, "0.00")) ||
			!etfPLN.GrossAmount.Equal(bossaMustDec(t, "3281.00")) || !etfPLN.NetAmount.Equal(bossaMustDec(t, "-3281.00")) {
			t.Fatalf("etfPLN=%+v", etfPLN)
		}
		fxOut, fxIn := rows[7], rows[8]
		if fxOut.FxPairID == nil || fxIn.FxPairID == nil || *fxOut.FxPairID != *fxIn.FxPairID {
			t.Fatalf("fx pair mismatch %v %v", fxOut.FxPairID, fxIn.FxPairID)
		}
		if fxOut.FxRate == nil || !fxOut.FxRate.Equal(bossaMustDec(t, "4.2500")) {
			t.Fatalf("fx rate %v", fxOut.FxRate)
		}
		etfUSD := rows[12]
		if bossaStrVal(etfUSD.ISIN) != "IE00B3WJKG14" || etfUSD.Currency != "USD" || etfUSD.TaxWrapper != "STANDARD" {
			t.Fatalf("etfUSD=%+v", etfUSD)
		}
		divKty := rows[13]
		if bossaStrVal(divKty.Ticker) != "KETY" || !divKty.Tax.Equal(bossaMustDec(t, "0.00")) {
			t.Fatalf("divKty=%+v", divKty)
		}
		divDBK := rows[14]
		if divDBK.DividendNetPct == nil || !divDBK.DividendNetPct.Equal(bossaMustDec(t, "73.62")) ||
			!divDBK.GrossAmount.Equal(bossaMustDec(t, "100.00")) || !divDBK.Tax.Equal(bossaMustDec(t, "26.38")) {
			t.Fatalf("divDBK=%+v pct=%v", divDBK, divDBK.DividendNetPct)
		}
		if rows[15].TxType == nil || *rows[15].TxType != "DIVIDEND_REVERSAL" {
			t.Fatalf("rev=%+v", rows[15])
		}
		sell := rows[17]
		if !sell.GrossAmount.Equal(bossaMustDec(t, "700.00")) || !sell.Fee.Equal(bossaMustDec(t, "4.50")) || bossaStrVal(sell.ExternalID) != "bossa:order:100000000003" {
			t.Fatalf("sell=%+v", sell)
		}
		if rows[18].FxPairID == nil || rows[19].FxPairID == nil || *rows[18].FxPairID != *rows[19].FxPairID {
			t.Fatalf("second fx pair mismatch")
		}
	}
}

func TestParseBossaCSVRejectsMalformed(t *testing.T) {
	cases := []struct {
		name    string
		payload []byte
		wantSub string
	}{
		{"empty", []byte{}, "empty"},
		{"header", []byte("Date;Account;Currency;Title;Amount\n01.01.2025;IKE 1;PLN;Test;10,00"), "header"},
		{"bad date", []byte("Data;Rachunek;Waluta;Tytuł operacji;Wartość\n2025-01-01;IKE 1;PLN;Przelew do DM BOŚ;10,00"), "invalid date"},
		{"dot amount", []byte("Data;Rachunek;Waluta;Tytuł operacji;Wartość\n01.01.2025;IKE 1;PLN;Przelew do DM BOŚ;10.00"), "Wartość"},
		{"invalid utf8", []byte{'D', 0xFF, 0xFE}, "UTF-8"},
		{"wrong cols", []byte("Data;Rachunek;Waluta;Tytuł operacji;Wartość\n01.01.2025;IKE 1;PLN;10,00"), "columns"},
	}
	for _, tc := range cases {
		_, err := parseBossaCSVForTest(tc.payload)
		if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Errorf("%s: err=%v want containing %q", tc.name, err, tc.wantSub)
		}
	}
}

func TestParseBossaUnrecognizedWarningAndUnpairedFX(t *testing.T) {
	payload := []byte("Data;Rachunek;Waluta;Tytuł operacji;Wartość\n" +
		"02.01.2025;OKI 999999;PLN;Przelew do DM BOŚ;1000,00\n" +
		"03.01.2025;OKI 999999;PLN;Nieznana operacja testowa;-15,00\n" +
		"04.01.2025;OKI 999999;EUR;Wymiana waluty PLN/EUR 4.2500;500,00\n")
	rows, err := parseBossaCSVForTest(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].TaxWrapper != "OKI" {
		t.Fatalf("rows=%+v", rows)
	}
	if rows[1].TxType != nil || rows[1].Status != "warning" || rows[1].Warning == nil || !strings.Contains(*rows[1].Warning, "Nieznana operacja testowa") {
		t.Fatalf("unrecognized=%+v", rows[1])
	}
	if rows[2].Warning == nil || !strings.Contains(*rows[2].Warning, "Unpaired FX inflow") {
		t.Fatalf("unpaired fx=%+v", rows[2])
	}
}

type bossaGoldenRow struct {
	AccountRaw      string  `json:"account_raw"`
	Amount          *string `json:"amount"`
	Currency        string  `json:"currency"`
	DividendNetPct  *string `json:"dividend_net_pct"`
	ExternalID      *string `json:"external_id"`
	Fee             *string `json:"fee"`
	FxFromCurrency  *string `json:"fx_from_currency"`
	FxPairID        *string `json:"fx_pair_id"`
	FxRate          *string `json:"fx_rate"`
	FxToCurrency    *string `json:"fx_to_currency"`
	GrossAmount     *string `json:"gross_amount"`
	ImportHash      *string `json:"import_hash"`
	InstrumentName  *string `json:"instrument_name"`
	IsDuplicate     bool    `json:"is_duplicate"`
	ISIN            *string `json:"isin"`
	NetAmount       *string `json:"net_amount"`
	OccurrenceIndex int     `json:"occurrence_index"`
	OperationTitle  string  `json:"operation_title"`
	OrderID         *string `json:"order_id"`
	Quantity        *string `json:"quantity"`
	RowNumber       int     `json:"row_number"`
	Status          string  `json:"status"`
	Tax             *string `json:"tax"`
	TaxWrapper      string  `json:"tax_wrapper"`
	Ticker          *string `json:"ticker"`
	TradeDate       string  `json:"trade_date"`
	TxType          *string `json:"tx_type"`
	UnitPrice       *string `json:"unit_price"`
	Warning         *string `json:"warning"`
}

func formatBossaDecimalPreserve(d decimal.Decimal) string {
	if d.Exponent() >= 0 {
		return d.String()
	}
	return d.StringFixed(-d.Exponent())
}

func bossaDecStr(p *decimal.Decimal) *string {
	if p == nil {
		return nil
	}
	s := formatBossaDecimalPreserve(*p)
	return &s
}

func bossaStrPtrEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestBossaGoldenMaster(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "bossa.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Rows []bossaGoldenRow `json:"rows"`
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	rows, err := parseBossaCSVForTest(bossaGoldenPayload())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(golden.Rows) {
		t.Fatalf("len rows=%d golden=%d", len(rows), len(golden.Rows))
	}
	for i, g := range golden.Rows {
		r := rows[i]
		checks := []struct {
			name string
			ok   bool
		}{
			{"account_raw", r.AccountRaw == g.AccountRaw},
			{"amount", bossaStrPtrEq(bossaDecStr(&r.Amount), g.Amount)},
			{"currency", r.Currency == g.Currency},
			{"dividend_net_pct", bossaStrPtrEq(bossaDecStr(r.DividendNetPct), g.DividendNetPct)},
			{"external_id", bossaStrPtrEq(r.ExternalID, g.ExternalID)},
			{"fee", bossaStrPtrEq(bossaDecStr(&r.Fee), g.Fee)},
			{"fx_from_currency", bossaStrPtrEq(r.FxFromCurrency, g.FxFromCurrency)},
			{"fx_pair_id", bossaStrPtrEq(r.FxPairID, g.FxPairID)},
			{"fx_rate", bossaStrPtrEq(bossaDecStr(r.FxRate), g.FxRate)},
			{"fx_to_currency", bossaStrPtrEq(r.FxToCurrency, g.FxToCurrency)},
			{"gross_amount", bossaStrPtrEq(bossaDecStr(&r.GrossAmount), g.GrossAmount)},
			{"import_hash", bossaStrPtrEq(r.ImportHash, g.ImportHash)},
			{"instrument_name", bossaStrPtrEq(r.InstrumentName, g.InstrumentName)},
			{"is_duplicate", r.IsDuplicate == g.IsDuplicate},
			{"isin", bossaStrPtrEq(r.ISIN, g.ISIN)},
			{"net_amount", bossaStrPtrEq(bossaDecStr(&r.NetAmount), g.NetAmount)},
			{"occurrence_index", r.OccurrenceIndex == g.OccurrenceIndex},
			{"operation_title", r.OperationTitle == g.OperationTitle},
			{"order_id", bossaStrPtrEq(r.OrderID, g.OrderID)},
			{"quantity", bossaStrPtrEq(bossaDecStr(&r.Quantity), g.Quantity)},
			{"row_number", r.RowNumber == g.RowNumber},
			{"status", r.Status == g.Status},
			{"tax", bossaStrPtrEq(bossaDecStr(&r.Tax), g.Tax)},
			{"tax_wrapper", r.TaxWrapper == g.TaxWrapper},
			{"ticker", bossaStrPtrEq(r.Ticker, g.Ticker)},
			{"trade_date", r.TradeDate == g.TradeDate},
			{"tx_type", bossaStrPtrEq(r.TxType, g.TxType)},
			{"unit_price", bossaStrPtrEq(bossaDecStr(&r.UnitPrice), g.UnitPrice)},
			{"warning", bossaStrPtrEq(r.Warning, g.Warning)},
		}
		for _, c := range checks {
			if !c.ok {
				gotJSON, _ := json.Marshal(r)
				t.Errorf("row %d field %s mismatch: got %s golden %+v", i, c.name, gotJSON, g)
			}
		}
	}
}

func openBossaTestDB(t *testing.T) *pingdb.DBManager {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := pingdb.OpenInitialized(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func countBossaRows(t *testing.T, mgr *pingdb.DBManager, table string) int {
	t.Helper()
	var n int
	if err := mgr.DB().QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func bossaTestPreview(ctx context.Context, mgr *pingdb.DBManager, payload []byte) (*UnifiedPreview, error) {
	file, err := ExtractCSV("bossa.csv", payload)
	if err != nil {
		return nil, err
	}
	return (BossaAdapter{}).Preview(ctx, mgr.DB(), []ExtractedFile{file}, PreviewOptions{})
}

func bossaTestCommit(ctx context.Context, mgr *pingdb.DBManager, payload []byte) (*UnifiedCommitResult, error) {
	file, err := ExtractCSV("bossa.csv", payload)
	if err != nil {
		return nil, err
	}
	return (BossaAdapter{}).Commit(ctx, mgr, []ExtractedFile{file}, CommitOptions{})
}

func TestBossaPreviewCommitIdempotent(t *testing.T) {
	mgr := openBossaTestDB(t)
	ctx := context.Background()
	payload := buildFullSyntheticBossaCSV(false, false)

	preview, err := bossaTestPreview(ctx, mgr, payload)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Total != 20 || preview.New != 20 || preview.Duplicates != 0 || preview.Warnings != 0 {
		t.Fatalf("preview=%+v", preview)
	}
	if len(preview.AccountsToCreate) != 3 || len(preview.InstrumentsToCreate) != 3 {
		t.Fatalf("to_create accounts=%v instruments=%v", preview.AccountsToCreate, preview.InstrumentsToCreate)
	}
	if countBossaRows(t, mgr, "transactions") != 0 || countBossaRows(t, mgr, "accounts") != 0 {
		t.Fatal("preview must be read-only")
	}

	result, err := bossaTestCommit(ctx, mgr, payload)
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 20 || result.SkippedDuplicates != 0 || result.CreatedAccounts != 3 || result.CreatedInstruments != 3 {
		t.Fatalf("result=%+v", result)
	}
	if countBossaRows(t, mgr, "transactions") != 20 {
		t.Fatalf("transactions=%d want 20", countBossaRows(t, mgr, "transactions"))
	}
	rows, err := mgr.DB().Query("SELECT name, tax_wrapper FROM accounts ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	wrappers := map[string]string{}
	for rows.Next() {
		var n, w string
		if err := rows.Scan(&n, &w); err != nil {
			t.Fatal(err)
		}
		wrappers[n] = w
	}
	if wrappers["BOSSA IKE 111111"] != "IKE" || wrappers["BOSSA IKZE 222222"] != "IKZE" || wrappers["BOSSA RACHUNEK 333333"] != "STANDARD" {
		t.Fatalf("wrappers=%v", wrappers)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	var ktyDivInst, ktyInst int64
	if err := mgr.DB().QueryRow(`SELECT t.instrument_id FROM transactions t WHERE t.tx_type='DIVIDEND' AND t.currency='PLN'`).Scan(&ktyDivInst); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DB().QueryRow(`SELECT id FROM instruments WHERE ticker='KTY'`).Scan(&ktyInst); err != nil {
		t.Fatal(err)
	}
	if ktyDivInst != ktyInst {
		t.Fatalf("kty dividend instrument %d want %d", ktyDivInst, ktyInst)
	}
	var iuitCurrencies int
	if err := mgr.DB().QueryRow(`SELECT count(DISTINCT t.currency) FROM transactions t JOIN instruments i ON i.id=t.instrument_id WHERE i.isin='IE00B3WJKG14'`).Scan(&iuitCurrencies); err != nil {
		t.Fatal(err)
	}
	if iuitCurrencies != 2 {
		t.Fatalf("IUIT currencies=%d want 2", iuitCurrencies)
	}

	preview2, err := bossaTestPreview(ctx, mgr, payload)
	if err != nil {
		t.Fatal(err)
	}
	if preview2.New != 0 || preview2.Duplicates != 20 || len(preview2.AccountsToCreate) != 0 || len(preview2.InstrumentsToCreate) != 0 {
		t.Fatalf("preview2=%+v", preview2)
	}
	result2, err := bossaTestCommit(ctx, mgr, payload)
	if err != nil {
		t.Fatal(err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 20 || result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 {
		t.Fatalf("reimport=%+v", result2)
	}
	if countBossaRows(t, mgr, "transactions") != 20 {
		t.Fatalf("after reimport transactions=%d want 20", countBossaRows(t, mgr, "transactions"))
	}
}

func TestBossaUCITSMicInference(t *testing.T) {
	mgr := openBossaTestDB(t)
	ctx := context.Background()
	payload := []byte(strings.Join([]string{
		"Data;Rachunek;Waluta;Tytuł operacji;Wartość",
		"10.01.2025;IKE 111111;PLN;Rozliczenie transakcji kupna: Vanguard S&P 500 UCITS ETF acc (IE00BFMXXD54) VUAA 4.000000 x 400.000000 PLN nr Z20000000011;-1614,00",
		"15.02.2025;IKZE 222222;USD;Rozliczenie transakcji kupna: iShares S&P 500 Tech UCITS ETF (IE00B3WJKG14) IUIT 10.000000 x 35.000000 USD nr Z20000000012;-350,00",
		"16.02.2025;IKZE 222222;EUR;Rozliczenie transakcji kupna: iShares Core MSCI World UCITS ETF (IE00B4L5Y983) EUNL 2.000000 x 100.000000 EUR nr Z20000000013;-200,00",
	}, "\n") + "\n")
	if _, err := bossaTestCommit(ctx, mgr, payload); err != nil {
		t.Fatal(err)
	}
	mics := map[string]string{}
	rows, err := mgr.DB().Query("SELECT ticker, exchange_mic FROM instruments")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ticker, mic string
		if err := rows.Scan(&ticker, &mic); err != nil {
			t.Fatal(err)
		}
		mics[ticker] = mic
	}
	if mics["VUAA"] != "XLON" || mics["IUIT"] != "XLON" || mics["EUNL"] != "XETR" {
		t.Fatalf("mics=%v", mics)
	}
}

func TestBossaCommitIntoPythonFixtureDBCopy(t *testing.T) {
	src := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Skipf("fixture.db unavailable: %v", err)
	}
	path := filepath.Join(t.TempDir(), "fixture.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := pingdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	before := countBossaRows(t, mgr, "transactions")

	res, err := bossaTestCommit(ctx, mgr, bossaGoldenPayload())
	if err != nil {
		t.Fatal(err)
	}
	if res.Inserted != 7 {
		t.Fatalf("first commit inserted=%d want 7 (%+v)", res.Inserted, res)
	}
	if res.CreatedInstruments != 0 {
		t.Fatalf("created instruments=%d want 0", res.CreatedInstruments)
	}
	res2, err := bossaTestCommit(ctx, mgr, bossaGoldenPayload())
	if err != nil {
		t.Fatal(err)
	}
	if res2.Inserted != 0 || res2.SkippedDuplicates != 7 {
		t.Fatalf("reimport=%+v want 0/7", res2)
	}
	if got := countBossaRows(t, mgr, "transactions"); got != before+7 {
		t.Fatalf("transactions=%d want %d", got, before+7)
	}
}
