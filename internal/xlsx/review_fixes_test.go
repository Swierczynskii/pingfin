package xlsx

import (
	"errors"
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
}
