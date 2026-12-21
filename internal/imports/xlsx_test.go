package imports

import (
	"archive/zip"
	"bytes"
	"strconv"
	"testing"
	"time"
)

// xlsxZipBytes builds a zip archive from path->content entries.
func xlsxZipBytes(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// Deterministic-ish order not required; map iteration is fine.
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func xlsxSerial1900(t time.Time) string {
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	return strconv.FormatFloat(t.Sub(epoch).Hours()/24, 'f', -1, 64)
}

const xlsxTestRels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>` +
	`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
	`</Relationships>`

func xlsxTestWorkbookXML(date1904 bool) string {
	pr := ""
	if date1904 {
		pr = `<workbookPr date1904="1"/>`
	}
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		pr +
		`<sheets><sheet name="Cash Operations" sheetId="1" r:id="rId1"/></sheets></workbook>`
}

func xlsxLoad(t *testing.T, content []byte, sheet string) *xtbSheet {
	t.Helper()
	wb, err := xlsxOpen(content)
	if err != nil {
		t.Fatalf("xlsxOpen: %v", err)
	}
	s, err := wb.loadSheet(sheet)
	if err != nil {
		t.Fatalf("loadSheet: %v", err)
	}
	return s
}

func TestXLSXReaderSharedInlineSparseAndDates(t *testing.T) {
	serial := xlsxSerial1900(time.Date(2025, 2, 10, 14, 30, 0, 0, time.UTC))
	sheetXML := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		// Row 1: rich shared string at B1, builtin-date (xf1) serial at D1,
		// custom-date-only (xf2) serial at E1, currency (xf3) at F1.
		`<row r="1"><c r="B1" t="s"><v>0</v></c>` +
		`<c r="D1" s="1"><v>` + serial + `</v></c>` +
		`<c r="E1" s="2"><v>` + serial + `</v></c>` +
		`<c r="F1" s="3"><v>1150</v></c></row>` +
		// Row 3 (row 2 missing): inlineStr rich runs at A3, bool at B3,
		// formula-string at C3, plain shared string at D3.
		`<row r="3"><c r="A3" t="inlineStr"><is><r><t>Hel</t></r><r><t>lo</t></r><rPh><t>IGNORED</t></rPh></is></c>` +
		`<c r="B3" t="b"><v>1</v></c>` +
		`<c r="C3" t="str"><f>CONCAT("x")</f><v>formula-result</v></c>` +
		`<c r="D3" t="s"><v>1</v></c></row>` +
		// Row 4: no r attributes at all (sequential position inference).
		`<row><c><v>42</v></c><c t="s"><v>1</v></c></row>` +
		`</sheetData></worksheet>`

	content := xlsxZipBytes(t, map[string]string{
		"xl/workbook.xml":            xlsxTestWorkbookXML(false),
		"xl/_rels/workbook.xml.rels": xlsxTestRels,
		"xl/worksheets/sheet1.xml":   sheetXML,
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?>` +
			`<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<si><r><t>Acc</t></r><r><t>ount number</t></r><rPh sb="0" eb="1"><t>PHONETIC</t></rPh></si>` +
			`<si><t>plain</t></si></sst>`,
		"xl/styles.xml": `<?xml version="1.0" encoding="UTF-8"?>` +
			`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<numFmts count="2">` +
			`<numFmt numFmtId="164" formatCode="dd.mm.yyyy"/>` +
			`<numFmt numFmtId="165" formatCode="&quot;$&quot;#,##0.00"/>` +
			`</numFmts>` +
			`<cellXfs count="4">` +
			`<xf numFmtId="0"/>` +
			`<xf numFmtId="14"/>` +
			`<xf numFmtId="164"/>` +
			`<xf numFmtId="165"/>` +
			`</cellXfs></styleSheet>`,
	})

	sheet := xlsxLoad(t, content, "Cash Operations")
	if got := sheet.formattedCell(1, 2); got != "Account number" {
		t.Errorf("B1 shared rich = %q, want %q", got, "Account number")
	}
	if got := sheet.rawCell(1, 2); got != "Account number" {
		t.Errorf("B1 raw = %q, want resolved string", got)
	}
	// Date-formatted cells render ISO incl. time-of-day; raw keeps serial.
	for _, col := range []int{4, 5} {
		if got := sheet.formattedCell(1, col); got != "2025-02-10 14:30:00" {
			t.Errorf("date col %d formatted = %q, want 2025-02-10 14:30:00", col, got)
		}
		if got := sheet.rawCell(1, col); got != serial {
			t.Errorf("date col %d raw = %q, want serial %s", col, got, serial)
		}
	}
	// The formatted/raw pair must round-trip through the XTB time parser.
	if date, ts, ok := xtbParseTimeValue(sheet.formattedCell(1, 5), sheet.rawCell(1, 5)); !ok || date != "2025-02-10" || ts != "2025-02-10T14:30:00Z" {
		t.Errorf("date-only fmt parse = %q/%q/%v", date, ts, ok)
	}
	if got := sheet.formattedCell(1, 6); got != "1150" {
		t.Errorf("currency numeric formatted = %q, want raw 1150", got)
	}
	// Missing row 2 pads empty; row refs stay aligned.
	if sheet.maxRow() < 4 {
		t.Fatalf("maxRow = %d, want >=4", sheet.maxRow())
	}
	if got := sheet.formattedCell(2, 1); got != "" {
		t.Errorf("missing row2 = %q, want empty", got)
	}
	if got := sheet.formattedCell(3, 1); got != "Hello" {
		t.Errorf("A3 inline rich = %q, want Hello (rPh excluded)", got)
	}
	if got := sheet.formattedCell(3, 2); got != "TRUE" {
		t.Errorf("B3 bool formatted = %q, want TRUE", got)
	}
	if got := sheet.rawCell(3, 2); got != "1" {
		t.Errorf("B3 bool raw = %q, want 1", got)
	}
	if got := sheet.formattedCell(3, 3); got != "formula-result" {
		t.Errorf("C3 formula string = %q", got)
	}
	if got := sheet.formattedCell(3, 4); got != "plain" {
		t.Errorf("D3 shared = %q, want plain", got)
	}
	if got := sheet.formattedCell(4, 1); got != "42" {
		t.Errorf("A4 sequential numeric = %q, want 42", got)
	}
	if got := sheet.formattedCell(4, 2); got != "plain" {
		t.Errorf("B4 sequential shared = %q, want plain", got)
	}
}

func TestXLSXReaderDate1904(t *testing.T) {
	when := time.Date(2025, 2, 10, 14, 30, 0, 0, time.UTC)
	epoch := time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	serial := strconv.FormatFloat(when.Sub(epoch).Hours()/24, 'f', -1, 64)
	sheetXML := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		`<row r="1"><c r="A1" s="1"><v>` + serial + `</v></c></row>` +
		`</sheetData></worksheet>`
	content := xlsxZipBytes(t, map[string]string{
		"xl/workbook.xml":            xlsxTestWorkbookXML(true),
		"xl/_rels/workbook.xml.rels": xlsxTestRels,
		"xl/worksheets/sheet1.xml":   sheetXML,
		"xl/styles.xml": `<?xml version="1.0" encoding="UTF-8"?>` +
			`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="22"/></cellXfs></styleSheet>`,
	})
	sheet := xlsxLoad(t, content, "Cash Operations")
	if got := sheet.formattedCell(1, 1); got != "2025-02-10 14:30:00" {
		t.Errorf("1904 formatted = %q, want 2025-02-10 14:30:00", got)
	}
}

func TestXLSXReaderRejectsNonWorkbook(t *testing.T) {
	content := xlsxZipBytes(t, map[string]string{"foo.txt": "hello"})
	if _, err := ParseXTBXLSX(content, ""); err == nil {
		t.Fatal("expected error for zip without workbook.xml")
	}
}
