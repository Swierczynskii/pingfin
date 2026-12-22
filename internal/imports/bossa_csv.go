package imports

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

var bossaDateRe = regexp.MustCompile(`^\d{2}\.\d{2}\.\d{4}$`)

func bossaParseDate(raw string, rowNumber int) (string, error) {
	cleaned := strings.TrimSpace(raw)
	t, err := time.Parse("02.01.2006", cleaned)
	if err != nil || !bossaDateRe.MatchString(cleaned) {
		return "", bossaErrf("Row %d: invalid date '%s' (expected DD.MM.YYYY).", rowNumber, raw)
	}
	return t.Format(timeutil.DateLayout), nil
}

func bossaParseAmount(raw string, rowNumber int) (decimal.Decimal, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if cleaned == "" || strings.Contains(cleaned, ".") {
		return decimal.Zero, bossaErrf("Row %d: invalid Wartość '%s' (expected comma-decimal number).", rowNumber, raw)
	}
	normalized := strings.ReplaceAll(cleaned, ",", ".")
	dec, err := decimal.NewFromString(normalized)
	if err != nil {
		return decimal.Zero, bossaErrf("Row %d: invalid Wartość '%s'.", rowNumber, raw)
	}
	scaled := dec.Mul(decimal.NewFromInt(money.ScaleMinor))
	if !scaled.Equal(scaled.Truncate(0)) {
		return decimal.Zero, bossaErrf("Row %d: Wartość '%s' has more than 2 decimal places.", rowNumber, raw)
	}
	return dec.Round(2), nil
}

func bossaParseDotDecimal(raw, fieldName string, maxDecimals int, rowNumber int) (decimal.Decimal, error) {
	dec, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, bossaErrf("Row %d: invalid %s '%s'.", rowNumber, fieldName, raw)
	}
	scale := decimal.NewFromInt(1)
	for range maxDecimals {
		scale = scale.Mul(decimal.NewFromInt(10))
	}
	scaled := dec.Mul(scale)
	if !scaled.Equal(scaled.Truncate(0)) {
		return decimal.Zero, bossaErrf("Row %d: %s '%s' exceeds %d decimal places.", rowNumber, fieldName, raw, maxDecimals)
	}
	return dec, nil
}

func ParseBossaCSV(content []byte) ([]*BossaParsedRow, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return nil, bossaErrf("BOSSA CSV payload is empty.")
	}
	textBytes := bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(textBytes) {
		return nil, bossaErrf("BOSSA CSV must be valid UTF-8 text.")
	}
	return parseBossaCSVText(string(textBytes))
}

func parseBossaCSVText(text string) ([]*BossaParsedRow, error) {
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = ';'
	reader.FieldsPerRecord = -1
	type rawRow struct {
		line int
		cols []string
	}
	var nonEmpty []rawRow
	for {
		cols, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, bossaErrf("%s", err.Error())
		}
		lineNo := 0
		if len(cols) > 0 {
			line, _ := reader.FieldPos(0)
			lineNo = line
		}
		isEmpty := true
		for _, c := range cols {
			if strings.TrimSpace(c) != "" {
				isEmpty = false
				break
			}
		}
		if isEmpty {
			continue
		}
		nonEmpty = append(nonEmpty, rawRow{line: lineNo, cols: cols})
	}
	if len(nonEmpty) == 0 {
		return nil, bossaErrf("BOSSA CSV payload contains no header row.")
	}
	headerLine := nonEmpty[0].line
	cleanedHeader := make([]string, len(nonEmpty[0].cols))
	for i, c := range nonEmpty[0].cols {
		cleanedHeader[i] = strings.TrimSpace(c)
	}
	if len(cleanedHeader) != len(BossaExpectedHeader) || !slices.Equal(cleanedHeader, BossaExpectedHeader) {
		return nil, bossaErrf("Line %d: unexpected BOSSA CSV header '%s' (expected '%s').", headerLine, strings.Join(cleanedHeader, ";"), strings.Join(BossaExpectedHeader, ";"))
	}
	var parsedRows []*BossaParsedRow
	nonTradeCounts := map[string]int{}
	for _, rr := range nonEmpty[1:] {
		lineNo := rr.line
		cols := rr.cols
		if len(cols) != len(BossaExpectedHeader) {
			return nil, bossaErrf("Line %d: expected %d semicolon-delimited columns, found %d.", lineNo, len(BossaExpectedHeader), len(cols))
		}
		rawDate, rawAccount, rawCurrency, rawTitle, rawAmount := cols[0], cols[1], cols[2], cols[3], cols[4]
		tradeDate, err := bossaParseDate(rawDate, lineNo)
		if err != nil {
			return nil, err
		}
		accountRaw := strings.TrimSpace(rawAccount)
		if accountRaw == "" {
			return nil, bossaErrf("Line %d: Rachunek cannot be blank.", lineNo)
		}
		currency, ok := normalizeCurrency(rawCurrency)
		if !ok {
			return nil, bossaErrf("Line %d: invalid currency '%s'.", lineNo, rawCurrency)
		}
		title := strings.TrimSpace(rawTitle)
		if title == "" {
			return nil, bossaErrf("Line %d: Tytuł operacji cannot be blank.", lineNo)
		}
		amount, err := bossaParseAmount(rawAmount, lineNo)
		if err != nil {
			return nil, err
		}
		taxWrapper := DetectBossaTaxWrapper(accountRaw)
		parsed, err := bossaParseOperationRow(lineNo, tradeDate, accountRaw, taxWrapper, currency, title, amount)
		if err != nil {
			return nil, err
		}
		if parsed.ExternalID == nil {
			sigKey := strings.Join([]string{tradeDate, accountRaw, currency, title, bossaFormatAmount2(amount)}, "\x00")
			occ := nonTradeCounts[sigKey]
			nonTradeCounts[sigKey] = occ + 1
			parsed.OccurrenceIndex = occ
			h := bossaComputeNonTradeHash(tradeDate, accountRaw, currency, title, amount, occ)
			parsed.ImportHash = &h
		}
		parsedRows = append(parsedRows, parsed)
	}
	bossaPairFxLegs(parsedRows)
	return parsedRows, nil
}
