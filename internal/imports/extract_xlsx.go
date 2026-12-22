package imports

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"pingfin/internal/xlsx"
)

func validateXLSXZipLimits(content []byte) error {
	if int64(len(content)) > MaxUniversalUploadBytes {
		return fmt.Errorf("uploaded file exceeds maximum size of %d bytes", MaxUniversalUploadBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return fmt.Errorf("could not open file as a valid Excel .xlsx workbook")
	}
	var total uint64
	for _, f := range zr.File {
		total += f.UncompressedSize64
		if total > uint64(MaxXTBUncompressedBytes) {
			return fmt.Errorf("uploaded workbook decompressed size exceeds limit of %d bytes", MaxXTBUncompressedBytes)
		}
	}
	return nil
}

func xlsxSheetBounds(sheet *xlsx.Sheet) (int, []int) {
	maxRow := len(sheet.Formatted)
	if len(sheet.Raw) > maxRow {
		maxRow = len(sheet.Raw)
	}
	widths := make([]int, maxRow)
	for r := 0; r < maxRow; r++ {
		w := 0
		if r < len(sheet.Formatted) && len(sheet.Formatted[r]) > w {
			w = len(sheet.Formatted[r])
		}
		if r < len(sheet.Raw) && len(sheet.Raw[r]) > w {
			w = len(sheet.Raw[r])
		}
		widths[r] = w
	}
	return maxRow, widths
}

func ExtractXLSX(filename string, content []byte) (ExtractedFile, error) {
	if err := validateXLSXZipLimits(content); err != nil {
		return ExtractedFile{}, err
	}
	wb, err := xlsx.Open(content, MaxXTBXMLDecompressedBytes)
	if err != nil {
		if errors.Is(err, xlsx.ErrPartTooLarge) {
			return ExtractedFile{}, fmt.Errorf("uploaded workbook XML part exceeds decompressed size limit of %d bytes", MaxXTBXMLDecompressedBytes)
		}
		return ExtractedFile{}, fmt.Errorf("could not open file as a valid Excel .xlsx workbook")
	}
	var tables []ExtractedTable
	for _, name := range wb.SheetNames() {
		sheet, err := wb.LoadSheet(name)
		if err != nil {
			if errors.Is(err, xlsx.ErrPartTooLarge) {
				return ExtractedFile{}, fmt.Errorf("uploaded workbook XML part exceeds decompressed size limit of %d bytes", MaxXTBXMLDecompressedBytes)
			}
			return ExtractedFile{}, fmt.Errorf("could not load sheet %q from workbook", name)
		}
		maxRow, widths := xlsxSheetBounds(sheet)
		rows := make([][]string, 0, maxRow)
		for r := 1; r <= maxRow; r++ {
			row := make([]string, widths[r-1])
			blank := true
			for c := 1; c <= widths[r-1]; c++ {
				cell := strings.TrimSpace(sheet.FormattedCell(r, c))
				if cell == "" {
					cell = strings.TrimSpace(sheet.RawCell(r, c))
				}
				row[c-1] = cell
				if cell != "" {
					blank = false
				}
			}
			if !blank {
				rows = append(rows, row)
			}
		}
		tables = append(tables, ExtractedTable{SheetName: name, Rows: rows})
	}
	return ExtractedFile{
		Filename: filename,
		Format:   FileFormatXLSX,
		RawBytes: content,
		Tables:   tables,
	}, nil
}

func ExtractFile(filename string, content []byte) (ExtractedFile, error) {
	isZip := len(content) >= 4 && content[0] == 'P' && content[1] == 'K' && content[2] == 0x03 && content[3] == 0x04
	if isZip || strings.EqualFold(filepath.Ext(filename), ".xlsx") {
		return ExtractXLSX(filename, content)
	}
	return ExtractCSV(filename, content)
}
