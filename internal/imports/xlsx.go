package imports

// Minimal XLSX reader (stdlib archive/zip + encoding/xml) replacing the
// excelize dependency. It produces, per worksheet, the raw and formatted
// cell grids that the XTB importer expects (see xtbSheet):

//   - raw: the exact stored <v> text for numeric/date cells; the resolved
//     string for shared/inline/formula-string cells.
//   - formatted: identical to raw for strings; for numeric cells whose
//     style is a date format, an ISO "2006-01-02 15:04:05" rendering of
//     the serial (the only consumer of formatted dates parses it back
//     via xtbParseTimeValue, and including the time-of-day guards
//     against date-only number formats truncating a non-midnight
//     serial); plain raw text otherwise, which matches excelize's
//     General-format rendering for the ID/amount cells the importer
//     reads from the formatted grid and avoids comma/currency
//     decorations ever leaking into them.
//
// Grid semantics mirror excelize GetRows: rows/cells are positioned by
// their A1 references (falling back to sequential order), missing rows
// pad as empty, and trailing cells beyond a row's last reference read
// as "".

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

// ---------- zip part helpers ----------

func xlsxPartMap(content []byte) (map[string]*zip.File, error) {
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, err
	}
	parts := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		parts[f.Name] = f
		// Also index without a leading slash / ./ for tolerant lookups.
		parts[strings.TrimPrefix(f.Name, "/")] = f
	}
	return parts, nil
}

func xlsxReadPart(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	// Per-part XML decompression cap (mirrors excelize's old
	// UnzipXMLSizeLimit configured in xtbCheckZipLimits callers).
	data, err := io.ReadAll(io.LimitReader(rc, MaxXTBXMLDecompressedBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxXTBXMLDecompressedBytes {
		return nil, xtbParseErr("Uploaded XTB workbook XML part exceeds decompressed size limit of %d bytes.", MaxXTBXMLDecompressedBytes)
	}
	return data, nil
}

func xlsxNormalizeTarget(target string) string {
	target = strings.ReplaceAll(target, "\\", "/")
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(path.Clean(target), "/")
	}
	return path.Clean("xl/" + target)
}

// ---------- relationship / workbook parsing ----------

type xlsxRel struct {
	id     string
	typ    string
	target string
}

func xlsxParseRels(data []byte) ([]xlsxRel, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	var rels []xlsxRel
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			continue
		}
		var r xlsxRel
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "Id":
				r.id = a.Value
			case "Type":
				r.typ = a.Value
			case "Target":
				r.target = a.Value
			}
		}
		rels = append(rels, r)
	}
	return rels, nil
}

type xlsxSheetRef struct {
	name  string
	relID string
}

func xlsxParseWorkbook(data []byte) (sheets []xlsxSheetRef, date1904 bool, err error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "workbookPr":
			for _, a := range se.Attr {
				if a.Name.Local == "date1904" && (a.Value == "1" || strings.EqualFold(a.Value, "true")) {
					date1904 = true
				}
			}
		case "sheet":
			var ref xlsxSheetRef
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "name":
					ref.name = a.Value
				case "id": // r:id attribute (any namespace)
					ref.relID = a.Value
				}
			}
			if ref.name != "" {
				sheets = append(sheets, ref)
			}
		}
	}
	return sheets, date1904, nil
}

// ---------- shared strings ----------

func xlsxParseSharedStrings(data []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	var out []string
	var cur strings.Builder
	inSI, inT, inRPh := false, false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "t":
				if inSI && !inRPh {
					inT = true
				}
			case "rPh":
				inRPh = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				if inSI {
					out = append(out, cur.String())
					inSI = false
				}
			case "t":
				inT = false
			case "rPh":
				inRPh = false
			}
		case xml.CharData:
			if inSI && inT && !inRPh {
				cur.Write([]byte(t))
			}
		}
	}
	return out, nil
}

// ---------- styles (date-format detection) ----------

var xlsxBuiltinDateFmts = map[int]bool{}

func init() {
	for _, id := range []int{14, 15, 16, 17, 18, 19, 20, 21, 22,
		27, 28, 29, 30, 31, 32, 33, 34, 35, 36,
		45, 46, 47, 50, 51, 52, 53, 54, 55, 56, 57,
		75, 76, 77, 78, 79, 80, 81} {
		xlsxBuiltinDateFmts[id] = true
	}
}

func xlsxFormatIsDate(formatCode string) bool {
	// Strip quoted literals, bracketed sections ([Red], [$-409], elapsed
	// [h] keeps its letter handled below via brackets removed except we
	// re-add elapsed markers), and escaped characters.
	var b strings.Builder
	inQuote := false
	for i := 0; i < len(formatCode); i++ {
		c := formatCode[i]
		if inQuote {
			if c == '"' {
				inQuote = false
			}
			continue
		}
		switch c {
		case '"':
			inQuote = true
		case '\\':
			i++ // skip escaped char
		case '[':
			// Keep elapsed-time markers ([h], [m], [s]) as letters,
			// drop colour/locale/currency tags ([Red], [$-409]).
			j := strings.IndexByte(formatCode[i:], ']')
			if j < 0 {
				i = len(formatCode)
			} else {
				inner := formatCode[i+1 : i+j]
				if inner == "h" || inner == "m" || inner == "s" {
					b.WriteString(inner)
				}
				i += j
			}
		default:
			b.WriteByte(c)
		}
	}
	s := strings.ToLower(b.String())
	// Only inspect the positive section before the first ';' separator
	// that is not part of a time pattern. Sections are all rendered the
	// same way for our purpose, so simply look at the whole string.
	if strings.ContainsAny(s, "ydh") {
		return true
	}
	// Time-only patterns: mm:ss, m:ss, :mm etc.
	if strings.Contains(s, ":") && strings.ContainsRune(s, 'm') {
		return true
	}
	if strings.Contains(s, "mmm") {
		return true
	}
	return false
}

func xlsxParseStyles(data []byte) ([]bool, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	custom := map[int]string{}
	var styleIsDate []bool
	inCellXfs := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				var idStr, code string
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "numFmtId":
						idStr = a.Value
					case "formatCode":
						code = a.Value
					}
				}
				if id, err := strconv.Atoi(idStr); err == nil {
					custom[id] = code
				}
			case "cellXfs":
				inCellXfs = true
			case "xf":
				if inCellXfs {
					id := 0
					for _, a := range t.Attr {
						if a.Name.Local == "numFmtId" {
							id, _ = strconv.Atoi(a.Value)
						}
					}
					styleIsDate = append(styleIsDate, xlsxBuiltinDateFmts[id] || xlsxFormatIsDate(custom[id]))
				}
			}
		case xml.EndElement:
			if t.Name.Local == "cellXfs" {
				inCellXfs = false
			}
		}
	}
	return styleIsDate, nil
}

// ---------- worksheet parsing ----------

func xlsxColLettersToNumber(letters string) int {
	n := 0
	for _, c := range letters {
		n = n*26 + (int(c-'A') + 1)
	}
	return n
}

// parseCellRef splits "AB12" into (col=28,row=12). ok=false if malformed.
func parseCellRef(ref string) (col, row int, ok bool) {
	i := 0
	for i < len(ref) && ((ref[i] >= 'A' && ref[i] <= 'Z') || (ref[i] >= 'a' && ref[i] <= 'z')) {
		i++
	}
	if i == 0 || i == len(ref) {
		return 0, 0, false
	}
	row, err := strconv.Atoi(ref[i:])
	if err != nil || row < 1 {
		return 0, 0, false
	}
	return xlsxColLettersToNumber(strings.ToUpper(ref[:i])), row, true
}

func xlsxSerialToTime(serial float64, date1904 bool) time.Time {
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if date1904 {
		epoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	seconds := int64(math.Round(serial * 86400))
	return epoch.Add(time.Duration(seconds) * time.Second)
}

func xlsxParseSheet(data []byte, shared []string, styleIsDate []bool, date1904 bool) (*xtbSheet, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false

	var formatted, raw [][]string
	ensureRow := func(r *[][]string, row int) {
		for len(*r) < row {
			*r = append(*r, nil)
		}
	}
	setCell := func(row, col int, formattedVal, rawVal string) {
		if row < 1 || col < 1 {
			return
		}
		ensureRow(&formatted, row)
		ensureRow(&raw, row)
		for len(formatted[row-1]) < col {
			formatted[row-1] = append(formatted[row-1], "")
		}
		for len(raw[row-1]) < col {
			raw[row-1] = append(raw[row-1], "")
		}
		formatted[row-1][col-1] = formattedVal
		raw[row-1][col-1] = rawVal
	}

	curRow, lastRow := 0, 0
	lastCol := 0
	inCell := false
	cellType := ""
	cellStyle := -1
	cellCol, cellRow := 0, 0
	var vText, inlineText strings.Builder
	inV, inIs, inT, inRPh := false, false, false, false

	flushCell := func() {
		if !inCell {
			return
		}
		inCell = false
		rawVal := strings.TrimSpace(vText.String())
		formattedVal := rawVal
		switch cellType {
		case "s":
			text := ""
			if idx, err := strconv.Atoi(rawVal); err == nil && idx >= 0 && idx < len(shared) {
				text = shared[idx]
			}
			rawVal, formattedVal = text, text
		case "inlineStr":
			rawVal, formattedVal = inlineText.String(), inlineText.String()
		case "b":
			if rawVal == "1" || strings.EqualFold(rawVal, "true") {
				formattedVal = "TRUE"
				rawVal = "1"
			} else if rawVal == "0" || strings.EqualFold(rawVal, "false") {
				formattedVal = "FALSE"
				rawVal = "0"
			}
		case "str", "e", "d":
			// Raw and formatted are the stored text.
		default: // numeric ("n" / "")
			isDate := cellStyle >= 0 && cellStyle < len(styleIsDate) && styleIsDate[cellStyle]
			if isDate && rawVal != "" {
				if serial, err := strconv.ParseFloat(rawVal, 64); err == nil {
					formattedVal = xlsxSerialToTime(serial, date1904).Format("2006-01-02 15:04:05")
				}
			}
		}
		setCell(cellRow, cellCol, formattedVal, rawVal)
		lastCol = cellCol
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				lastRow++
				curRow = lastRow
				lastCol = 0
				for _, a := range t.Attr {
					if a.Name.Local == "r" {
						if n, err := strconv.Atoi(a.Value); err == nil && n >= 1 {
							curRow = n
							lastRow = n
						}
					}
				}
			case "c":
				inCell = true
				cellType = ""
				cellStyle = -1
				vText.Reset()
				inlineText.Reset()
				inV, inIs, inT, inRPh = false, false, false, false
				cellCol = lastCol + 1
				cellRow = curRow
				if cellRow < 1 {
					cellRow = 1
					curRow = 1
				}
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "r":
						if col, row, ok := parseCellRef(a.Value); ok {
							cellCol, cellRow = col, row
						}
					case "t":
						cellType = a.Value
					case "s":
						cellStyle, _ = strconv.Atoi(a.Value)
					}
				}
			case "v":
				if inCell {
					inV = true
				}
			case "is":
				if inCell {
					inIs = true
				}
			case "t":
				if inCell && inIs && !inRPh {
					inT = true
				}
			case "rPh":
				if inCell {
					inRPh = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "c":
				flushCell()
			case "v":
				inV = false
			case "is":
				inIs = false
				inT = false
			case "t":
				inT = false
			case "rPh":
				inRPh = false
			case "row":
				// Ensure an (empty) row entry exists so row numbers
				// below it stay aligned.
				if curRow >= 1 {
					ensureRow(&formatted, curRow)
					ensureRow(&raw, curRow)
					if formatted[curRow-1] == nil {
						formatted[curRow-1] = []string{}
					}
					if raw[curRow-1] == nil {
						raw[curRow-1] = []string{}
					}
				}
			}
		case xml.CharData:
			if inCell && inV {
				vText.Write([]byte(t))
			} else if inCell && inIs && inT && !inRPh {
				inlineText.Write([]byte(t))
			}
		}
	}
	flushCell()

	if formatted == nil {
		formatted = [][]string{}
	}
	if raw == nil {
		raw = [][]string{}
	}
	return &xtbSheet{formatted: formatted, raw: raw}, nil
}

// ---------- workbook-level open ----------

type xlsxWorkbook struct {
	parts       map[string]*zip.File
	sheets      []xlsxSheetRef
	relTarget   map[string]string
	shared      []string
	styleIsDate []bool
	date1904    bool
}

func xlsxOpen(content []byte) (*xlsxWorkbook, error) {
	parts, err := xlsxPartMap(content)
	if err != nil {
		return nil, err
	}
	wbFile := parts["xl/workbook.xml"]
	if wbFile == nil {
		return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
	}
	wbData, err := xlsxReadPart(wbFile)
	if err != nil {
		return nil, err
	}
	sheets, date1904, err := xlsxParseWorkbook(wbData)
	if err != nil || len(sheets) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
	}

	wb := &xlsxWorkbook{parts: parts, sheets: sheets, date1904: date1904, relTarget: map[string]string{}}
	var sharedTarget, stylesTarget string
	if relsFile := parts["xl/_rels/workbook.xml.rels"]; relsFile != nil {
		if data, err := xlsxReadPart(relsFile); err == nil {
			if rels, err := xlsxParseRels(data); err == nil {
				for _, r := range rels {
					wb.relTarget[r.id] = xlsxNormalizeTarget(r.target)
					switch {
					case strings.HasSuffix(r.typ, "/sharedStrings"):
						sharedTarget = wb.relTarget[r.id]
					case strings.HasSuffix(r.typ, "/styles"):
						stylesTarget = wb.relTarget[r.id]
					}
				}
			}
		}
	}
	sharedPath := sharedTarget
	if sharedPath == "" {
		sharedPath = "xl/sharedStrings.xml"
	}
	if f := parts[sharedPath]; f != nil {
		data, err := xlsxReadPart(f)
		if err != nil {
			return nil, err
		}
		shared, err := xlsxParseSharedStrings(data)
		if err != nil {
			return nil, err
		}
		wb.shared = shared
	}
	stylesPath := stylesTarget
	if stylesPath == "" {
		stylesPath = "xl/styles.xml"
	}
	if f := parts[stylesPath]; f != nil {
		data, err := xlsxReadPart(f)
		if err != nil {
			return nil, err
		}
		isDate, err := xlsxParseStyles(data)
		if err != nil {
			return nil, err
		}
		wb.styleIsDate = isDate
	}
	return wb, nil
}

func (wb *xlsxWorkbook) sheetNames() []string {
	names := make([]string, 0, len(wb.sheets))
	for _, s := range wb.sheets {
		names = append(names, s.name)
	}
	return names
}

func (wb *xlsxWorkbook) loadSheet(name string) (*xtbSheet, error) {
	for _, s := range wb.sheets {
		if s.name != name {
			continue
		}
		target := wb.relTarget[s.relID]
		var f *zip.File
		if target != "" {
			f = wb.parts[target]
		}
		if f == nil {
			f = wb.parts["xl/worksheets/sheet1.xml"]
		}
		if f == nil {
			return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
		}
		data, err := xlsxReadPart(f)
		if err != nil {
			return nil, err
		}
		return xlsxParseSheet(data, wb.shared, wb.styleIsDate, wb.date1904)
	}
	return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
}
