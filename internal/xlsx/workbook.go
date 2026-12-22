package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

var (
	ErrInvalidWorkbook = errors.New("invalid xlsx workbook")
	ErrPartTooLarge    = errors.New("xlsx xml part exceeds size limit")
	ErrSheetBounds     = errors.New("xlsx sheet exceeds row, column, or cell bounds")
)

const (
	MaxSheetRows  = 100000
	MaxSheetCols  = 512
	MaxSheetCells = 1000000
)

type Sheet struct {
	Formatted [][]string
	Raw       [][]string
}

func (s *Sheet) MaxRow() int {
	return len(s.Formatted)
}

func (s *Sheet) FormattedCell(row, col int) string {
	return gridCell(s.Formatted, row, col)
}

func (s *Sheet) RawCell(row, col int) string {
	return gridCell(s.Raw, row, col)
}

func gridCell(grid [][]string, row, col int) string {
	if row < 1 || col < 1 || row > len(grid) {
		return ""
	}
	r := grid[row-1]
	if col > len(r) {
		return ""
	}
	return r[col-1]
}

type Workbook struct {
	parts       map[string]*zip.File
	sheets      []sheetRef
	relTarget   map[string]string
	shared      []string
	styleIsDate []bool
	date1904    bool
	maxXMLBytes int64
}

type rel struct {
	id     string
	typ    string
	target string
}

type sheetRef struct {
	name  string
	relID string
}

func Open(content []byte, maxXMLBytes int64) (*Workbook, error) {
	parts, err := partMap(content)
	if err != nil {
		return nil, err
	}
	wbFile := parts["xl/workbook.xml"]
	if wbFile == nil {
		return nil, ErrInvalidWorkbook
	}
	wbData, err := readPart(wbFile, maxXMLBytes)
	if err != nil {
		return nil, err
	}
	sheets, date1904, err := parseWorkbook(wbData)
	if err != nil {
		return nil, err
	}
	if len(sheets) == 0 {
		return nil, ErrInvalidWorkbook
	}

	wb := &Workbook{
		parts:       parts,
		sheets:      sheets,
		date1904:    date1904,
		relTarget:   map[string]string{},
		maxXMLBytes: maxXMLBytes,
	}
	var sharedTarget, stylesTarget string
	if relsFile := parts["xl/_rels/workbook.xml.rels"]; relsFile != nil {
		if data, err := readPart(relsFile, maxXMLBytes); err == nil {
			if rels, err := parseRels(data); err == nil {
				for _, r := range rels {
					wb.relTarget[r.id] = normalizeTarget(r.target)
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
		data, err := readPart(f, maxXMLBytes)
		if err != nil {
			return nil, err
		}
		shared, err := parseSharedStrings(data)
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
		data, err := readPart(f, maxXMLBytes)
		if err != nil {
			return nil, err
		}
		isDate, err := parseStyles(data)
		if err != nil {
			return nil, err
		}
		wb.styleIsDate = isDate
	}
	return wb, nil
}

func (wb *Workbook) SheetNames() []string {
	names := make([]string, 0, len(wb.sheets))
	for _, s := range wb.sheets {
		names = append(names, s.name)
	}
	return names
}

func (wb *Workbook) LoadSheet(name string) (*Sheet, error) {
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
			return nil, ErrInvalidWorkbook
		}
		data, err := readPart(f, wb.maxXMLBytes)
		if err != nil {
			return nil, err
		}
		return parseSheet(data, wb.shared, wb.styleIsDate, wb.date1904)
	}
	return nil, ErrInvalidWorkbook
}

func partMap(content []byte) (map[string]*zip.File, error) {
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, err
	}
	parts := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		parts[f.Name] = f
		parts[strings.TrimPrefix(f.Name, "/")] = f
	}
	return parts, nil
}

func readPart(f *zip.File, maxXMLBytes int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	if maxXMLBytes <= 0 {
		return io.ReadAll(rc)
	}
	data, err := io.ReadAll(io.LimitReader(rc, maxXMLBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxXMLBytes {
		return nil, fmt.Errorf("%w: limit %d bytes", ErrPartTooLarge, maxXMLBytes)
	}
	return data, nil
}

func normalizeTarget(target string) string {
	target = strings.ReplaceAll(target, "\\", "/")
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(path.Clean(target), "/")
	}
	return path.Clean("xl/" + target)
}

func parseRels(data []byte) ([]rel, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	var rels []rel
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
		var r rel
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

func parseWorkbook(data []byte) (sheets []sheetRef, date1904 bool, err error) {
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
			var ref sheetRef
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "name":
					ref.name = a.Value
				case "id":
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

func parseSharedStrings(data []byte) ([]string, error) {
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
