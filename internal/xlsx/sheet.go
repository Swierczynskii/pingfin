package xlsx

import (
	"bytes"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

func colLettersToNumber(letters string) int {
	n := 0
	for _, c := range letters {
		n = n*26 + (int(c-'A') + 1)
		if n > MaxSheetCols {
			return n
		}
	}
	return n
}

func parsePositiveInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func parseCellRef(ref string) (col, row int, ok bool) {
	i := 0
	for i < len(ref) && ((ref[i] >= 'A' && ref[i] <= 'Z') || (ref[i] >= 'a' && ref[i] <= 'z')) {
		i++
	}
	if i == 0 || i > 4 || i == len(ref) {
		return 0, 0, false
	}
	row, parsed := parsePositiveInt(ref[i:])
	if !parsed || row < 1 || row > MaxSheetRows {
		return 0, 0, false
	}
	col = colLettersToNumber(strings.ToUpper(ref[:i]))
	if col < 1 || col > MaxSheetCols {
		return 0, 0, false
	}
	return col, row, true
}

func parseSheet(data []byte, shared []string, styleIsDate []bool, date1904 bool) (*Sheet, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false

	var formatted, raw [][]string
	ensureRow := func(r *[][]string, row int) {
		for len(*r) < row {
			*r = append(*r, nil)
		}
	}
	allocatedCells := 0
	var boundsErr error
	setCell := func(row, col int, formattedVal, rawVal string) {
		if row < 1 || col < 1 {
			return
		}
		ensureRow(&formatted, row)
		ensureRow(&raw, row)
		if col > len(formatted[row-1]) {
			add := col - len(formatted[row-1])
			if allocatedCells+add > MaxSheetCells {
				boundsErr = ErrSheetBounds
				return
			}
			allocatedCells += add
			for len(formatted[row-1]) < col {
				formatted[row-1] = append(formatted[row-1], "")
			}
			for len(raw[row-1]) < col {
				raw[row-1] = append(raw[row-1], "")
			}
		}
		formatted[row-1][col-1] = formattedVal
		raw[row-1][col-1] = rawVal
	}

	curRow, lastRow := 0, 0
	lastCol := 0
	cellCount := 0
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
		default:
			isDate := cellStyle >= 0 && cellStyle < len(styleIsDate) && styleIsDate[cellStyle]
			if isDate && rawVal != "" {
				if serial, err := strconv.ParseFloat(rawVal, 64); err == nil {
					formattedVal = serialToTime(serial, date1904).Format("2006-01-02 15:04:05")
				}
			}
		}
		if cellRow < 1 || cellRow > MaxSheetRows || cellCol < 1 || cellCol > MaxSheetCols {
			boundsErr = ErrSheetBounds
			return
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
				if lastRow > MaxSheetRows {
					return nil, ErrSheetBounds
				}
				curRow = lastRow
				lastCol = 0
				for _, a := range t.Attr {
					if a.Name.Local == "r" {
						n, parsed := parsePositiveInt(a.Value)
						if !parsed || n < 1 || n > MaxSheetRows {
							return nil, ErrSheetBounds
						}
						curRow = n
						lastRow = n
					}
				}
			case "c":
				cellCount++
				if cellCount > MaxSheetCells {
					return nil, ErrSheetBounds
				}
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
						} else {
							return nil, ErrSheetBounds
						}
					case "t":
						cellType = a.Value
					case "s":
						cellStyle, _ = strconv.Atoi(a.Value)
					}
				}
				if cellCol < 1 || cellCol > MaxSheetCols || cellRow < 1 || cellRow > MaxSheetRows {
					return nil, ErrSheetBounds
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
		if boundsErr != nil {
			return nil, boundsErr
		}
	}
	flushCell()
	if boundsErr != nil {
		return nil, boundsErr
	}

	if formatted == nil {
		formatted = [][]string{}
	}
	if raw == nil {
		raw = [][]string{}
	}
	return &Sheet{Formatted: formatted, Raw: raw}, nil
}
