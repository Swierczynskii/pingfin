package imports

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

func xtbExtractAccountNumber(sheet *xtbSheet) string {
	for rowIdx := 1; rowIdx <= min(sheet.maxRow(), 8); rowIdx++ {
		label := strings.ToLower(sheet.formattedCell(rowIdx, 1))
		if label == "account number" {
			if val := xtbNormalizeID(sheet.formattedCell(rowIdx, 2)); val != "" {
				return val
			}
		}
	}
	return ""
}

func xtbExtractCurrencyFromOpenPositions(sheet *xtbSheet) string {
	for _, rowIdx := range []int{5, 6} {
		if rowIdx <= sheet.maxRow() {
			if val, ok := normalizeCurrency(sheet.formattedCell(rowIdx, 4)); ok {
				return val
			}
		}
	}
	for rowIdx := 1; rowIdx <= min(sheet.maxRow(), 10); rowIdx++ {
		for colIdx := 1; colIdx <= 6; colIdx++ {
			header := strings.ToLower(sheet.formattedCell(rowIdx, colIdx))
			if header == "currency" && rowIdx+1 <= sheet.maxRow() {
				if candidate, ok := normalizeCurrency(sheet.formattedCell(rowIdx+1, colIdx)); ok {
					return candidate
				}
			}
		}
	}
	return ""
}

func xtbExtractFilenameMeta(filename string) (ccy, account string) {
	if filename == "" {
		return "", ""
	}
	stem := filename
	if idx := strings.LastIndex(stem, "/"); idx >= 0 {
		stem = stem[idx+1:]
	}
	if idx := strings.LastIndex(stem, `\`); idx >= 0 {
		stem = stem[idx+1:]
	}
	m := xtbFilenameMetaRe.FindStringSubmatch(stem)
	if m == nil {
		return "", ""
	}
	if c, ok := normalizeCurrency(m[1]); ok {
		ccy = c
	}
	return ccy, m[2]
}

func xtbLocateCashOpsHeader(sheet *xtbSheet) (int, map[string]int, error) {
	for rowIdx := 1; rowIdx <= min(sheet.maxRow(), 15); rowIdx++ {
		headers := map[string]int{}
		maxCol := sheet.rowWidth(rowIdx)
		for colIdx := 1; colIdx <= maxCol; colIdx++ {
			label := sheet.formattedCell(rowIdx, colIdx)
			if label != "" {
				headers[strings.ToLower(label)] = colIdx
			}
		}
		if _, hasType := headers["type"]; hasType {
			if _, hasTime := headers["time"]; hasTime {
				if _, hasAmount := headers["amount"]; hasAmount {
					if _, hasID := headers["id"]; hasID {
						return rowIdx, headers, nil
					}
				}
			}
		}
	}
	return 0, nil, xtbParseErr("Could not locate 'Cash Operations' column header row (Type, Time, Amount, ID).")
}

func xtbBuildImportHash(accountNumber, opID, txType, tradeDate, rawTicker string, quantity, price, netAmount decimal.Decimal, currency string) string {
	payload := strings.Join([]string{
		"xtb",
		accountNumber,
		opID,
		txType,
		tradeDate,
		rawTicker,
		strconv.FormatInt(money.DecimalToScaledInt(quantity, money.ScaleE8), 10),
		strconv.FormatInt(money.DecimalToScaledInt(price, money.ScaleMicros), 10),
		strconv.FormatInt(money.DecimalToScaledInt(netAmount, money.ScaleMinor), 10),
		currency,
	}, "|")
	return sha256Hex(payload)
}

func xtbFormatNotes(rawType, timestampUTC, positionID, comment string) string {
	parts := []string{"XTB " + rawType, "[" + timestampUTC + "]"}
	if positionID != "" {
		parts = append(parts, "[pos="+positionID+"]")
	}
	prefix := strings.Join(parts, " ")
	if comment != "" {
		return prefix + ": " + comment
	}
	return prefix
}

func xtbInferCurrencyFromComments(sheet *xtbSheet, headerRow int, colMap map[string]int) string {
	commentCol, ok := colMap["comment"]
	if !ok {
		return ""
	}
	for rowIdx := headerRow + 1; rowIdx <= sheet.maxRow(); rowIdx++ {
		comment := sheet.formattedCell(rowIdx, commentCol)
		if comment == "" {
			continue
		}
		if m := xtbDividendCommentRe.FindStringSubmatch(comment); m != nil {
			return strings.ToUpper(m[2])
		}
		if m := xtbWHTCommentRe.FindStringSubmatch(comment); m != nil {
			return strings.ToUpper(m[2])
		}
	}
	return ""
}

func xtbColOr(colMap map[string]int, name string, fallback int) int {
	if col, ok := colMap[name]; ok {
		return col
	}
	return fallback
}

func ParseXTBXLSX(content []byte, filename string) (*XTBParsedWorkbook, error) {
	if len(content) == 0 {
		return nil, xtbParseErr("Uploaded XTB file is empty.")
	}
	if err := xtbCheckZipLimits(content); err != nil {
		return nil, err
	}
	workbook, err := xtbOpenWorkbook(content)
	if err != nil {
		return nil, err
	}

	sheetList := workbook.SheetNames()
	if !slices.Contains(sheetList, "Cash Operations") {
		return nil, xtbParseErr("Workbook is missing the required 'Cash Operations' sheet.")
	}
	cashSheet, err := xtbLoadSheet(workbook, "Cash Operations")
	if err != nil {
		return nil, err
	}
	var openSheet, closedSheet *xtbSheet
	if slices.Contains(sheetList, "Open Positions") {
		if openSheet, err = xtbLoadSheet(workbook, "Open Positions"); err != nil {
			return nil, err
		}
	}
	if slices.Contains(sheetList, "Closed Positions") {
		if closedSheet, err = xtbLoadSheet(workbook, "Closed Positions"); err != nil {
			return nil, err
		}
	}

	filenameCcy, filenameAccount := xtbExtractFilenameMeta(filename)
	accountNumber := xtbExtractAccountNumber(cashSheet)
	if accountNumber == "" && openSheet != nil {
		accountNumber = xtbExtractAccountNumber(openSheet)
	}
	if accountNumber == "" && closedSheet != nil {
		accountNumber = xtbExtractAccountNumber(closedSheet)
	}
	if accountNumber == "" {
		accountNumber = filenameAccount
	}
	if accountNumber == "" {
		return nil, xtbParseErr("Could not determine XTB account number from workbook metadata or filename.")
	}

	headerRow, colMap, err := xtbLocateCashOpsHeader(cashSheet)
	if err != nil {
		return nil, err
	}

	accountCurrency := ""
	if openSheet != nil {
		accountCurrency = xtbExtractCurrencyFromOpenPositions(openSheet)
	}
	if accountCurrency == "" {
		accountCurrency = filenameCcy
	}
	if accountCurrency == "" {
		accountCurrency = xtbInferCurrencyFromComments(cashSheet, headerRow, colMap)
	}
	if accountCurrency == "" {
		return nil, xtbParseErr("Could not determine account currency from 'Open Positions!D5', filename prefix, or dividend comments.")
	}

	var metaDateFrom, metaDateTo string
	for rowIdx := 1; rowIdx < headerRow; rowIdx++ {
		label := strings.ToLower(cashSheet.formattedCell(rowIdx, 1))
		if strings.HasPrefix(label, "date from") {
			metaDateFrom = xtbParseOptionalMetaDate(cashSheet.formattedCell(rowIdx, 2), cashSheet.rawCell(rowIdx, 2))
		} else if strings.HasPrefix(label, "date to") {
			metaDateTo = xtbParseOptionalMetaDate(cashSheet.formattedCell(rowIdx, 2), cashSheet.rawCell(rowIdx, 2))
		}
	}

	openProductHint := ""
	if openSheet != nil {
		openProductHint = openSheet.formattedCell(5, 1)
	}
	taxWrapper := xtbDetectTaxWrapper(filename, accountNumber, openProductHint)

	rows, warnings, skippedFooterRows, err := xtbParseCashOpsRows(cashSheet, headerRow, colMap, accountNumber, accountCurrency)
	if err != nil {
		return nil, err
	}

	return &XTBParsedWorkbook{
		AccountNumber:     accountNumber,
		Currency:          accountCurrency,
		TaxWrapper:        taxWrapper,
		Filename:          filename,
		DateFrom:          metaDateFrom,
		DateTo:            metaDateTo,
		Rows:              rows,
		Warnings:          warnings,
		SkippedFooterRows: skippedFooterRows,
	}, nil
}

func xtbParseCashOpsRows(cashSheet *xtbSheet, headerRow int, colMap map[string]int, accountNumber, accountCurrency string) ([]*XTBParsedRow, []string, int, error) {
	typeCol := colMap["type"]
	instCol := xtbColOr(colMap, "instrument", 2)
	tickerCol := xtbColOr(colMap, "ticker", 3)
	catCol := xtbColOr(colMap, "category", 4)
	timeCol := colMap["time"]
	amountCol := colMap["amount"]
	idCol := colMap["id"]
	commentCol := xtbColOr(colMap, "comment", 8)
	posCol := xtbColOr(colMap, "position id", 10)

	var rows []*XTBParsedRow
	warnings := []string{}
	skippedFooterRows := 0

	for rowIdx := headerRow + 1; rowIdx <= cashSheet.maxRow(); rowIdx++ {
		rawType := cashSheet.formattedCell(rowIdx, typeCol)
		instName := cashSheet.formattedCell(rowIdx, instCol)
		rawTickerCell := cashSheet.formattedCell(rowIdx, tickerCol)
		category := cashSheet.formattedCell(rowIdx, catCol)
		timeFormatted := cashSheet.formattedCell(rowIdx, timeCol)
		timeRaw := cashSheet.rawCell(rowIdx, timeCol)
		amountFormatted := cashSheet.formattedCell(rowIdx, amountCol)
		amountRaw := cashSheet.rawCell(rowIdx, amountCol)
		opID := xtbNormalizeID(cashSheet.formattedCell(rowIdx, idCol))
		comment := cashSheet.formattedCell(rowIdx, commentCol)
		positionID := xtbNormalizeID(cashSheet.formattedCell(rowIdx, posCol))

		if rawType == "" && instName == "" && rawTickerCell == "" &&
			timeFormatted == "" && timeRaw == "" &&
			amountFormatted == "" && amountRaw == "" && opID == "" {
			continue
		}
		if strings.ToLower(rawType) == "total" {
			skippedFooterRows++
			continue
		}

		if timeFormatted == "" && timeRaw == "" {
			return nil, nil, 0, xtbParseErr("Row %d: missing Time value.", rowIdx)
		}
		tradeDate, timestampUTC, ok := xtbParseTimeValue(timeFormatted, timeRaw)
		if !ok {
			display := firstNonEmpty(timeFormatted, timeRaw)
			return nil, nil, 0, xtbParseErr("Row %d: invalid Time value '%s'.", rowIdx, display)
		}

		amountText := firstNonEmpty(amountRaw, amountFormatted)
		amountDec, err := xtbParseDecimalCell(amountText, 2, fmt.Sprintf("Amount (row %d)", rowIdx))
		if err != nil {
			return nil, nil, 0, err
		}

		if opID == "" {
			opID = fmt.Sprintf("row-%d", rowIdx)
			warnings = append(warnings, fmt.Sprintf("Row %d: missing Cash Operations ID; using synthetic '%s'.", rowIdx, opID))
		}

		classified := xtbClassifyOperation(rawType, amountDec, comment, rawTickerCell, rowIdx)
		effectiveTicker := classified.effectiveTicker

		ticker, exchangeMIC, yfSymbol, instCcy := xtbResolveTicker(effectiveTicker)
		if instCcy == nil && effectiveTicker != "" {
			c := accountCurrency
			instCcy = &c
		}
		if m := xtbDividendCommentRe.FindStringSubmatch(comment); m != nil {
			c := strings.ToUpper(m[2])
			instCcy = &c
		} else if m := xtbWHTCommentRe.FindStringSubmatch(comment); m != nil {
			c := strings.ToUpper(m[2])
			instCcy = &c
		}

		isSkipped := classified.txType == nil
		if classified.warning != nil {
			warnings = append(warnings, *classified.warning)
		}

		externalID := fmt.Sprintf("xtb:%s:%s", accountNumber, opID)
		importHash := ""
		if classified.txType != nil {
			importHash = xtbBuildImportHash(
				accountNumber, opID, *classified.txType, tradeDate, effectiveTicker,
				classified.quantity, classified.price, classified.netAmount, accountCurrency,
			)
		}

		rows = append(rows, &XTBParsedRow{
			RowNumber:          rowIdx,
			OpID:               opID,
			RawType:            rawType,
			TxType:             classified.txType,
			TradeDate:          tradeDate,
			TimestampUTC:       timestampUTC,
			InstrumentName:     instName,
			RawTicker:          effectiveTicker,
			Ticker:             ticker,
			ExchangeMIC:        exchangeMIC,
			YfinanceSymbol:     yfSymbol,
			InstrumentCurrency: instCcy,
			Category:           strings.ToUpper(category),
			Quantity:           classified.quantity,
			Price:              classified.price,
			GrossAmount:        classified.grossAmount,
			Fee:                classified.fee,
			Tax:                classified.tax,
			NetAmount:          classified.netAmount,
			Currency:           accountCurrency,
			Comment:            comment,
			PositionID:         positionID,
			ExternalID:         externalID,
			ImportHash:         importHash,
			Notes:              xtbFormatNotes(rawType, timestampUTC, positionID, comment),
			IsDuplicate:        false,
			IsSkipped:          isSkipped,
			Warning:            classified.warning,
		})
	}
	if rows == nil {
		rows = []*XTBParsedRow{}
	}
	return rows, warnings, skippedFooterRows, nil
}
