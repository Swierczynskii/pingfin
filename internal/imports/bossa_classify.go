package imports

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/sqlutil"
)

var (
	bossaTaxWrapperRE    = regexp.MustCompile(`\b(IKZE|IKE|OKI)\b`)
	bossaDepositRE       = regexp.MustCompile(`^Przelew do DM BOŚ$`)
	bossaBuyRE           = regexp.MustCompile(`^Rozliczenie transakcji kupna: (?P<name>.+?) \((?P<isin>[A-Z0-9]{12})\) (?P<ticker>\S+) (?P<qty>\d+(?:\.\d+)?) x (?P<price>\d+(?:\.\d+)?) (?P<ccy>[A-Z]{3}) nr (?P<orderid>[A-Z0-9]+)$`)
	bossaSellRE          = regexp.MustCompile(`^Rozliczenie transakcji sprzedaży: (?P<name>.+?) \((?P<isin>[A-Z0-9]{12})\) (?P<ticker>\S+) (?P<qty>\d+(?:\.\d+)?) x (?P<price>\d+(?:\.\d+)?) (?P<ccy>[A-Z]{3}) nr (?P<orderid>[A-Z0-9]+)$`)
	bossaFXRE            = regexp.MustCompile(`^Wymiana waluty (?P<fromccy>[A-Z]{3})/(?P<toccy>[A-Z]{3}) (?P<rate>\d+(?:\.\d+)?)$`)
	bossaDividendGrossRE = regexp.MustCompile(`^Wypłata dywidendy (?P<symbol>\S+)$`)
	bossaDividendNetRE   = regexp.MustCompile(`^Wypłata dywidendy netto (?P<ticker>\S+) (?P<netpct>\d+(?:\.\d+)?)% (?P<ccy>[A-Z]{3})$`)
	bossaDividendRevRE   = regexp.MustCompile(`^Odwołanie przez emitenta wypłaconej dywidendy (?P<ticker>\S+) (?P<ccy>[A-Z]{3})$`)
)

var (
	bossaCent                      = decimal.New(1, -2)
	bossaHundred                   = decimal.NewFromInt(100)
	bossaZero00                    = decimal.New(0, -2)
	bossaFxRelativeTolerance       = decimal.RequireFromString("0.0001")
	bossaFxRateAbsoluteTolerance   = decimal.RequireFromString("0.0001")
	bossaFxAmountAbsoluteTolerance = decimal.RequireFromString("0.05")
)

func DetectBossaTaxWrapper(accountRaw string) string {
	upper := strings.ToUpper(strings.TrimSpace(accountRaw))
	if m := bossaTaxWrapperRE.FindStringSubmatch(upper); m != nil {
		return m[1]
	}
	return "STANDARD"
}

func bossaCanonicalAccountName(accountRaw string) string {
	cleaned := strings.TrimSpace(accountRaw)
	if strings.HasPrefix(strings.ToUpper(cleaned), "BOSSA") {
		return cleaned
	}
	return "BOSSA " + cleaned
}

func bossaComputeImpliedCommission(isBuy bool, qty, price, amount decimal.Decimal) (decimal.Decimal, decimal.Decimal) {
	rawGross := qty.Mul(price)
	grossRounded := rawGross.Round(2)
	var rawDiff decimal.Decimal
	if isBuy {
		rawDiff = amount.Abs().Sub(rawGross)
	} else {
		rawDiff = rawGross.Sub(amount)
	}
	if rawDiff.Abs().LessThan(bossaCent) {
		return grossRounded, bossaZero00
	}
	var diffRounded decimal.Decimal
	if isBuy {
		diffRounded = amount.Abs().Sub(grossRounded)
	} else {
		diffRounded = grossRounded.Sub(amount)
	}
	fee := diffRounded
	if fee.LessThan(decimal.Zero) {
		fee = decimal.Zero
	}
	if fee.Equal(decimal.Zero) {
		return grossRounded, bossaZero00
	}
	return grossRounded, fee.Round(2)
}

func bossaComputeNonTradeHash(tradeDate, accountRaw, currency, operationTitle string, amount decimal.Decimal, occurrenceIndex int) string {
	payload := fmt.Sprintf("bossa:v1|%s|%s|%s|%s|%s|%d", tradeDate, accountRaw, currency, operationTitle, bossaFormatAmount2(amount), occurrenceIndex)
	return sha256Hex(payload)
}

func bossaParseOperationRow(rowNumber int, tradeDate, accountRaw, taxWrapper, currency, title string, amount decimal.Decimal) (*BossaParsedRow, error) {
	base := func() *BossaParsedRow {
		return &BossaParsedRow{
			RowNumber: rowNumber, TradeDate: tradeDate, AccountRaw: accountRaw,
			TaxWrapper: taxWrapper, Currency: currency, OperationTitle: title,
			Amount: amount, Quantity: decimal.Zero, UnitPrice: decimal.Zero,
			GrossAmount: decimal.Zero, Fee: decimal.Zero, Tax: decimal.Zero,
			NetAmount: amount, Status: BossaRowStatusNew,
		}
	}
	if bossaDepositRE.MatchString(title) {
		row := base()
		row.TxType = sqlutil.StrPtr("DEPOSIT")
		row.GrossAmount = amount
		if amount.LessThanOrEqual(decimal.Zero) {
			row.Warning = sqlutil.StrPtr("Expected positive Wartość for cash deposit.")
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	buyMatch := bossaBuyRE.FindStringSubmatch(title)
	var tradeMatch []string
	var isBuy bool
	var txType string
	if buyMatch != nil {
		isBuy = true
		tradeMatch = buyMatch
		txType = "BUY"
	} else if sellMatch := bossaSellRE.FindStringSubmatch(title); sellMatch != nil {
		tradeMatch = sellMatch
		txType = "SELL"
	}
	if tradeMatch != nil {
		qty, err := bossaParseDotDecimal(tradeMatch[bossaBuyRE.SubexpIndex("qty")], "quantity", 8, rowNumber)
		if err != nil {
			return nil, err
		}
		price, err := bossaParseDotDecimal(tradeMatch[bossaBuyRE.SubexpIndex("price")], "unit_price", 6, rowNumber)
		if err != nil {
			return nil, err
		}
		titleCcy := tradeMatch[bossaBuyRE.SubexpIndex("ccy")]
		orderID := tradeMatch[bossaBuyRE.SubexpIndex("orderid")]
		grossRounded, fee := bossaComputeImpliedCommission(isBuy, qty, price, amount)
		var warnings []string
		if titleCcy != currency {
			warnings = append(warnings, fmt.Sprintf("Currency mismatch between Waluta (%s) and title (%s).", currency, titleCcy))
		}
		if isBuy && amount.GreaterThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected negative Wartość for buy trade.")
		}
		if !isBuy && amount.LessThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected positive Wartość for sell trade.")
		}
		row := base()
		row.TxType = sqlutil.StrPtr(txType)
		row.Quantity = qty
		row.UnitPrice = price
		row.GrossAmount = grossRounded
		row.Fee = fee
		row.InstrumentName = sqlutil.StrPtr(strings.TrimSpace(tradeMatch[bossaBuyRE.SubexpIndex("name")]))
		row.ISIN = sqlutil.StrPtr(tradeMatch[bossaBuyRE.SubexpIndex("isin")])
		row.Ticker = sqlutil.StrPtr(tradeMatch[bossaBuyRE.SubexpIndex("ticker")])
		row.titleCurrency = titleCcy
		row.OrderID = sqlutil.StrPtr(orderID)
		row.ExternalID = sqlutil.StrPtr("bossa:order:" + orderID)
		if w := bossaJoinWarnings(warnings); w != nil {
			row.Warning = w
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	if fxMatch := bossaFXRE.FindStringSubmatch(title); fxMatch != nil {
		fromCcy := fxMatch[bossaFXRE.SubexpIndex("fromccy")]
		toCcy := fxMatch[bossaFXRE.SubexpIndex("toccy")]
		rate, err := bossaParseDotDecimal(fxMatch[bossaFXRE.SubexpIndex("rate")], "fx_rate", 6, rowNumber)
		if err != nil {
			return nil, err
		}
		if rate.LessThanOrEqual(decimal.Zero) {
			return nil, bossaErrf("Row %d: FX rate must be positive.", rowNumber)
		}
		matchesTitlePair := currency == fromCcy || currency == toCcy
		var fxTxType, warningText string
		if amount.LessThan(decimal.Zero) {
			fxTxType = "FX_OUT"
			if !matchesTitlePair {
				warningText = fmt.Sprintf("FX outflow currency (%s) does not match %s/%s.", currency, fromCcy, toCcy)
			}
		} else {
			fxTxType = "FX_IN"
			if !matchesTitlePair {
				warningText = fmt.Sprintf("FX inflow currency (%s) does not match %s/%s.", currency, fromCcy, toCcy)
			}
		}
		row := base()
		row.TxType = sqlutil.StrPtr(fxTxType)
		row.GrossAmount = amount
		row.FxRate = bossaDecPtr(rate)
		row.FxFromCurrency = sqlutil.StrPtr(fromCcy)
		row.FxToCurrency = sqlutil.StrPtr(toCcy)
		if warningText != "" {
			row.Warning = sqlutil.StrPtr(warningText)
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	if m := bossaDividendNetRE.FindStringSubmatch(title); m != nil {
		ticker := m[bossaDividendNetRE.SubexpIndex("ticker")]
		titleCcy := m[bossaDividendNetRE.SubexpIndex("ccy")]
		netPct, err := bossaParseDotDecimal(m[bossaDividendNetRE.SubexpIndex("netpct")], "netpct", 4, rowNumber)
		if err != nil {
			return nil, err
		}
		var warnings []string
		if amount.LessThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected positive Wartość for dividend.")
		}
		var gross, tax decimal.Decimal
		if netPct.GreaterThan(decimal.Zero) && netPct.LessThanOrEqual(bossaHundred) && amount.GreaterThan(decimal.Zero) {
			gross = amount.Div(netPct.Div(bossaHundred)).Round(2)
			if gross.LessThan(amount) {
				gross = amount
			}
			tax = gross.Sub(amount).Round(2)
		} else {
			gross = amount
			tax = bossaZero00
			if netPct.LessThanOrEqual(decimal.Zero) || netPct.GreaterThan(bossaHundred) {
				warnings = append(warnings, fmt.Sprintf("Unexpected net dividend percentage (%s%%).", bossaFormatDecimalPreserve(netPct)))
			}
		}
		row := base()
		row.TxType = sqlutil.StrPtr("DIVIDEND")
		row.GrossAmount = gross
		row.Tax = tax
		row.Ticker = sqlutil.StrPtr(ticker)
		row.titleCurrency = titleCcy
		row.DividendNetPct = bossaDecPtr(netPct)
		if w := bossaJoinWarnings(warnings); w != nil {
			row.Warning = w
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	if m := bossaDividendGrossRE.FindStringSubmatch(title); m != nil {
		row := base()
		row.TxType = sqlutil.StrPtr("DIVIDEND")
		row.GrossAmount = amount
		row.Ticker = sqlutil.StrPtr(m[bossaDividendGrossRE.SubexpIndex("symbol")])
		if amount.LessThanOrEqual(decimal.Zero) {
			row.Warning = sqlutil.StrPtr("Expected positive Wartość for dividend.")
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	if m := bossaDividendRevRE.FindStringSubmatch(title); m != nil {
		ticker := m[bossaDividendRevRE.SubexpIndex("ticker")]
		titleCcy := m[bossaDividendRevRE.SubexpIndex("ccy")]
		var warnings []string
		if amount.GreaterThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected negative Wartość for dividend reversal.")
		}
		row := base()
		row.TxType = sqlutil.StrPtr("DIVIDEND_REVERSAL")
		row.GrossAmount = amount
		row.Ticker = sqlutil.StrPtr(ticker)
		row.titleCurrency = titleCcy
		if w := bossaJoinWarnings(warnings); w != nil {
			row.Warning = w
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	row := base()
	row.TxType = nil
	row.Status = BossaRowStatusWarning
	row.Warning = sqlutil.StrPtr(fmt.Sprintf("Unrecognized BOSSA operation: %s", title))
	return row, nil
}

func bossaAppendWarning(row *BossaParsedRow, warning string) {
	if row.Warning != nil && strings.TrimSpace(*row.Warning) != "" {
		row.Warning = sqlutil.StrPtr(strings.TrimSpace(*row.Warning + " " + warning))
	} else {
		row.Warning = sqlutil.StrPtr(warning)
	}
	row.Status = BossaRowStatusWarning
}

func bossaApplyDividendCurrencyWarnings(rows []*BossaParsedRow) {
	instrumentCurrencies := map[string]map[string]bool{}
	for _, row := range rows {
		if row.TxType == nil || row.Ticker == nil || row.titleCurrency == "" {
			continue
		}
		if *row.TxType != "BUY" && *row.TxType != "SELL" {
			continue
		}
		key := strings.ToUpper(bossaStrVal(row.Ticker))
		if instrumentCurrencies[key] == nil {
			instrumentCurrencies[key] = map[string]bool{}
		}
		instrumentCurrencies[key][row.titleCurrency] = true
	}
	for _, row := range rows {
		if row.TxType == nil || row.titleCurrency == "" || row.titleCurrency == row.Currency {
			continue
		}
		if *row.TxType != "DIVIDEND" && *row.TxType != "DIVIDEND_REVERSAL" {
			continue
		}
		key := strings.ToUpper(bossaStrVal(row.Ticker))
		known := instrumentCurrencies[key]
		if len(known) == 0 || known[row.titleCurrency] {
			continue
		}
		bossaAppendWarning(row, fmt.Sprintf("Currency mismatch between Waluta (%s) and title (%s).", row.Currency, row.titleCurrency))
	}
}

type bossaFxPairKey struct {
	date    string
	account string
	fromCcy string
	toCcy   string
}

func bossaFxCurrency(row *BossaParsedRow) string {
	return strings.ToUpper(strings.TrimSpace(row.Currency))
}

func bossaFxTolerance(base, minimum decimal.Decimal) decimal.Decimal {
	tol := base.Abs().Mul(bossaFxRelativeTolerance)
	if tol.LessThan(minimum) {
		return minimum
	}
	return tol
}

func bossaFxConversionMultiplier(row *BossaParsedRow, fromCcy, toCcy string) (decimal.Decimal, bool) {
	if row.FxRate == nil || !row.FxRate.IsPositive() || fromCcy == "" || toCcy == "" || fromCcy == toCcy {
		return decimal.Zero, false
	}
	rate := *row.FxRate
	one := decimal.NewFromInt(1)
	titleFrom := bossaStrVal(row.FxFromCurrency)
	titleTo := bossaStrVal(row.FxToCurrency)
	sameOrder := titleFrom == fromCcy && titleTo == toCcy
	reverseOrder := titleFrom == toCcy && titleTo == fromCcy
	if !sameOrder && !reverseOrder {
		return decimal.Zero, false
	}
	if fromCcy == "PLN" && toCcy != "PLN" {
		return one.Div(rate), true
	}
	if fromCcy != "PLN" && toCcy == "PLN" {
		return rate, true
	}
	if sameOrder {
		return rate, true
	}
	return one.Div(rate), true
}

func bossaFxLegsCompatible(outRow, inRow *BossaParsedRow) (decimal.Decimal, bool) {
	outCcy := bossaFxCurrency(outRow)
	inCcy := bossaFxCurrency(inRow)
	if outCcy == "" || inCcy == "" || outCcy == inCcy {
		return decimal.Zero, false
	}
	outRate, ok := bossaFxConversionMultiplier(outRow, outCcy, inCcy)
	if !ok {
		return decimal.Zero, false
	}
	inRate, ok := bossaFxConversionMultiplier(inRow, outCcy, inCcy)
	if !ok {
		return decimal.Zero, false
	}
	rateDiff := outRate.Sub(inRate).Abs()
	if rateDiff.GreaterThan(bossaFxTolerance(outRate, bossaFxRateAbsoluteTolerance)) {
		return decimal.Zero, false
	}
	inAmount := inRow.Amount.Abs()
	expected := outRow.Amount.Abs().Mul(outRate)
	amountDiff := expected.Sub(inAmount).Abs()
	if amountDiff.GreaterThan(bossaFxTolerance(inAmount, bossaFxAmountAbsoluteTolerance)) {
		return decimal.Zero, false
	}
	return rateDiff.Add(amountDiff), true
}

type bossaFxGroupKey struct {
	date    string
	account string
}

type bossaFxCandidate struct {
	key    bossaFxPairKey
	outPos int
	inPos  int
	outRow *BossaParsedRow
	inRow  *BossaParsedRow
	score  decimal.Decimal
}

func bossaPairFxLegs(rows []*BossaParsedRow) {
	outGroups := map[bossaFxGroupKey][]int{}
	inGroups := map[bossaFxGroupKey][]int{}
	for i, row := range rows {
		if row.TxType == nil {
			continue
		}
		groupKey := bossaFxGroupKey{date: row.TradeDate, account: row.AccountRaw}
		switch *row.TxType {
		case "FX_OUT":
			outGroups[groupKey] = append(outGroups[groupKey], i)
		case "FX_IN":
			inGroups[groupKey] = append(inGroups[groupKey], i)
		}
	}
	var candidates []bossaFxCandidate
	for groupKey, inIdxs := range inGroups {
		outIdxs := outGroups[groupKey]
		for _, outPos := range outIdxs {
			outRow := rows[outPos]
			for _, inPos := range inIdxs {
				inRow := rows[inPos]
				score, ok := bossaFxLegsCompatible(outRow, inRow)
				if !ok {
					continue
				}
				key := bossaFxPairKey{
					date:    outRow.TradeDate,
					account: outRow.AccountRaw,
					fromCcy: bossaFxCurrency(outRow),
					toCcy:   bossaFxCurrency(inRow),
				}
				candidates = append(candidates, bossaFxCandidate{
					key: key, outPos: outPos, inPos: inPos, outRow: outRow, inRow: inRow, score: score,
				})
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].score.Equal(candidates[j].score) {
			return candidates[i].score.LessThan(candidates[j].score)
		}
		if candidates[i].outPos != candidates[j].outPos {
			return candidates[i].outPos < candidates[j].outPos
		}
		return candidates[i].inPos < candidates[j].inPos
	})
	matchedOut := map[int]bool{}
	matchedIn := map[int]bool{}
	counter := map[bossaFxPairKey]int{}
	for _, candidate := range candidates {
		if matchedOut[candidate.outPos] || matchedIn[candidate.inPos] {
			continue
		}
		matchedOut[candidate.outPos] = true
		matchedIn[candidate.inPos] = true
		counter[candidate.key]++
		pairID := fmt.Sprintf("fx:%s:%s:%s->%s:%d", candidate.key.date, candidate.key.account, candidate.key.fromCcy, candidate.key.toCcy, counter[candidate.key])
		candidate.outRow.FxPairID = sqlutil.StrPtr(pairID)
		candidate.inRow.FxPairID = sqlutil.StrPtr(pairID)
	}
	for i, row := range rows {
		if row.TxType == nil {
			continue
		}
		switch *row.TxType {
		case "FX_IN":
			if !matchedIn[i] && row.Warning == nil {
				row.Warning = sqlutil.StrPtr("Unpaired FX inflow leg (missing matching FX outflow).")
				row.Status = BossaRowStatusWarning
			}
		case "FX_OUT":
			if !matchedOut[i] && row.Warning == nil {
				row.Warning = sqlutil.StrPtr("Unpaired FX outflow leg (missing matching FX inflow).")
				row.Status = BossaRowStatusWarning
			}
		}
	}
}
