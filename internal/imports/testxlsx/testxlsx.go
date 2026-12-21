// Package testxlsx builds minimal .xlsx workbooks with archive/zip for
// tests, replacing the former excelize-based fixtures. It is imported
// only by _test.go files, so it never links into the production binary.
//
// API mirrors the small excelize subset the tests used: NewFile (here
// New), SetSheetName, NewSheet, SetCellValue, WriteToBuffer.
package testxlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Workbook is an in-memory workbook under construction.
type Workbook struct {
	sheets []*sheet
	byName map[string]*sheet
}

type sheet struct {
	name string
	// cells[row][col] = value (1-based)
	cells map[[2]int]any
}

// New creates a workbook with one sheet named "Sheet1" (like excelize).
func New() *Workbook {
	w := &Workbook{byName: map[string]*sheet{}}
	s := &sheet{name: "Sheet1", cells: map[[2]int]any{}}
	w.sheets = append(w.sheets, s)
	w.byName[s.name] = s
	return w
}

// SetSheetName renames a sheet.
func (w *Workbook) SetSheetName(oldName, newName string) error {
	s, ok := w.byName[oldName]
	if !ok {
		return fmt.Errorf("sheet %q not found", oldName)
	}
	delete(w.byName, oldName)
	s.name = newName
	w.byName[newName] = s
	return nil
}

// NewSheet adds a sheet.
func (w *Workbook) NewSheet(name string) (int, error) {
	if _, ok := w.byName[name]; ok {
		return 0, fmt.Errorf("sheet %q already exists", name)
	}
	s := &sheet{name: name, cells: map[[2]int]any{}}
	w.sheets = append(w.sheets, s)
	w.byName[name] = s
	return len(w.sheets), nil
}

// Close is a no-op kept for drop-in compatibility with excelize's API.
func (w *Workbook) Close() error { return nil }

// SetCellValue sets a cell by A1 reference ("B6") in the named sheet.
// Supported values: string, bool, time.Time (date-styled serial),
// float64/float32, ints, decimal.Decimal, nil (ignored).
func (w *Workbook) SetCellValue(sheetName, ref string, value any) error {
	s, ok := w.byName[sheetName]
	if !ok {
		return fmt.Errorf("sheet %q not found", sheetName)
	}
	if value == nil {
		return nil
	}
	col, row, err := parseRef(ref)
	if err != nil {
		return err
	}
	s.cells[[2]int{row, col}] = value
	return nil
}

func parseRef(ref string) (col, row int, err error) {
	i := 0
	for i < len(ref) && ((ref[i] >= 'A' && ref[i] <= 'Z') || (ref[i] >= 'a' && ref[i] <= 'z')) {
		i++
	}
	if i == 0 || i == len(ref) {
		return 0, 0, fmt.Errorf("invalid cell reference %q", ref)
	}
	row, err = strconv.Atoi(ref[i:])
	if err != nil || row < 1 {
		return 0, 0, fmt.Errorf("invalid cell reference %q", ref)
	}
	for _, c := range strings.ToUpper(ref[:i]) {
		col = col*26 + (int(c-'A') + 1)
	}
	return col, row, nil
}

// ColumnLetter converts a 1-based column number to letters (like
// excelize.ColumnNumberToName).
func ColumnLetter(n int) string {
	s := ""
	for n > 0 {
		n--
		s = string(rune('A'+n%26)) + s
		n /= 26
	}
	return s
}

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// WriteToBuffer serializes the workbook as an .xlsx zip archive.
// Strings go to sharedStrings.xml; time.Time cells become date-styled
// numeric serials (style index 1, custom format yyyy-mm-dd hh:mm:ss).
func (w *Workbook) WriteToBuffer() (*bytes.Buffer, error) {
	sharedIndex := map[string]int{}
	var shared []string
	sharedIdx := func(s string) int {
		if idx, ok := sharedIndex[s]; ok {
			return idx
		}
		idx := len(shared)
		sharedIndex[s] = idx
		shared = append(shared, s)
		return idx
	}
	// Pre-register strings in deterministic (sheet,row,col) order.
	for _, s := range w.sheets {
		for _, rc := range s.sortedCells() {
			if str, ok := s.cells[rc].(string); ok {
				sharedIdx(str)
			}
		}
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, content string) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write([]byte(content))
		return err
	}

	// [Content_Types].xml
	var ct strings.Builder
	ct.WriteString(xmlHeader)
	ct.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	ct.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	ct.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	ct.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	for i := range w.sheets {
		fmt.Fprintf(&ct, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
	}
	ct.WriteString(`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>`)
	ct.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	ct.WriteString(`</Types>`)
	if err := write("[Content_Types].xml", ct.String()); err != nil {
		return nil, err
	}

	// _rels/.rels
	if err := write("_rels/.rels", xmlHeader+`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>`+
		`</Relationships>`); err != nil {
		return nil, err
	}

	// xl/workbook.xml
	var wb strings.Builder
	wb.WriteString(xmlHeader)
	wb.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	wb.WriteString(`<sheets>`)
	for i, s := range w.sheets {
		fmt.Fprintf(&wb, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, xmlEscapeAttr(s.name), i+1, i+1)
	}
	wb.WriteString(`</sheets></workbook>`)
	if err := write("xl/workbook.xml", wb.String()); err != nil {
		return nil, err
	}

	// xl/_rels/workbook.xml.rels
	var rels strings.Builder
	rels.WriteString(xmlHeader)
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := range w.sheets {
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
	}
	fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>`, len(w.sheets)+1)
	fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, len(w.sheets)+2)
	rels.WriteString(`</Relationships>`)
	if err := write("xl/_rels/workbook.xml.rels", rels.String()); err != nil {
		return nil, err
	}

	// xl/sharedStrings.xml
	var ss strings.Builder
	ss.WriteString(xmlHeader)
	fmt.Fprintf(&ss, `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="%d" uniqueCount="%d">`, len(shared), len(shared))
	for _, s := range shared {
		fmt.Fprintf(&ss, `<si><t>%s</t></si>`, xmlEscape(s))
	}
	ss.WriteString(`</sst>`)
	if err := write("xl/sharedStrings.xml", ss.String()); err != nil {
		return nil, err
	}

	// xl/styles.xml: xf 0 = General, xf 1 = custom date format (id 164).
	if err := write("xl/styles.xml", xmlHeader+
		`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`+
		`<numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy-mm-dd hh:mm:ss"/></numFmts>`+
		`<cellXfs count="2">`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0"/>`+
		`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" applyNumberFormat="1"/>`+
		`</cellXfs></styleSheet>`); err != nil {
		return nil, err
	}

	// xl/worksheets/sheetN.xml
	for i, s := range w.sheets {
		if err := write(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), s.xml(sharedIndex)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

func (s *sheet) sortedCells() [][2]int {
	rcs := make([][2]int, 0, len(s.cells))
	for rc := range s.cells {
		rcs = append(rcs, rc)
	}
	sort.Slice(rcs, func(a, b int) bool {
		if rcs[a][0] != rcs[b][0] {
			return rcs[a][0] < rcs[b][0]
		}
		return rcs[a][1] < rcs[b][1]
	})
	return rcs
}

// dateSerial converts a time to an Excel 1900-system serial.
func dateSerial(t time.Time) float64 {
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	return t.Sub(epoch).Hours() / 24
}

func numberText(v any) string {
	switch n := v.(type) {
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(n), 'f', -1, 32)
	case int:
		return strconv.Itoa(n)
	case int64:
		return strconv.FormatInt(n, 10)
	case int32:
		return strconv.Itoa(int(n))
	case uint64:
		return strconv.FormatUint(n, 10)
	case decimal.Decimal:
		return n.String()
	default:
		return fmt.Sprintf("%v", v)
	}
}

func (s *sheet) xml(sharedIndex map[string]int) string {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	b.WriteString(`<sheetData>`)
	rows := map[int][]int{}
	for _, rc := range s.sortedCells() {
		rows[rc[0]] = append(rows[rc[0]], rc[1])
	}
	rowNums := make([]int, 0, len(rows))
	for r := range rows {
		rowNums = append(rowNums, r)
	}
	sort.Ints(rowNums)
	for _, r := range rowNums {
		fmt.Fprintf(&b, `<row r="%d">`, r)
		for _, c := range rows[r] {
			ref := ColumnLetter(c) + strconv.Itoa(r)
			v := s.cells[[2]int{r, c}]
			switch val := v.(type) {
			case string:
				fmt.Fprintf(&b, `<c r="%s" t="s"><v>%d</v></c>`, ref, sharedIndex[val])
			case time.Time:
				fmt.Fprintf(&b, `<c r="%s" s="1"><v>%s</v></c>`, ref, strconv.FormatFloat(dateSerial(val), 'f', -1, 64))
			case bool:
				if val {
					fmt.Fprintf(&b, `<c r="%s" t="b"><v>1</v></c>`, ref)
				} else {
					fmt.Fprintf(&b, `<c r="%s" t="b"><v>0</v></c>`, ref)
				}
			default:
				fmt.Fprintf(&b, `<c r="%s"><v>%s</v></c>`, ref, numberText(v))
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func xmlEscapeAttr(s string) string {
	// Attribute values here are sheet names; escape the characters that
	// would break out of a double-quoted attribute.
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}
