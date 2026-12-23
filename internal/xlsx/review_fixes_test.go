package xlsx

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestReviewParseSheetRejectsHugeReferences(t *testing.T) {
	hugeRow := []byte(`<worksheet><sheetData><row r="1000001"><c r="A1000001"><v>1</v></c></row></sheetData></worksheet>`)
	if _, err := parseSheet(hugeRow, nil, nil, false); !errors.Is(err, ErrSheetBounds) {
		t.Errorf("huge row err = %v, want ErrSheetBounds", err)
	}
	hugeCol := []byte(`<worksheet><sheetData><row r="1"><c r="ZZZZ1"><v>1</v></c></row></sheetData></worksheet>`)
	if _, err := parseSheet(hugeCol, nil, nil, false); !errors.Is(err, ErrSheetBounds) {
		t.Errorf("huge col err = %v, want ErrSheetBounds", err)
	}
	badRefs := [][]byte{
		[]byte(`<worksheet><sheetData><row r="1"><c r="A+1"><v>1</v></c></row></sheetData></worksheet>`),
		[]byte(`<worksheet><sheetData><row r="+1"><c r="A1"><v>1</v></c></row></sheetData></worksheet>`),
		[]byte(`<worksheet><sheetData><row r="0"><c r="A1"><v>1</v></c></row></sheetData></worksheet>`),
	}
	for _, data := range badRefs {
		if _, err := parseSheet(data, nil, nil, false); !errors.Is(err, ErrSheetBounds) {
			t.Errorf("malformed ref err = %v, want ErrSheetBounds", err)
		}
	}
}

func TestReviewParseSheetRejectsSparseAllocation(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`<worksheet><sheetData>`)
	for row := 1; row <= 2048; row++ {
		sb.WriteString(`<row r="`)
		sb.WriteString(strconv.Itoa(row))
		sb.WriteString(`"><c r="SR`)
		sb.WriteString(strconv.Itoa(row))
		sb.WriteString(`"><v>1</v></c></row>`)
	}
	sb.WriteString(`</sheetData></worksheet>`)
	if _, err := parseSheet([]byte(sb.String()), nil, nil, false); !errors.Is(err, ErrSheetBounds) {
		t.Errorf("sparse sheet err = %v, want ErrSheetBounds", err)
	}
}
