package imports

import (
	"fmt"
	"regexp"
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
	bossaCent    = decimal.New(1, -2)
	bossaHundred = decimal.NewFromInt(100)
	bossaZero00  = decimal.New(0, -2)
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
		var fxTxType, warningText string
		if currency == fromCcy && amount.LessThan(decimal.Zero) {
			fxTxType = "FX_OUT"
		} else if currency == toCcy && amount.GreaterThan(decimal.Zero) {
			fxTxType = "FX_IN"
		} else if amount.LessThan(decimal.Zero) {
			fxTxType = "FX_OUT"
			warningText = fmt.Sprintf("FX outflow currency (%s) does not match %s.", currency, fromCcy)
		} else {
			fxTxType = "FX_IN"
			warningText = fmt.Sprintf("FX inflow currency (%s) does not match %s.", currency, toCcy)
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
		if titleCcy != currency {
			warnings = append(warnings, fmt.Sprintf("Currency mismatch between Waluta (%s) and title (%s).", currency, titleCcy))
		}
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
		if titleCcy != currency {
			warnings = append(warnings, fmt.Sprintf("Currency mismatch between Waluta (%s) and title (%s).", currency, titleCcy))
		}
		if amount.GreaterThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected negative Wartość for dividend reversal.")
		}
		row := base()
		row.TxType = sqlutil.StrPtr("DIVIDEND_REVERSAL")
		row.GrossAmount = amount
		row.Ticker = sqlutil.StrPtr(ticker)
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

func bossaPairFxLegs(rows []*BossaParsedRow) {
	type fxKey struct{ date, account, title string }
	unpaired := map[fxKey][]*BossaParsedRow{}
	counter := map[fxKey]int{}
	for _, row := range rows {
		if row.TxType == nil {
			continue
		}
		key := fxKey{row.TradeDate, row.AccountRaw, row.OperationTitle}
		switch *row.TxType {
		case "FX_OUT":
			unpaired[key] = append(unpaired[key], row)
		case "FX_IN":
			candidates := unpaired[key]
			if len(candidates) > 0 {
				outRow := candidates[0]
				unpaired[key] = candidates[1:]
				counter[key]++
				pairID := fmt.Sprintf("fx:%s:%s:%s->%s:%d", row.TradeDate, row.AccountRaw, bossaStrVal(row.FxFromCurrency), bossaStrVal(row.FxToCurrency), counter[key])
				outRow.FxPairID = sqlutil.StrPtr(pairID)
				row.FxPairID = sqlutil.StrPtr(pairID)
			} else if row.Warning == nil {
				row.Warning = sqlutil.StrPtr("Unpaired FX inflow leg (missing matching FX outflow).")
				row.Status = BossaRowStatusWarning
			}
		}
	}
	for _, candidates := range unpaired {
		for _, outRow := range candidates {
			if outRow.Warning == nil {
				outRow.Warning = sqlutil.StrPtr("Unpaired FX outflow leg (missing matching FX inflow).")
				outRow.Status = BossaRowStatusWarning
			}
		}
	}
}
