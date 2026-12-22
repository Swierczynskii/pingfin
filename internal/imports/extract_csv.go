package imports

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"
)

const (
	FileFormatCSV  = "csv"
	FileFormatXLSX = "xlsx"

	MaxUniversalUploadBytes int64 = 16 << 20
)

type ExtractedTable struct {
	SheetName string
	Delimiter rune
	Encoding  string
	Rows      [][]string
}

type ExtractedFile struct {
	Filename string
	Format   string
	RawBytes []byte
	Tables   []ExtractedTable
}

func csvDelimiterColumns(line string, delim rune) int {
	count := 0
	inQuotes := false
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '"' {
			if inQuotes && i+1 < len(runes) && runes[i+1] == '"' {
				i++
				continue
			}
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && r == delim {
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return count + 1
}

func delimiterScore(lines []string, delim rune) int {
	if len(lines) == 0 {
		return 0
	}
	counts := map[int]int{}
	for _, line := range lines {
		cols := csvDelimiterColumns(line, delim)
		if cols >= 2 {
			counts[cols]++
		}
	}
	bestFreq, bestCols := 0, 0
	for cols, freq := range counts {
		if freq > bestFreq || (freq == bestFreq && cols > bestCols) {
			bestFreq = freq
			bestCols = cols
		}
	}
	if bestFreq == 0 {
		return 0
	}
	return bestFreq*1000 + bestCols
}

func DetectCSVDelimiter(text string) rune {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
		if len(lines) >= 15 {
			break
		}
	}
	bestDelim := ';'
	bestScore := 0
	for _, delim := range []rune{';', ',', '\t'} {
		score := delimiterScore(lines, delim)
		if score > bestScore {
			bestScore = score
			bestDelim = delim
		}
	}
	return bestDelim
}

func ExtractCSV(filename string, content []byte) (ExtractedFile, error) {
	if int64(len(content)) > MaxUniversalUploadBytes {
		return ExtractedFile{}, fmt.Errorf("uploaded file exceeds maximum size of %d bytes", MaxUniversalUploadBytes)
	}
	text, enc, err := DecodeTextBytes(content)
	if err != nil {
		return ExtractedFile{}, fmt.Errorf("decode CSV: %w", err)
	}
	delim := DetectCSVDelimiter(text)
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = delim
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	var rows [][]string
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ExtractedFile{}, fmt.Errorf("parse CSV: %w", err)
		}
		trimmed := make([]string, len(record))
		blank := true
		for i, cell := range record {
			cell = strings.TrimSpace(cell)
			trimmed[i] = cell
			if cell != "" {
				blank = false
			}
		}
		if blank {
			continue
		}
		rows = append(rows, trimmed)
	}
	return ExtractedFile{
		Filename: filename,
		Format:   FileFormatCSV,
		RawBytes: content,
		Tables: []ExtractedTable{{
			Delimiter: delim,
			Encoding:  enc,
			Rows:      rows,
		}},
	}, nil
}
