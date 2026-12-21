package imports

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/imports/testxlsx"
	"pingfin/internal/money"
)

func xtbMustDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("decimal %q: %v", s, err)
	}
	return d
}

func xtbSetRow(t *testing.T, f *testxlsx.Workbook, sheet string, rowNum int, values []any) {
	t.Helper()
	for i, v := range values {
		col := testxlsx.ColumnLetter(i + 1)
		if v == nil {
			continue
		}
		if err := f.SetCellValue(sheet, col+strconv.Itoa(rowNum), v); err != nil {
			t.Fatalf("set %s%d: %v", col, rowNum, err)
		}
	}
}

func xtbDate(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, time.UTC)
}

// xtbBuildSyntheticWorkbook mirrors _build_synthetic_xtb_workbook in
// tests/test_import_xtb.py. currency nil means Open Positions!D5 is "" when
// the sheet is included.
func xtbBuildSyntheticWorkbook(t *testing.T, accountNumber string, currency *string, includeOpen, includeClosed bool, cashRows [][]any, includeTotalFooter bool) []byte {
	t.Helper()
	f := testxlsx.New()
	defer func() { _ = f.Close() }()

	cashSheet := "Cash Operations"
	if includeClosed {
		_ = f.SetSheetName("Sheet1", "Closed Positions")
		xtbSetRow(t, f, "Closed Positions", 1, []any{"Account number", accountNumber})
		xtbSetRow(t, f, "Closed Positions", 2, []any{"Closed Positions"})
		xtbSetRow(t, f, "Closed Positions", 3, []any{"Date from (UTC)", xtbDate(2025, 1, 1, 0, 0)})
		xtbSetRow(t, f, "Closed Positions", 4, []any{"Date to (UTC)", xtbDate(2026, 11, 30, 23, 59)})
		xtbSetRow(t, f, "Closed Positions", 5, []any{
			"Instrument", "Ticker", "Category", "Type", "Volume", "Open Price",
			"Open Time (UTC)", "Close Price", "Close Time (UTC)", "Product",
			"Profit/Loss", "Gross Profit", "Purchase Value", "Sale Value",
			"Stop Loss", "Take Profit", "Commission", "Margin", "Swap", "Rollover",
			"Open Conversion Rate", "Close Conversion Rate", "Close Origin",
			"Position ID", "Comment",
		})
		xtbSetRow(t, f, "Closed Positions", 6, []any{
			"Acme Corp", "ACME.US", "STOCK", "BUY", 5.0, 200.0,
			xtbDate(2025, 2, 10, 14, 30), 220.0, xtbDate(2025, 6, 15, 15, 0),
			"My Trades", 100.0, 100.0, 1000.0, 1100.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0,
			"", "", "Market", 800000003.0, "CLOSE BUY 5 @ 220.00",
		})
		xtbSetRow(t, f, "Closed Positions", 7, []any{"Profit/loss", "", "", "", "", "", "", "", "", "", 100.0, 100.0})
		if _, err := f.NewSheet(cashSheet); err != nil {
			t.Fatalf("new sheet: %v", err)
		}
	} else {
		_ = f.SetSheetName("Sheet1", cashSheet)
	}

	xtbSetRow(t, f, cashSheet, 1, []any{"Account number", accountNumber})
	xtbSetRow(t, f, cashSheet, 2, []any{"Cash Operations"})
	xtbSetRow(t, f, cashSheet, 3, []any{"Date from (UTC)", xtbDate(2025, 1, 1, 0, 0)})
	xtbSetRow(t, f, cashSheet, 4, []any{"Date to (UTC)", xtbDate(2026, 11, 30, 23, 59)})
	xtbSetRow(t, f, cashSheet, 5, []any{
		"Type", "Instrument", "Ticker", "Category", "Time", "Amount", "ID", "Comment", "Product", "Position ID",
	})

	rowNum := 6
	total := decimal.Zero
	for _, r := range cashRows {
		rowNum++
		xtbSetRow(t, f, cashSheet, rowNum, r)
		if len(r) >= 6 {
			switch v := r[5].(type) {
			case float64:
				total = total.Add(decimal.NewFromFloat(v))
			case decimal.Decimal:
				total = total.Add(v)
			}
		}
	}
	if includeTotalFooter {
		rowNum++
		xtbSetRow(t, f, cashSheet, rowNum, []any{"Total", "", "", "", "", total.InexactFloat64(), "", "", "", ""})
	}

	if includeOpen {
		if _, err := f.NewSheet("Open Positions"); err != nil {
			t.Fatalf("new sheet: %v", err)
		}
		ccy := ""
		if currency != nil {
			ccy = *currency
		}
		xtbSetRow(t, f, "Open Positions", 1, []any{"Account number", accountNumber})
		xtbSetRow(t, f, "Open Positions", 2, []any{"Open Positions"})
		xtbSetRow(t, f, "Open Positions", 3, []any{"Data as of report generated", xtbDate(2026, 11, 30, 23, 59)})
		xtbSetRow(t, f, "Open Positions", 4, []any{"Product", "Metric", "Amount", "Currency"})
		xtbSetRow(t, f, "Open Positions", 5, []any{"My Trades", "Open position value", 1500.0, ccy})
		xtbSetRow(t, f, "Open Positions", 6, []any{"My Trades", "Open position profit", 125.0, ccy})
		xtbSetRow(t, f, "Open Positions", 8, []any{"Note", "Summary values and open positions are shown as of the report generation time"})
		xtbSetRow(t, f, "Open Positions", 9, []any{
			"Product", "Instrument/Position", "Ticker", "Category", "Type", "Volume", "Value",
			"Current price", "Open price", "Open time (UTC)", "Stop Loss", "Take Profit",
			"Net Profit %", "Net Profit", "Gross Profit", "Margin", "Open Commission", "Swap", "Rollover",
		})
		xtbSetRow(t, f, "Open Positions", 10, []any{
			"My Trades", "Vanguard S&P 500 ETF", "VOO.US", "ETF", "", 2.25, 1150.0,
			"", 500.0, "", 0, 0, 2.22, 25.0, 25.0, 0, 0, 0, 0,
		})
		xtbSetRow(t, f, "Open Positions", 11, []any{
			"My Trades", "800000008", "VOO.US", "", "BUY", 2.25, 1150.0,
			511.11, 500.0, xtbDate(2026, 9, 10, 14, 0), 0, 0, 2.22, 25.0, 25.0, 0, 0, 0, 0,
		})
	}

	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}
	return buf.Bytes()
}

// xtbDefaultCashRows mirrors default_rows in the Python builder.
func xtbDefaultCashRows() [][]any {
	return [][]any{
		{"Correction", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 11, 20, 12, 0), 0.02, "900000020", "corr Sec Fee adj ACME.US 20261119", "My Trades", "800000010"},
		{"Correction", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 11, 19, 12, 0), -0.01, "900000019", "corr Sec Fee adj ACME.US 20261118", "My Trades", "800000010"},
		{"SEC fee", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 11, 18, 16, 0), -0.03, "900000018", "Sec Fee adj ACME.US 20261118", "My Trades", "800000010"},
		{"Stock sell", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 11, 18, 15, 30), 343.75, "900000017", "CLOSE BUY ACME.US 1.2500/2.5000 @ 275.00", "My Trades", "800000010"},
		{"Stock sell", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 10, 15, 14, 15), 1100.00, "900000016", "CLOSE BUY ACME.US 4 @ 275.00", "My Trades", "800000009"},
		{"Stock purchase", "Vanguard S&P 500 ETF", "VOO.US", "ETF", xtbDate(2026, 9, 10, 14, 0), -1125.00, "900000015", "OPEN BUY VOO.US 2.2500/2.2500 @ 500.00", "My Trades", "800000008"},
		{"Stock purchase", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 9, 1, 14, 0), -1000.00, "900000014", "OPEN BUY ACME.US 4 @ 250.00", "My Trades", "800000009"},
		{"Dividend", "Tiny Micro Inc", "TINY.US", "STOCK", xtbDate(2026, 8, 25, 10, 0), 0.0, "900000013", "TINY.US USD 0.01/ SHR", "My Trades", ""},
		{"Withholding tax", "Globex Inc", "GLBX.US", "STOCK", xtbDate(2026, 8, 20, 9, 0), -3.00, "900000012", "GLBX.US USD WHT 15%", "My Trades", ""},
		{"Dividend", "Globex Inc", "GLBX.US", "STOCK", xtbDate(2026, 8, 20, 9, 0), 20.00, "900000011", "GLBX.US USD 2.00/ SHR", "My Trades", ""},
		{"Free funds interest tax", "", "", "", xtbDate(2026, 7, 1, 2, 0), -1.90, "900000010", "Free-funds Interest Tax 2026-06", "My Trades", ""},
		{"Free funds interest", "", "", "", xtbDate(2026, 7, 1, 2, 0), 10.00, "900000009", "Free-funds Interest 2026-06", "My Trades", ""},
		{"Withdrawal", "", "", "", xtbDate(2026, 6, 20, 11, 0), -200.00, "900000008", "Bank withdrawal ref=W123", "My Trades", ""},
		{"Stock sell", "Globex Inc", "GLBX.US", "STOCK", xtbDate(2025, 8, 10, 15, 0), 200.00, "900000007", "CLOSE BUY 1.2500/2.5000 @ 160.00", "My Trades", "800000004"},
		{"Stock sell", "Acme Corp", "ACME.US", "STOCK", xtbDate(2025, 6, 15, 15, 0), 1100.00, "900000006", "CLOSE BUY 5 @ 220.00", "My Trades", "800000003"},
		{"Stock purchase", "Globex Inc", "GLBX.US", "STOCK", xtbDate(2025, 4, 1, 14, 0), -375.00, "900000005", "OPEN BUY 2.5000/2.5000 @ 150.00", "My Trades", "800000004"},
		{"Stock purchase", "Acme Corp", "ACME.US", "STOCK", xtbDate(2025, 2, 10, 14, 30), -1000.00, "900000004", "OPEN BUY 5 @ 200.00", "My Trades", "800000003"},
		{"Deposit", "", "", "", xtbDate(2025, 1, 5, 10, 0), 5000.00, "900000001", "Demo Bank deposit, id=dep-1", "My Trades", ""},
	}
}

// xtbGoldenWorkbook mirrors _xtb_payload in the retired golden exporter.
func xtbGoldenWorkbook(t *testing.T) []byte {
	t.Helper()
	f := testxlsx.New()
	defer func() { _ = f.Close() }()
	_ = f.SetSheetName("Sheet1", "Cash Operations")
	xtbSetRow(t, f, "Cash Operations", 1, []any{"Account number", "99900001"})
	xtbSetRow(t, f, "Cash Operations", 2, []any{"Open Positions"})
	xtbSetRow(t, f, "Cash Operations", 4, []any{"Date from (UTC)", xtbDate(2025, 1, 1, 0, 0)})
	xtbSetRow(t, f, "Cash Operations", 5, []any{"Date to (UTC)", xtbDate(2025, 12, 31, 0, 0)})
	xtbSetRow(t, f, "Cash Operations", 6, []any{
		"Type", "Instrument", "Ticker", "Category", "Time", "Amount", "ID", "Comment", "Product", "Position ID",
	})
	rows := [][]any{
		{"stock purchase", "Acme Corp", "ACME.US", "STOCK", xtbDate(2025, 2, 10, 10, 0), -1000.00, "900000001", "OPEN BUY 5 @ 200.00", "My Trades", "800000001"},
		{"Stock sell", "Acme Corp", "ACME.US", "STOCK", xtbDate(2025, 6, 15, 10, 0), 1100.00, "900000002", "CLOSE BUY 5 @ 220.00", "My Trades", "800000001"},
		{"DIVIDEND", "Acme Corp", "ACME.US", "STOCK", xtbDate(2025, 3, 1, 10, 0), 25.00, "900000003", "Dividend ACME.US 0.50 USD", "My Trades", ""},
		{"Transfer", "", "", "", xtbDate(2025, 1, 5, 10, 0), 5000.00, "900000004", "", "", ""},
		{"CASHBACK", "", "", "", xtbDate(2025, 7, 1, 10, 0), 7.50, "900000005", "", "", ""},
		{"Close trade", "Acme CFD", "ACME.CFD", "CFD", xtbDate(2025, 8, 1, 10, 0), 42.00, "900000006", "", "", "800000009"},
		{"SEC fee", "Acme Corp", "ACME.US", "STOCK", xtbDate(2025, 2, 10, 10, 1), -0.03, "900000007", "Sec Fee adj ACME.US 20250210", "My Trades", "800000001"},
		{"Currency conversion", "", "", "", xtbDate(2025, 1, 6, 10, 0), -500.00, "900000008", "", "", ""},
	}
	for i, r := range rows {
		xtbSetRow(t, f, "Cash Operations", 7+i, r)
	}
	xtbSetRow(t, f, "Cash Operations", 15, []any{"Total", "", "", "", "", 4691.97, "", "", "", ""})
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}
	return buf.Bytes()
}

func TestXTBGoldenMaster(t *testing.T) {
	parsed, err := ParseXTBXLSX(xtbGoldenWorkbook(t), "USD_99900001_2025-01-01_2025-12-31.xlsx")
	if err != nil {
		t.Fatalf("ParseXTBXLSX: %v", err)
	}
	goldenData, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "xtb.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var golden map[string]any
	if err := json.Unmarshal(goldenData, &golden); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}

	if parsed.AccountNumber != golden["account_number"] {
		t.Errorf("account_number = %q, want %v", parsed.AccountNumber, golden["account_number"])
	}
	if parsed.Currency != golden["currency"] {
		t.Errorf("currency = %q, want %v", parsed.Currency, golden["currency"])
	}
	if parsed.TaxWrapper != golden["tax_wrapper"] {
		t.Errorf("tax_wrapper = %q, want %v", parsed.TaxWrapper, golden["tax_wrapper"])
	}
	if float64(parsed.SkippedFooterRows) != golden["skipped_footer_rows"] {
		t.Errorf("skipped_footer_rows = %d, want %v", parsed.SkippedFooterRows, golden["skipped_footer_rows"])
	}
	if len(parsed.Warnings) != 0 {
		t.Errorf("warnings = %v, want []", parsed.Warnings)
	}

	rowsJSON, err := xtbMarshalRowsGoldenJSON(parsed.Rows)
	if err != nil {
		t.Fatalf("marshal rows: %v", err)
	}
	var gotRows []map[string]any
	if err := json.Unmarshal(rowsJSON, &gotRows); err != nil {
		t.Fatalf("unmarshal rows: %v", err)
	}
	wantRows, ok := golden["rows"].([]any)
	if !ok {
		t.Fatalf("golden rows not a list")
	}
	if len(gotRows) != len(wantRows) {
		t.Fatalf("row count = %d, want %d", len(gotRows), len(wantRows))
	}
	for i := range wantRows {
		want := wantRows[i].(map[string]any)
		got := gotRows[i]
		if !reflect.DeepEqual(got, want) {
			gotJSON, _ := json.MarshalIndent(got, "", "  ")
			wantJSON, _ := json.MarshalIndent(want, "", "  ")
			t.Errorf("row %d mismatch:\n got: %s\nwant: %s", i, gotJSON, wantJSON)
		}
		// import_hash verbatim is the critical golden invariant; flag explicitly.
		if got["import_hash"] != want["import_hash"] {
			t.Errorf("row %d import_hash = %v, want %v", i, got["import_hash"], want["import_hash"])
		}
	}
}

func xtbRowsByID(rows []*XTBParsedRow) map[string]*XTBParsedRow {
	byID := map[string]*XTBParsedRow{}
	for _, r := range rows {
		byID[r.OpID] = r
	}
	return byID
}

func xtbTxType(r *XTBParsedRow) string {
	if r.TxType == nil {
		return ""
	}
	return *r.TxType
}

func TestXTBParseFullSpecAndCommentVariants(t *testing.T) {
	usd := "USD"
	content := xtbBuildSyntheticWorkbook(t, "99900001", &usd, true, true, xtbDefaultCashRows(), true)
	parsed, err := ParseXTBXLSX(content, "USD_99900001_2025-01-01_2026-11-30.xlsx")
	if err != nil {
		t.Fatalf("ParseXTBXLSX: %v", err)
	}
	if parsed.AccountNumber != "99900001" || parsed.Currency != "USD" || parsed.TaxWrapper != "STANDARD" {
		t.Errorf("header = %q/%q/%q, want 99900001/USD/STANDARD", parsed.AccountNumber, parsed.Currency, parsed.TaxWrapper)
	}
	if parsed.SkippedFooterRows != 1 {
		t.Errorf("skipped_footer_rows = %d, want 1", parsed.SkippedFooterRows)
	}
	if len(parsed.Warnings) != 0 {
		t.Errorf("warnings = %v, want []", parsed.Warnings)
	}
	if len(parsed.Rows) != 18 {
		t.Fatalf("rows = %d, want 18", len(parsed.Rows))
	}
	byID := xtbRowsByID(parsed.Rows)
	assertDec := func(id, field string, got decimal.Decimal, want string) {
		if !got.Equal(xtbMustDecimal(t, want)) {
			t.Errorf("%s.%s = %s, want %s", id, field, got.String(), want)
		}
	}

	buy := byID["900000004"]
	if xtbTxType(buy) != "BUY" || buy.Ticker != "ACME" || buy.ExchangeMIC != "XNAS" {
		t.Errorf("buy legacy whole = %+v", buy)
	}
	assertDec("900000004", "quantity", buy.Quantity, "5.00000000")
	assertDec("900000004", "price", buy.Price, "200.000000")
	assertDec("900000004", "gross", buy.GrossAmount, "1000.00")
	assertDec("900000004", "net", buy.NetAmount, "-1000.00")

	assertDec("900000005", "quantity", byID["900000005"].Quantity, "2.50000000")
	assertDec("900000005", "price", byID["900000005"].Price, "150.000000")
	assertDec("900000014", "quantity", byID["900000014"].Quantity, "4.00000000")
	assertDec("900000014", "price", byID["900000014"].Price, "250.000000")

	etf := byID["900000015"]
	if etf.Category != "ETF" || etf.Ticker != "VOO" {
		t.Errorf("etf buy = %+v", etf)
	}
	assertDec("900000015", "quantity", etf.Quantity, "2.25000000")
	assertDec("900000015", "price", etf.Price, "500.000000")
	assertDec("900000015", "net", etf.NetAmount, "-1125.00")

	assertDec("900000007", "quantity", byID["900000007"].Quantity, "1.25000000")
	assertDec("900000007", "price", byID["900000007"].Price, "160.000000")
	assertDec("900000007", "net", byID["900000007"].NetAmount, "200.00")
	assertDec("900000017", "quantity", byID["900000017"].Quantity, "1.25000000")
	assertDec("900000017", "price", byID["900000017"].Price, "275.000000")
	assertDec("900000017", "net", byID["900000017"].NetAmount, "343.75")

	aggDiv := byID["900000011"]
	if xtbTxType(aggDiv) != "DIVIDEND" || aggDiv.PositionID != "" {
		t.Errorf("agg div = %+v", aggDiv)
	}
	assertDec("900000011", "price", aggDiv.Price, "2.000000")
	assertDec("900000011", "net", aggDiv.NetAmount, "20.00")

	zeroDiv := byID["900000013"]
	if xtbTxType(zeroDiv) != "DIVIDEND" || zeroDiv.IsSkipped {
		t.Errorf("zero div = %+v", zeroDiv)
	}
	assertDec("900000013", "net", zeroDiv.NetAmount, "0.00")

	if xtbTxType(byID["900000012"]) != "TAX" {
		t.Errorf("wht tx_type = %q", xtbTxType(byID["900000012"]))
	}
	assertDec("900000012", "tax", byID["900000012"].Tax, "3.00")
	assertDec("900000012", "net", byID["900000012"].NetAmount, "-3.00")
	if xtbTxType(byID["900000001"]) != "DEPOSIT" || byID["900000001"].Ticker != "" {
		t.Errorf("deposit = %+v", byID["900000001"])
	}
	assertDec("900000001", "net", byID["900000001"].NetAmount, "5000.00")
	if xtbTxType(byID["900000008"]) != "WITHDRAWAL" {
		t.Errorf("withdrawal tx_type = %q", xtbTxType(byID["900000008"]))
	}
	assertDec("900000008", "net", byID["900000008"].NetAmount, "-200.00")
	if xtbTxType(byID["900000009"]) != "INTEREST" {
		t.Errorf("interest tx_type = %q", xtbTxType(byID["900000009"]))
	}
	assertDec("900000009", "net", byID["900000009"].NetAmount, "10.00")
	if xtbTxType(byID["900000010"]) != "TAX" {
		t.Errorf("interest tax tx_type = %q", xtbTxType(byID["900000010"]))
	}
	assertDec("900000010", "tax", byID["900000010"].Tax, "1.90")
	assertDec("900000010", "net", byID["900000010"].NetAmount, "-1.90")
	if xtbTxType(byID["900000018"]) != "FEE" {
		t.Errorf("sec fee tx_type = %q", xtbTxType(byID["900000018"]))
	}
	assertDec("900000018", "fee", byID["900000018"].Fee, "0.03")
	assertDec("900000018", "net", byID["900000018"].NetAmount, "-0.03")
	if xtbTxType(byID["900000019"]) != "FEE" {
		t.Errorf("correction- tx_type = %q", xtbTxType(byID["900000019"]))
	}
	assertDec("900000019", "fee", byID["900000019"].Fee, "0.01")
	if xtbTxType(byID["900000020"]) != "ADJUSTMENT" {
		t.Errorf("correction+ tx_type = %q", xtbTxType(byID["900000020"]))
	}
	assertDec("900000020", "net", byID["900000020"].NetAmount, "0.02")
}

func TestXTBCurrencyFallbacksAndUnrecognizedTypeWarning(t *testing.T) {
	rows := [][]any{
		{"Deposit", "", "", "", xtbDate(2026, 3, 1, 8, 0), 1000.0, "700000001", "Bank transfer", "My Trades", ""},
		{"Mystery bonus", "", "", "", xtbDate(2026, 3, 2, 8, 0), 25.0, "700000002", "Unknown promo", "My Trades", ""},
	}
	eurContent := xtbBuildSyntheticWorkbook(t, "88800002", nil, false, false, rows, true)
	parsedEUR, err := ParseXTBXLSX(eurContent, "EUR_88800002_IKE_2026-01-01_2026-06-30.xlsx")
	if err != nil {
		t.Fatalf("ParseXTBXLSX EUR: %v", err)
	}
	if parsedEUR.Currency != "EUR" {
		t.Errorf("currency = %q, want EUR", parsedEUR.Currency)
	}
	if parsedEUR.TaxWrapper != "IKE" {
		t.Errorf("tax_wrapper = %q, want IKE", parsedEUR.TaxWrapper)
	}
	if len(parsedEUR.Warnings) != 1 || !strings.Contains(parsedEUR.Warnings[0], "Mystery bonus") {
		t.Errorf("warnings = %v, want 1 containing Mystery bonus", parsedEUR.Warnings)
	}
	if xtbTxType(parsedEUR.Rows[0]) != "DEPOSIT" {
		t.Errorf("row0 tx_type = %q", xtbTxType(parsedEUR.Rows[0]))
	}
	if !parsedEUR.Rows[1].IsSkipped || parsedEUR.Rows[1].TxType != nil {
		t.Errorf("row1 skipped = %v tx=%v, want skipped/nil", parsedEUR.Rows[1].IsSkipped, parsedEUR.Rows[1].TxType)
	}

	divRows := [][]any{
		{"Dividend", "UK Stock", "AZN.UK", "STOCK", xtbDate(2026, 4, 1, 9, 0), 12.50, "700000003", "AZN.UK GBP 1.25/ SHR", "My Trades", ""},
	}
	gbpContent := xtbBuildSyntheticWorkbook(t, "77700003", nil, false, false, divRows, true)
	parsedGBP, err := ParseXTBXLSX(gbpContent, "")
	if err != nil {
		t.Fatalf("ParseXTBXLSX GBP: %v", err)
	}
	if parsedGBP.Currency != "GBP" {
		t.Errorf("currency = %q, want GBP", parsedGBP.Currency)
	}
	if parsedGBP.Rows[0].ExchangeMIC != "XLON" || parsedGBP.Rows[0].Ticker != "AZN" {
		t.Errorf("gbp row mic/ticker = %q/%q", parsedGBP.Rows[0].ExchangeMIC, parsedGBP.Rows[0].Ticker)
	}

	// Missing Cash Operations raises.
	f := testxlsx.New()
	buf, _ := f.WriteToBuffer()
	_ = f.Close()
	_, err = ParseXTBXLSX(buf.Bytes(), "")
	if err == nil || !strings.Contains(err.Error(), "Cash Operations") {
		t.Errorf("missing Cash Operations err = %v", err)
	}
	var parseErr *XTBParseError
	if !errors.As(err, &parseErr) {
		t.Errorf("err type = %T, want *XTBParseError", err)
	}
}

func TestXTBExtendedAndCaseInsensitiveCashTypes(t *testing.T) {
	cashRows := [][]any{
		{"transfer", "", "", "", xtbDate(2025, 3, 15, 10, 0), 250.00, "700000001", "Transfer from subaccount", "My Trades", ""},
		{"Subaccount Transfer", "", "", "", xtbDate(2025, 3, 15, 11, 0), -100.00, "700000002", "Internal transfer out", "My Trades", ""},
		{"close trade", "EURUSD", "EURUSD", "CFD", xtbDate(2025, 3, 15, 12, 0), 55.50, "700000003", "Close CFD position", "My Trades", ""},
		{"Cashback", "", "", "", xtbDate(2025, 3, 15, 13, 0), 12.00, "700000004", "Promo cashback", "My Trades", ""},
		{"IKE Deposit", "", "", "", xtbDate(2025, 3, 15, 14, 0), 500.00, "700000005", "IKE funding", "My Trades", ""},
		{"Free-funds interest", "", "", "", xtbDate(2025, 3, 15, 15, 0), 1.25, "700000006", "Monthly interest", "My Trades", ""},
		{"DIVIDENT", "Acme Corp", "ACME.US", "STOCK", xtbDate(2025, 3, 15, 16, 0), -4.50, "700000007", "ACME.US USD 0.10/ SHR", "My Trades", ""},
		{"Swap", "", "", "", xtbDate(2025, 3, 15, 17, 0), -2.10, "700000008", "Overnight swap", "My Trades", ""},
		{"Wpłata", "", "", "", xtbDate(2025, 3, 15, 18, 0), 200.00, "700000009", "Polish deposit", "My Trades", ""},
		{"Przewalutowanie", "", "", "", xtbDate(2025, 3, 15, 19, 0), -150.00, "700000010", "Polish FX out", "My Trades", ""},
		{"Wypłata", "", "", "", xtbDate(2025, 3, 15, 20, 0), -50.00, "700000011", "Polish withdrawal", "My Trades", ""},
		{"Przelew", "", "", "", xtbDate(2025, 3, 15, 21, 0), 10.00, "700000012", "Polish transfer", "My Trades", ""},
		{"Rollover", "", "", "", xtbDate(2025, 3, 15, 22, 0), -0.50, "700000013", "Overnight rollover", "My Trades", ""},
		{"Profit", "", "", "", xtbDate(2025, 3, 15, 23, 0), 3.00, "700000014", "CFD profit", "My Trades", ""},
	}
	pln := "PLN"
	workbook := xtbBuildSyntheticWorkbook(t, "99900001", &pln, true, true, cashRows, false)
	parsed, err := ParseXTBXLSX(workbook, "PLN_99900001.xlsx")
	if err != nil {
		t.Fatalf("ParseXTBXLSX: %v", err)
	}
	if len(parsed.Warnings) != 0 {
		t.Fatalf("warnings = %v, want []", parsed.Warnings)
	}
	for _, r := range parsed.Rows {
		if r.IsSkipped {
			t.Errorf("row %s (%s) unexpectedly skipped: %v", r.OpID, r.RawType, r.Warning)
		}
	}
	byID := xtbRowsByID(parsed.Rows)
	want := map[string]string{
		"700000001": "ADJUSTMENT",
		"700000002": "ADJUSTMENT",
		"700000003": "ADJUSTMENT",
		"700000004": "ADJUSTMENT",
		"700000005": "DEPOSIT",
		"700000006": "INTEREST",
		"700000007": "DIVIDEND_REVERSAL",
		"700000008": "FEE",
		"700000009": "DEPOSIT",
		"700000010": "FX_OUT",
		"700000011": "WITHDRAWAL",
		"700000012": "ADJUSTMENT",
		"700000013": "FEE",
		"700000014": "ADJUSTMENT",
	}
	for id, wantType := range want {
		if got := xtbTxType(byID[id]); got != wantType {
			t.Errorf("%s tx_type = %q, want %q", id, got, wantType)
		}
	}
	if !byID["700000001"].NetAmount.Equal(xtbMustDecimal(t, "250.00")) {
		t.Errorf("700000001 net = %s", byID["700000001"].NetAmount.String())
	}
	if !byID["700000002"].NetAmount.Equal(xtbMustDecimal(t, "-100.00")) {
		t.Errorf("700000002 net = %s", byID["700000002"].NetAmount.String())
	}
}

func TestXTBPreviewCommitAndIdempotentReimport(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	handle := mgr.DB()
	ctx := context.Background()

	rowsWithWarning := [][]any{
		{"Deposit", "", "", "", xtbDate(2026, 1, 5, 10, 0), 2000.0, "910000001", "Initial deposit", "My Trades", ""},
		{"Stock purchase", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 1, 10, 14, 30), -1000.0, "910000002", "OPEN BUY ACME.US 4 @ 250.00", "My Trades", "810000001"},
		{"Stock purchase", "Vanguard S&P 500 ETF", "VOO.US", "ETF", xtbDate(2026, 1, 12, 14, 30), -500.0, "910000003", "OPEN BUY VOO.US 1 @ 500.00", "My Trades", "810000002"},
		{"Unmapped event", "", "", "", xtbDate(2026, 1, 15, 12, 0), 5.0, "910000004", "Ignored row", "My Trades", ""},
	}
	usd := "USD"
	content := xtbBuildSyntheticWorkbook(t, "99900001", &usd, true, true, rowsWithWarning, true)
	filename := "USD_99900001_IKZE_2026-01-01_2026-01-31.xlsx"

	preview1, err := PreviewXTBImport(ctx, handle, content, filename)
	if err != nil {
		t.Fatalf("PreviewXTBImport: %v", err)
	}
	if !preview1.WillCreateAccount || preview1.TaxWrapper != "IKZE" {
		t.Errorf("preview1 willCreate=%v wrapper=%q", preview1.WillCreateAccount, preview1.TaxWrapper)
	}
	if preview1.TotalCount != 4 || preview1.NewCount != 3 || preview1.DuplicateCount != 0 || preview1.SkippedCount != 1 {
		t.Errorf("preview1 counts total=%d new=%d dup=%d skipped=%d, want 4/3/0/1",
			preview1.TotalCount, preview1.NewCount, preview1.DuplicateCount, preview1.SkippedCount)
	}
	for _, r := range preview1.Rows {
		if !r.IsSkipped && r.IsDuplicate {
			t.Errorf("preview1 row %s unexpectedly duplicate", r.OpID)
		}
	}

	result1, err := CommitXTBImport(ctx, handle, content, filename)
	if err != nil {
		t.Fatalf("CommitXTBImport: %v", err)
	}
	if result1.Inserted != 3 || result1.SkippedDuplicates != 0 || result1.SkippedWarnings != 1 ||
		result1.CreatedAccounts != 1 || result1.CreatedInstruments != 2 {
		t.Errorf("result1 = %+v, want inserted=3 dup=0 warn=1 accounts=1 instruments=2", result1)
	}

	var accountCount int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts").Scan(&accountCount); err != nil {
		t.Fatal(err)
	}
	if accountCount != 1 {
		t.Fatalf("accounts = %d, want 1", accountCount)
	}
	var broker, wrapper, currency string
	if err := handle.QueryRowContext(ctx, "SELECT broker, tax_wrapper, currency FROM accounts WHERE id = ?", *result1.AccountID).Scan(&broker, &wrapper, &currency); err != nil {
		t.Fatal(err)
	}
	if broker != "XTB" || wrapper != "IKZE" || currency != "USD" {
		t.Errorf("account = %q/%q/%q, want XTB/IKZE/USD", broker, wrapper, currency)
	}

	instClass := map[string]string{}
	instRows, err := handle.QueryContext(ctx, "SELECT ticker, asset_class FROM instruments")
	if err != nil {
		t.Fatal(err)
	}
	for instRows.Next() {
		var ticker, class string
		if err := instRows.Scan(&ticker, &class); err != nil {
			t.Fatal(err)
		}
		instClass[ticker] = class
	}
	_ = instRows.Close()
	if len(instClass) != 2 || instClass["ACME"] != "EQUITY" || instClass["VOO"] != "ETF" {
		t.Errorf("instruments = %v, want ACME EQUITY + VOO ETF", instClass)
	}

	countTxs := func() int {
		var n int
		if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := countTxs(); got != 3 {
		t.Fatalf("transactions = %d, want 3", got)
	}
	var badSource int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE source != 'XTB'").Scan(&badSource); err != nil {
		t.Fatal(err)
	}
	if badSource != 0 {
		t.Errorf("non-XTB source rows = %d", badSource)
	}

	preview2, err := PreviewXTBImport(ctx, handle, content, filename)
	if err != nil {
		t.Fatalf("PreviewXTBImport 2: %v", err)
	}
	if preview2.WillCreateAccount || preview2.NewCount != 0 || preview2.DuplicateCount != 3 || preview2.SkippedCount != 1 {
		t.Errorf("preview2 willCreate=%v new=%d dup=%d skipped=%d, want false/0/3/1",
			preview2.WillCreateAccount, preview2.NewCount, preview2.DuplicateCount, preview2.SkippedCount)
	}

	result2, err := CommitXTBImport(ctx, handle, content, filename)
	if err != nil {
		t.Fatalf("CommitXTBImport 2: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 3 || result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 {
		t.Errorf("result2 = %+v, want inserted=0 dup=3 created=0/0", result2)
	}
	if got := countTxs(); got != 3 {
		t.Fatalf("transactions after reimport = %d, want 3", got)
	}

	overlappingRows := [][]any{
		{"Dividend", "Acme Corp", "ACME.US", "STOCK", xtbDate(2026, 2, 1, 9, 0), 12.0, "910000005", "ACME.US USD 3.00/ SHR", "My Trades", ""},
		rowsWithWarning[0], rowsWithWarning[1], rowsWithWarning[2],
	}
	overlapping := xtbBuildSyntheticWorkbook(t, "99900001", &usd, true, true, overlappingRows, true)
	result3, err := CommitXTBImport(ctx, handle, overlapping, "USD_99900001_IKZE_2026-01-01_2026-02-28.xlsx")
	if err != nil {
		t.Fatalf("CommitXTBImport 3: %v", err)
	}
	if result3.Inserted != 1 || result3.SkippedDuplicates != 3 || result3.CreatedAccounts != 0 || result3.CreatedInstruments != 0 {
		t.Errorf("result3 = %+v, want inserted=1 dup=3 created=0/0", result3)
	}
	if got := countTxs(); got != 4 {
		t.Fatalf("transactions after overlap = %d, want 4", got)
	}
}

func TestXTBReimportIntoPythonPopulatedDBInsertsZero(t *testing.T) {
	// Simulate a Python-populated DB: copy the golden fixture.db and insert
	// the golden XTB rows (external_id + import_hash exported by the Python
	// prototype in testdata/golden/xtb.json) under a matching XTB account.
	srcPath := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	data, err := os.ReadFile(srcPath)
	if err != nil {
		t.Skipf("golden fixture.db not available: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), "fixture-copy.db")
	if err := os.WriteFile(dbPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	handle, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	ctx := context.Background()

	goldenData, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "xtb.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		AccountNumber string `json:"account_number"`
		Currency      string `json:"currency"`
		Rows          []struct {
			ExternalID string `json:"external_id"`
			ImportHash string `json:"import_hash"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(goldenData, &golden); err != nil {
		t.Fatal(err)
	}
	res, err := handle.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, 'XTB', 'BROKERAGE', 'STANDARD', ?, ?)`,
		"XTB "+golden.AccountNumber, golden.Currency,
		"Auto-created from XTB import (account_number="+golden.AccountNumber+")")
	if err != nil {
		t.Fatalf("insert python account: %v", err)
	}
	accountID, _ := res.LastInsertId()
	for _, r := range golden.Rows {
		if _, err := handle.ExecContext(ctx, `
			INSERT INTO transactions (
				account_id, tx_type, trade_date, quantity_e8, unit_price_micros,
				gross_amount_minor, fee_minor, tax_minor, net_amount_minor,
				currency, source, external_id, import_hash, notes
			) VALUES (?, 'ADJUSTMENT', '2025-01-01', 0, 0, 0, 0, 0, 0, ?, 'XTB', ?, ?, '')`,
			accountID, golden.Currency, r.ExternalID, r.ImportHash); err != nil {
			t.Fatalf("insert python tx: %v", err)
		}
	}

	content := xtbGoldenWorkbook(t)
	preview, err := PreviewXTBImport(ctx, handle, content, "USD_99900001_2025-01-01_2025-12-31.xlsx")
	if err != nil {
		t.Fatalf("PreviewXTBImport: %v", err)
	}
	if preview.NewCount != 0 || preview.DuplicateCount != len(golden.Rows) {
		t.Errorf("preview new=%d dup=%d, want 0/%d", preview.NewCount, preview.DuplicateCount, len(golden.Rows))
	}

	result, err := CommitXTBImport(ctx, handle, content, "USD_99900001_2025-01-01_2025-12-31.xlsx")
	if err != nil {
		t.Fatalf("CommitXTBImport: %v", err)
	}
	if result.Inserted != 0 {
		t.Errorf("inserted = %d, want 0 duplicate rows into Python-populated DB", result.Inserted)
	}
	if result.SkippedDuplicates != len(golden.Rows) {
		t.Errorf("skipped_duplicates = %d, want %d", result.SkippedDuplicates, len(golden.Rows))
	}
	var n int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE account_id = ?", accountID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(golden.Rows) {
		t.Errorf("transactions for account = %d, want %d (no duplicates inserted)", n, len(golden.Rows))
	}
}

func TestXTBHashMatchesPythonFormula(t *testing.T) {
	// sha256("xtb|99900001|900000001|BUY|2025-02-10|ACME.US|500000000|200000000|-100000|USD")
	got := xtbBuildImportHash("99900001", "900000001", "BUY", "2025-02-10", "ACME.US",
		xtbMustDecimal(t, "5.00000000"), xtbMustDecimal(t, "200.000000"),
		xtbMustDecimal(t, "-1000.00"), "USD")
	want := "4a7e53bfcc71488ccd2df945c6008888098d3213983b64a5c7361494197801c7"
	if got != want {
		t.Errorf("hash = %s, want %s (golden)", got, want)
	}
	// Scaled-int sanity via money package.
	if money.DecimalToScaledInt(xtbMustDecimal(t, "5.00000000"), money.ScaleE8) != 500000000 {
		t.Errorf("qty_e8 mismatch")
	}
}

func TestXTBParserGuards(t *testing.T) {
	if _, err := ParseXTBXLSX(nil, ""); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty err = %v", err)
	}
	if _, err := ParseXTBXLSX([]byte("not-a-zip-workbook"), ""); err == nil ||
		!strings.Contains(err.Error(), "valid Excel .xlsx workbook") {
		t.Errorf("corrupt err = %v", err)
	}
	oversized := make([]byte, MaxXTBUploadBytes+1)
	if _, err := ParseXTBXLSX(oversized, ""); err == nil || !strings.Contains(err.Error(), "maximum size") {
		t.Errorf("oversized err = %v", err)
	}

	// Zip-bomb: small compressed size, huge uncompressed size.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for i := int64(0); i <= MaxXTBUncompressedBytes/(1<<20); i++ {
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() >= int(MaxXTBUploadBytes) {
		t.Fatalf("bomb fixture too large: %d bytes", buf.Len())
	}
	if _, err := ParseXTBXLSX(buf.Bytes(), ""); err == nil || !strings.Contains(err.Error(), "decompressed size exceeds") {
		t.Errorf("zip-bomb err = %v", err)
	}
}

func TestXTBHelpers(t *testing.T) {
	// Suffix map spot checks across the full table.
	cases := map[string][3]string{
		"ACME.US":   {"ACME", "XNAS", "USD"},
		"KETY.PL":   {"KETY", "XWAR", "PLN"},
		"BMW.DE":    {"BMW", "XETR", "EUR"},
		"AZN.UK":    {"AZN", "XLON", "GBP"},
		"LVMH.FR":   {"LVMH", "XPAR", "EUR"},
		"ASML.NL":   {"ASML", "XAMS", "EUR"},
		"NOVN.CH":   {"NOVN", "XSWX", "CHF"},
		"ENI.IT":    {"ENI", "XMIL", "EUR"},
		"SAN.ES":    {"SAN", "XMAD", "EUR"},
		"CEZ.CZ":    {"CEZ", "XPRA", "CZK"},
		"ERICB.SE":  {"ERICB", "XSTO", "SEK"},
		"EQNR.NO":   {"EQNR", "XOSL", "NOK"},
		"MAERSK.DK": {"MAERSK", "XCSE", "DKK"},
		"BCP.PT":    {"BCP", "XLIS", "EUR"},
		"ABI.BE":    {"ABI", "XBRU", "EUR"},
		"NOKIA.FI":  {"NOKIA", "XHEL", "EUR"},
	}
	for raw, want := range cases {
		ticker, mic, _, ccy := xtbResolveTicker(raw)
		if ticker != want[0] || mic != want[1] || ccy == nil || *ccy != want[2] {
			t.Errorf("resolve %q = %q/%q/%v, want %v", raw, ticker, mic, ccy, want)
		}
	}
	if ticker, mic, yf, ccy := xtbResolveTicker("EURUSD"); ticker != "EURUSD" || mic != "XXXX" || yf != nil || ccy != nil {
		t.Errorf("resolve EURUSD = %q/%q/%v/%v", ticker, mic, yf, ccy)
	}
	if ticker, mic, _, _ := xtbResolveTicker(""); ticker != "" || mic != "" {
		t.Errorf("resolve empty = %q/%q", ticker, mic)
	}

	if got := xtbDetectTaxWrapper("PLN_99900001.xlsx", "99900001", ""); got != "STANDARD" {
		t.Errorf("wrapper STANDARD got %q", got)
	}
	if got := xtbDetectTaxWrapper("USD_99900001_IKZE_2026.xlsx"); got != "IKZE" {
		t.Errorf("wrapper IKZE got %q", got)
	}
	if got := xtbDetectTaxWrapper("x", "y", "My IKE account"); got != "IKE" {
		t.Errorf("wrapper IKE got %q", got)
	}
	if got := xtbDetectTaxWrapper("SIKE1.xlsx"); got != "STANDARD" {
		t.Errorf("wrapper boundary got %q, want STANDARD", got)
	}

	if got := xtbNormalizeID("800000003.0"); got != "800000003" {
		t.Errorf("normalize float id = %q", got)
	}
	if got := xtbNormalizeID("00123"); got != "00123" {
		t.Errorf("normalize text id = %q, want 00123 preserved", got)
	}
	if got := xtbNormalizeID("900000001"); got != "900000001" {
		t.Errorf("normalize id = %q", got)
	}
}

func xtbPythonDecimalString(d decimal.Decimal) string {
	places := max(int32(-d.Exponent()), 0)
	return d.StringFixed(places)
}

func xtbMarshalRowsGoldenJSON(rows []*XTBParsedRow) ([]byte, error) {
	type rowJSON struct {
		RowNumber          int     `json:"row_number"`
		OpID               string  `json:"op_id"`
		RawType            string  `json:"raw_type"`
		TxType             *string `json:"tx_type"`
		TradeDate          string  `json:"trade_date"`
		TimestampUTC       string  `json:"timestamp_utc"`
		InstrumentName     string  `json:"instrument_name"`
		RawTicker          string  `json:"raw_ticker"`
		Ticker             string  `json:"ticker"`
		ExchangeMIC        string  `json:"exchange_mic"`
		YfinanceSymbol     *string `json:"yfinance_symbol"`
		InstrumentCurrency *string `json:"instrument_currency"`
		Category           string  `json:"category"`
		Quantity           string  `json:"quantity"`
		Price              string  `json:"price"`
		GrossAmount        string  `json:"gross_amount"`
		Fee                string  `json:"fee"`
		Tax                string  `json:"tax"`
		NetAmount          string  `json:"net_amount"`
		Currency           string  `json:"currency"`
		Comment            string  `json:"comment"`
		PositionID         string  `json:"position_id"`
		ExternalID         string  `json:"external_id"`
		ImportHash         string  `json:"import_hash"`
		Notes              string  `json:"notes"`
		IsDuplicate        bool    `json:"is_duplicate"`
		IsSkipped          bool    `json:"is_skipped"`
		Warning            *string `json:"warning"`
	}
	out := make([]rowJSON, len(rows))
	for i, r := range rows {
		out[i] = rowJSON{
			RowNumber: r.RowNumber, OpID: r.OpID, RawType: r.RawType, TxType: r.TxType,
			TradeDate: r.TradeDate, TimestampUTC: r.TimestampUTC, InstrumentName: r.InstrumentName,
			RawTicker: r.RawTicker, Ticker: r.Ticker, ExchangeMIC: r.ExchangeMIC,
			YfinanceSymbol: r.YfinanceSymbol, InstrumentCurrency: r.InstrumentCurrency, Category: r.Category,
			Quantity: xtbPythonDecimalString(r.Quantity), Price: xtbPythonDecimalString(r.Price),
			GrossAmount: xtbPythonDecimalString(r.GrossAmount), Fee: xtbPythonDecimalString(r.Fee),
			Tax: xtbPythonDecimalString(r.Tax), NetAmount: xtbPythonDecimalString(r.NetAmount),
			Currency: r.Currency, Comment: r.Comment, PositionID: r.PositionID,
			ExternalID: r.ExternalID, ImportHash: r.ImportHash, Notes: r.Notes,
			IsDuplicate: r.IsDuplicate, IsSkipped: r.IsSkipped, Warning: r.Warning,
		}
	}
	return json.Marshal(out)
}
