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

	MaxUniversalUploadBytes int64 = 32 << 20
	MaxExtractRows                = 100000
	MaxExtractCols                = 512
	MaxExtractCells               = 2000000
	MaxExtractSheets              = 64
)

type ExtractedTable struct {
	SheetName  string
	Delimiter  rune
	Encoding   string
	Rows       [][]string
	RowNumbers []int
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
	for i, line := range lines {
		cols := csvDelimiterColumns(line, delim)
		if cols >= 2 {
			counts[cols] += i + 1
		}
	}
	bestFreq, bestCols, bestScore := 0, 0, 0
	for cols, freq := range counts {
		score := freq * (cols - 1) * 1000
		if score > bestScore || (score == bestScore && (freq > bestFreq || (freq == bestFreq && cols > bestCols))) {
			bestScore = score
			bestFreq = freq
			bestCols = cols
		}
	}
	if bestFreq == 0 {
		return 0
	}
	return bestScore + bestCols
}

func DetectCSVDelimiter(text string) rune {
	var lines []string
	for start := 0; start <= len(text); {
		end := strings.IndexByte(text[start:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += start
		}
		line := text[start:end]
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
			if len(lines) >= 15 {
				break
			}
		}
		if end == len(text) {
			break
		}
		start = end + 1
	}
	bestDelim := ';'
	bestScore := 0
	for _, delim := range []rune{'\t', ';', ','} {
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
	var rowNumbers []int
	cellCount := 0
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ExtractedFile{}, fmt.Errorf("parse CSV: %w", err)
		}
		if len(record) > MaxExtractCols {
			return ExtractedFile{}, fmt.Errorf("CSV row exceeds maximum of %d columns", MaxExtractCols)
		}
		lineNumber := 0
		if len(record) > 0 {
			lineNumber, _ = reader.FieldPos(0)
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
		if len(rows) >= MaxExtractRows {
			return ExtractedFile{}, fmt.Errorf("CSV exceeds maximum of %d rows", MaxExtractRows)
		}
		cellCount += len(trimmed)
		if cellCount > MaxExtractCells {
			return ExtractedFile{}, fmt.Errorf("CSV exceeds maximum of %d cells", MaxExtractCells)
		}
		rows = append(rows, trimmed)
		rowNumbers = append(rowNumbers, lineNumber)
	}
	return ExtractedFile{
		Filename: filename,
		Format:   FileFormatCSV,
		RawBytes: content,
		Tables: []ExtractedTable{{
			Delimiter:  delim,
			Encoding:   enc,
			Rows:       rows,
			RowNumbers: rowNumbers,
		}},
	}, nil
}
