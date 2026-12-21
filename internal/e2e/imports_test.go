package e2e

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"pingfin/internal/imports/testxlsx"
)

// bossaSampleCSV mirrors a real DM BOŚ export shape: a currency transfer
// plus one buy settlement.
func bossaSampleCSV() []byte {
	lines := []string{
		"Data;Rachunek;Waluta;Tytuł operacji;Wartość",
		"02.01.2025;IKE 111111;PLN;Przelew do DM BOŚ;5000,00",
		"05.01.2025;IKE 111111;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 10.000000 x 120.000000 PLN nr 100000000001;-1205,00",
	}
	out := append([]byte{}, 0xEF, 0xBB, 0xBF)
	return append(out, []byte(strings.Join(lines, "\n"))...)
}

// xtbSampleWorkbook builds a minimal XTB cash-operations export.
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

// TestBossaImportRoundTrip covers upload -> preview -> commit -> idempotent
// re-import for the BOSSA CSV flow, including the dashboard reflection.
func TestBossaImportRoundTrip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	csv := bossaSampleCSV()

	e.assertContains(e.mustGet("/import/bossa"), "BOSSA")

	preview := e.mustPostMultipart("/import/bossa/preview", "file", "bossa.csv", csv, nil)
	e.assertContains(preview, "KETY")
	e.assertContains(preview, "Preview")

	// Imported rows are dated 2025-01, so compare totals at that date.
	const afterImport = "2025-01-31"
	before := e.history("PLN", afterImport).lastPoint(t)
	beforeRows := e.importCount("BOSSA")

	committed := e.mustPostMultipart("/import/bossa/commit", "file", "bossa.csv", csv, nil)
	e.assertContains(committed, "Imported 2 BOSSA transaction(s)")
	if n, want := e.importCount("BOSSA"), beforeRows+2; n != want {
		t.Fatalf("BOSSA transactions after commit = %d, want %d", n, want)
	}
	// The imported account is new, so net worth must move.
	after := e.history("PLN", afterImport).lastPoint(t)
	if after.Total == before.Total {
		t.Errorf("dashboard total unchanged after BOSSA import (%v)", after.Total)
	}

	// Re-importing the same file must be a no-op.
	reimported := e.mustPostMultipart("/import/bossa/commit", "file", "bossa.csv", csv, nil)
	e.assertContains(reimported, "No new BOSSA transactions imported")
	e.assertContains(reimported, "Skipped 2 duplicate(s)")
	if n, want := e.importCount("BOSSA"), beforeRows+2; n != want {
		t.Errorf("BOSSA transactions after re-import = %d, want %d", n, want)
	}
}

// TestXTBImportRoundTrip covers upload -> preview -> commit -> idempotent
// re-import for the XTB XLSX flow.
func TestXTBImportRoundTrip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	workbook := xtbSampleWorkbook(t)

	e.assertContains(e.mustGet("/import/xtb"), "XTB")

	preview := e.mustPostMultipart("/import/xtb/preview", "file", "PLN_99900001_2025.xlsx", workbook, nil)
	e.assertContains(preview, "ACME")
	e.assertContains(preview, "99900001")

	beforeRows := e.importCount("XTB")
	committed := e.mustPostMultipart("/import/xtb/commit", "file", "PLN_99900001_2025.xlsx", workbook, nil)
	e.assertContains(committed, "XTB import committed")
	if n, want := e.importCount("XTB"), beforeRows+2; n != want {
		t.Fatalf("XTB transactions after commit = %d, want %d", n, want)
	}

	reimported := e.mustPostMultipart("/import/xtb/commit", "file", "PLN_99900001_2025.xlsx", workbook, nil)
	e.assertContains(reimported, "No new transactions to import")
	e.assertContains(reimported, "skipped 2 duplicate(s)")
	if n, want := e.importCount("XTB"), beforeRows+2; n != want {
		t.Errorf("XTB transactions after re-import = %d, want %d", n, want)
	}
}

// TestImportRejectsEmptyUpload checks the friendly error path.
func TestImportRejectsEmptyUpload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	empty := e.postMultipart("/import/bossa/preview", "file", "empty.csv", []byte("   \n"), nil)
	e.mustStatus(empty, 400)
	e.assertContains(empty, "Please select a non-empty BOSSA CSV file")

	bad := e.postMultipart("/import/xtb/preview", "file", "bad.xlsx", []byte("not a workbook"), nil)
	e.mustStatus(bad, 422)
	e.assertContains(bad, "Could not parse XTB file")
}
