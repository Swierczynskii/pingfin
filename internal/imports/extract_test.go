package imports

import (
	"strings"
	"testing"
	"time"

	"pingfin/internal/imports/testxlsx"
)

func encodeTableText(text string, table *[128]rune) []byte {
	lookup := map[rune]byte{}
	for i, r := range table {
		lookup[r] = byte(i + 0x80)
	}
	var out []byte
	for _, r := range text {
		if r < 0x80 {
			out = append(out, byte(r))
			continue
		}
		out = append(out, lookup[r])
	}
	return out
}

func TestDecodeTextBytesEncodings(t *testing.T) {
	text, enc, err := DecodeTextBytes([]byte("Kurs;Wartość\r\n10,5;20,0\r"))
	if err != nil {
		t.Fatalf("decode utf8: %v", err)
	}
	if enc != EncodingUTF8 {
		t.Errorf("encoding = %q, want utf-8", enc)
	}
	if strings.Contains(text, "\r") || !strings.Contains(text, "\n") {
		t.Errorf("line endings not normalized: %q", text)
	}

	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte("Data;Wartość\n")...)
	text, enc, err = DecodeTextBytes(bom)
	if err != nil {
		t.Fatalf("decode bom: %v", err)
	}
	if enc != EncodingUTF8BOM || text != "Data;Wartość\n" {
		t.Errorf("bom decoded enc=%q text=%q", enc, text)
	}

	polish := "ąćęłńóśźżĄĆĘŁŃÓŚŹŻ"
	winBytes := encodeTableText("Walor;Kurs\n"+polish+";1,0\n", &windows1250Table)
	text, enc, err = DecodeTextBytes(winBytes)
	if err != nil {
		t.Fatalf("decode cp1250: %v", err)
	}
	if enc != EncodingWindows1250 {
		t.Errorf("cp1250 encoding = %q", enc)
	}
	if !strings.Contains(text, polish) {
		t.Errorf("cp1250 decoded text = %q, want %q", text, polish)
	}

	isoText := "ĄŚŹąśź"
	isoBytes := encodeTableText("Walor\n"+isoText+"\n", &iso88592Table)
	text, enc, err = DecodeTextBytes(isoBytes)
	if err != nil {
		t.Fatalf("decode iso: %v", err)
	}
	if enc != EncodingISO8859_2 {
		t.Errorf("iso encoding = %q", enc)
	}
	if !strings.Contains(text, isoText) {
		t.Errorf("iso decoded text = %q, want %q", text, isoText)
	}

	if _, _, err := DecodeTextBytes(nil); err == nil {
		t.Error("empty input should fail")
	}
	if _, _, err := DecodeTextBytes([]byte("   \n\t")); err == nil {
		t.Error("whitespace input should fail")
	}
}

func TestExtractCSVEncodingsAndDelimiters(t *testing.T) {
	csvSemi := "Data;Walor;Wartość\n2026-01-02;CDR;\"1,234.56\"\n\n"
	file, err := ExtractCSV("trades.csv", []byte(csvSemi))
	if err != nil {
		t.Fatalf("ExtractCSV semi: %v", err)
	}
	if file.Format != FileFormatCSV || len(file.Tables) != 1 {
		t.Fatalf("file = %+v", file)
	}
	tbl := file.Tables[0]
	if tbl.Delimiter != ';' || tbl.Encoding != EncodingUTF8 {
		t.Errorf("delimiter/encoding = %q/%q", tbl.Delimiter, tbl.Encoding)
	}
	if len(tbl.Rows) != 2 {
		t.Fatalf("rows = %v", tbl.Rows)
	}
	if tbl.Rows[1][2] != "1,234.56" {
		t.Errorf("quoted comma cell = %q", tbl.Rows[1][2])
	}

	csvComma := "Date,Ticker,Name\n2026-01-02,CDR,CD Projekt\n"
	if got := DetectCSVDelimiter(csvComma); got != ',' {
		t.Errorf("comma delimiter = %q", got)
	}
	csvTab := "Date\tTicker\tName\n2026-01-02\tCDR\tCD Projekt\n"
	if got := DetectCSVDelimiter(csvTab); got != '\t' {
		t.Errorf("tab delimiter = %q", got)
	}
	if got := DetectCSVDelimiter("single\ncolumn\n"); got != ';' {
		t.Errorf("fallback delimiter = %q, want ;", got)
	}

	polish := "Walor;Nazwa\nX;Żółć Łódź Śląsk\n"
	encoded := encodeTableText(polish, &windows1250Table)
	file, err = ExtractCSV("cp1250.csv", encoded)
	if err != nil {
		t.Fatalf("ExtractCSV cp1250: %v", err)
	}
	if file.Tables[0].Encoding != EncodingWindows1250 {
		t.Errorf("cp1250 encoding = %q", file.Tables[0].Encoding)
	}
	if file.Tables[0].Rows[1][1] != "Żółć Łódź Śląsk" {
		t.Errorf("cp1250 row = %v", file.Tables[0].Rows[1])
	}

	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte("Data;Wartość\n2026-01-02;10,00\n")...)
	file, err = ExtractCSV("bom.csv", bom)
	if err != nil {
		t.Fatalf("ExtractCSV bom: %v", err)
	}
	if file.Tables[0].Encoding != EncodingUTF8BOM || file.Tables[0].Rows[0][0] != "Data" {
		t.Errorf("bom extract = %+v", file.Tables[0])
	}
}

func TestExtractXLSXMultiSheetAndBlankRows(t *testing.T) {
	wb := testxlsx.New()
	defer func() { _ = wb.Close() }()
	if err := wb.SetSheetName("Sheet1", "Cash Operations"); err != nil {
		t.Fatal(err)
	}
	_ = wb.SetCellValue("Cash Operations", "A1", "Type")
	_ = wb.SetCellValue("Cash Operations", "B1", "Time")
	_ = wb.SetCellValue("Cash Operations", "A3", "Deposit")
	_ = wb.SetCellValue("Cash Operations", "B3", time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC))
	_ = wb.SetCellValue("Cash Operations", "A5", "  ")
	if _, err := wb.NewSheet("Closed Positions"); err != nil {
		t.Fatal(err)
	}
	_ = wb.SetCellValue("Closed Positions", "A1", "Instrument")
	_ = wb.SetCellValue("Closed Positions", "B1", "P/L")
	_ = wb.SetCellValue("Closed Positions", "A2", "ACME")
	_ = wb.SetCellValue("Closed Positions", "B2", 12.5)
	buf, err := wb.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}

	file, err := ExtractFile("report.dat", buf.Bytes())
	if err != nil {
		t.Fatalf("ExtractFile magic: %v", err)
	}
	if file.Format != FileFormatXLSX || len(file.Tables) != 2 {
		t.Fatalf("format=%q tables=%d", file.Format, len(file.Tables))
	}
	if file.Tables[0].SheetName != "Cash Operations" || file.Tables[1].SheetName != "Closed Positions" {
		t.Errorf("sheet names = %q, %q", file.Tables[0].SheetName, file.Tables[1].SheetName)
	}
	cashRows := file.Tables[0].Rows
	if len(cashRows) != 2 {
		t.Fatalf("cash rows = %v", cashRows)
	}
	if cashRows[0][0] != "Type" || cashRows[1][0] != "Deposit" || !strings.Contains(cashRows[1][1], "2026") {
		t.Errorf("cash rows = %v", cashRows)
	}
	closed := file.Tables[1].Rows
	if len(closed) != 2 || closed[1][0] != "ACME" || closed[1][1] != "12.5" {
		t.Errorf("closed rows = %v", closed)
	}
}

func TestExtractFileErrorsAndLimits(t *testing.T) {
	if _, err := ExtractXLSX("bad.xlsx", []byte("not a zip")); err == nil || !strings.Contains(err.Error(), "valid Excel") {
		t.Errorf("corrupt xlsx err = %v", err)
	}
	if _, err := ExtractFile("bad.xlsx", []byte("not a zip")); err == nil {
		t.Error("corrupt xlsx by extension should fail")
	}
	oversized := make([]byte, MaxUniversalUploadBytes+1)
	if _, err := ExtractCSV("big.csv", oversized); err == nil || !strings.Contains(err.Error(), "maximum size") {
		t.Errorf("oversized csv err = %v", err)
	}
	if _, err := ExtractFile("big.xlsx", oversized); err == nil || !strings.Contains(err.Error(), "maximum size") {
		t.Errorf("oversized xlsx err = %v", err)
	}
	file, err := ExtractCSV("empty.csv", []byte(" \n\n "))
	if err == nil || file.Format != "" {
		t.Errorf("whitespace CSV should fail, got %+v err=%v", file, err)
	}
}
