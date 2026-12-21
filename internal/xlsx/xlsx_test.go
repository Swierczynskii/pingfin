package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"strconv"
	"testing"
	"time"
)

func zipBytes(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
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

func serial1900(t time.Time) string {
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	return strconv.FormatFloat(t.Sub(epoch).Hours()/24, 'f', -1, 64)
}

const testRels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>` +
	`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
	`</Relationships>`

func testWorkbookXML(date1904 bool) string {
	pr := ""
	if date1904 {
		pr = `<workbookPr date1904="1"/>`
	}
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		pr +
		`<sheets><sheet name="Cash Operations" sheetId="1" r:id="rId1"/></sheets></workbook>`
}

func TestOpenAndLoadSheet(t *testing.T) {
	serial := serial1900(time.Date(2025, 2, 10, 14, 30, 0, 0, time.UTC))
	sheetXML := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		`<row r="1"><c r="B1" t="s"><v>0</v></c>` +
		`<c r="D1" s="1"><v>` + serial + `</v></c>` +
		`<c r="E1" s="2"><v>` + serial + `</v></c>` +
		`<c r="F1" s="3"><v>1150</v></c></row>` +
		`<row r="3"><c r="A3" t="inlineStr"><is><r><t>Hel</t></r><r><t>lo</t></r><rPh><t>IGNORED</t></rPh></is></c>` +
		`<c r="B3" t="b"><v>1</v></c>` +
		`<c r="C3" t="str"><f>CONCAT("x")</f><v>formula-result</v></c>` +
		`<c r="D3" t="s"><v>1</v></c></row>` +
		`<row><c><v>42</v></c><c t="s"><v>1</v></c></row>` +
		`</sheetData></worksheet>`

	content := zipBytes(t, map[string]string{
		"xl/workbook.xml":            testWorkbookXML(false),
		"xl/_rels/workbook.xml.rels": testRels,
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
			`<xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/><xf numFmtId="165"/>` +
			`</cellXfs></styleSheet>`,
	})

	wb, err := Open(content, 1024*1024)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	sheet, err := wb.LoadSheet("Cash Operations")
	if err != nil {
		t.Fatalf("LoadSheet: %v", err)
	}
	if got := sheet.FormattedCell(1, 2); got != "Account number" {
		t.Errorf("B1 = %q", got)
	}
	if got := sheet.FormattedCell(1, 4); got != "2025-02-10 14:30:00" {
		t.Errorf("D1 = %q", got)
	}
	if got := sheet.FormattedCell(3, 1); got != "Hello" {
		t.Errorf("A3 = %q", got)
	}
	if got := sheet.FormattedCell(4, 1); got != "42" {
		t.Errorf("A4 = %q", got)
	}
}

func TestOpenRejectsInvalidAndOversized(t *testing.T) {
	bad := zipBytes(t, map[string]string{"foo.txt": "hello"})
	if _, err := Open(bad, 1024); !errors.Is(err, ErrInvalidWorkbook) {
		t.Fatalf("expected ErrInvalidWorkbook, got %v", err)
	}
	oversized := zipBytes(t, map[string]string{"xl/workbook.xml": testWorkbookXML(false)})
	if _, err := Open(oversized, 10); !errors.Is(err, ErrPartTooLarge) {
		t.Fatalf("expected ErrPartTooLarge, got %v", err)
	}
}
