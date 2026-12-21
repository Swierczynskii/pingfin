package xlsx

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

var builtinDateFmts = map[int]bool{}

func init() {
	for _, id := range []int{14, 15, 16, 17, 18, 19, 20, 21, 22,
		27, 28, 29, 30, 31, 32, 33, 34, 35, 36,
		45, 46, 47, 50, 51, 52, 53, 54, 55, 56, 57,
		75, 76, 77, 78, 79, 80, 81} {
		builtinDateFmts[id] = true
	}
}

func formatIsDate(formatCode string) bool {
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
			i++
		case '[':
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
	if strings.ContainsAny(s, "ydh") {
		return true
	}
	if strings.Contains(s, ":") && strings.ContainsRune(s, 'm') {
		return true
	}
	if strings.Contains(s, "mmm") {
		return true
	}
	return false
}

func parseStyles(data []byte) ([]bool, error) {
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
					styleIsDate = append(styleIsDate, builtinDateFmts[id] || formatIsDate(custom[id]))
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

func serialToTime(serial float64, date1904 bool) time.Time {
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if date1904 {
		epoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	seconds := int64(math.Round(serial * 86400))
	return epoch.Add(time.Duration(seconds) * time.Second)
}
