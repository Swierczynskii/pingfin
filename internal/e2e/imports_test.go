package e2e

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"pingfin/internal/imports/testxlsx"
)

func bossaSampleCSV() []byte {
	lines := []string{
		"Data;Rachunek;Waluta;Tytuł operacji;Wartość",
		"02.01.2025;IKE 111111;PLN;Przelew do DM BOŚ;5000,00",
		"05.01.2025;IKE 111111;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 10.000000 x 120.000000 PLN nr 100000000001;-1205,00",
	}
	out := append([]byte{}, 0xEF, 0xBB, 0xBF)
	return append(out, []byte(strings.Join(lines, "\n"))...)
}

func xtbSampleWorkbook(t *testing.T) []byte {
	t.Helper()
	f := testxlsx.New()
	defer func() { _ = f.Close() }()
	if err := f.SetSheetName("Sheet1", "Cash Operations"); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	setRow := func(rowNum int, values []any) {
		for i, v := range values {
			if v == nil {
				continue
			}
			if err := f.SetCellValue("Cash Operations", testxlsx.ColumnLetter(i+1)+strconv.Itoa(rowNum), v); err != nil {
				t.Fatalf("SetCellValue: %v", err)
			}
		}
	}
	at := func(y int, m time.Month, d, hh, mm int) time.Time {
		return time.Date(y, m, d, hh, mm, 0, 0, time.UTC)
	}
	setRow(1, []any{"Account number", "99900001"})
	setRow(2, []any{"Open Positions"})
	setRow(6, []any{"Type", "Instrument", "Ticker", "Category", "Time", "Amount", "ID", "Comment", "Product", "Position ID"})
	setRow(7, []any{"stock purchase", "Acme Corp", "ACME.US", "STOCK", at(2025, 2, 10, 10, 0), -1000.00, "900000001", "OPEN BUY 5 @ 200.00", "My Trades", "800000001"})
	setRow(8, []any{"Transfer", "", "", "", at(2025, 1, 5, 10, 0), 5000.00, "900000004", "", "", ""})
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatalf("WriteToBuffer: %v", err)
	}
	return buf.Bytes()
}

func (e *env) importCount(source string) int64 {
	e.t.Helper()
	return e.scalar("SELECT COUNT(*) FROM transactions WHERE source = ?", source)
}

func TestUnifiedImportXTBReadsWorkbook(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	workbook := xtbSampleWorkbook(t)

	preview := e.mustPostMultipart("/import/preview", "files", "PLN_99900001_2025.xlsx", workbook, nil)
	e.assertContains(preview, "ACME")
	payload := e2eExtractFilesPayload(t, preview.text())

	beforeRows := e.importCount("XTB")
	committed := e.mustStatus(e.postForm("/import/commit", url.Values{"files_payload": {payload}}), 200)
	e.assertContains(committed, "Imported 2 transaction(s)")
	if n, want := e.importCount("XTB"), beforeRows+2; n != want {
		t.Fatalf("XTB transactions after commit = %d, want %d", n, want)
	}

	recommitted := e.mustStatus(e.postForm("/import/commit", url.Values{"files_payload": {payload}}), 200)
	e.assertContains(recommitted, "No new transactions imported")
	e.assertContains(recommitted, "Skipped 2 duplicate(s)")
	if n, want := e.importCount("XTB"), beforeRows+2; n != want {
		t.Errorf("XTB transactions after re-import = %d, want %d", n, want)
	}
}

func TestUnifiedImportRejectsEmptyAndBadUpload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	empty := e.postMultipart("/import/preview", "files", "empty.csv", []byte("   \n"), nil)
	e.mustStatus(empty, 422)
	e.assertContains(empty, "empty.csv")

	bad := e.postMultipart("/import/preview", "files", "bad.xlsx", []byte("not a workbook"), nil)
	e.mustStatus(bad, 422)
	e.assertContains(bad, "valid Excel")
}
