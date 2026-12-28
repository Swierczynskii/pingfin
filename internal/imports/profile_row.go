package imports

import (
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

func parseProfileRow(profile BrokerProfile, filename string, rowNumber int, row []string, cols profileColumnIdx) *CanonicalRow {
	canonical := &CanonicalRow{
		RowNumber:  rowNumber,
		SourceFile: filename,
		SourceSlug: profile.SourceSlug,
		BrokerName: profile.BrokerName,
		Status:     RowStatusNew,
	}
	var warnings []string
	addWarn := func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	}
	if dateRaw := profileCell(row, cols.tradeDate); dateRaw == "" {
		addWarn("missing date")
	} else if date, err := parseProfileDate(dateRaw, profile.DateLayouts); err != nil {
		addWarn("%v", err)
	} else {
		canonical.TradeDate = date
	}
	actionRaw := profileCell(row, cols.action)
	txType, mapped := mapProfileAction(actionRaw, profile.ActionMap, profile.DefaultTxType)
	if mapped {
		canonical.TxType = txType
	} else {
		addWarn("unrecognized action %q", actionRaw)
	}

	canonical.Ticker = profileCell(row, cols.ticker)
	canonical.InstrumentName = profileCell(row, cols.instrumentName)
	if canonical.InstrumentName == "" {
		canonical.InstrumentName = canonical.Ticker
	}
	if canonical.Ticker == "" {
		canonical.Ticker = canonical.InstrumentName
	}
	canonical.ISIN = profileCell(row, cols.isin)
	canonical.ExchangeMIC = resolveProfileExchange(profileCell(row, cols.exchange), profile)
	if acRaw := profileCell(row, cols.assetClass); acRaw != "" {
		ac := strings.ToUpper(acRaw)
		switch ac {
		case "EQUITY", "ETF", "BOND_ETF", "REIT", "COMMODITY", "CRYPTO", "OTHER":
			canonical.AssetClass = ac
		default:
			addWarn("invalid asset class %q", acRaw)
		}
	}
	canonical.AccountName = firstNonEmpty(profileCell(row, cols.account), profile.DefaultAccountName, profile.Name)
	twRaw := profileCell(row, cols.taxWrapper)
	if twRaw != "" {
		tw := strings.ToUpper(twRaw)
		switch tw {
		case "STANDARD", "IKE", "IKZE", "OKI":
			canonical.TaxWrapper = tw
		default:
			addWarn("invalid tax wrapper %q", twRaw)
		}
	}
	accCcyRaw := firstNonEmpty(profileCell(row, cols.accountCurrency), profile.DefaultCurrency)
	if ccy, ok := normalizeCurrency(accCcyRaw); ok {
		canonical.AccountCurrency = ccy
	} else if accCcyRaw != "" {
		addWarn("invalid account currency %q", accCcyRaw)
	}
	canonical.Notes = profileCell(row, cols.notes)
	canonical.ExternalID = profileCell(row, cols.externalID)

	maxAbsForField := map[string]decimal.Decimal{
		"quantity":     decimal.RequireFromString("10000000000"),
		"unit_price":   decimal.RequireFromString("1000000000000"),
		"gross_amount": decimal.RequireFromString("1000000000000000"),
		"fee":          decimal.RequireFromString("1000000000000000"),
		"tax":          decimal.RequireFromString("1000000000000000"),
		"net_amount":   decimal.RequireFromString("1000000000000000"),
		"fx_rate":      decimal.RequireFromString("1000000000"),
	}
	parseCell := func(idx int, field string) (decimal.Decimal, bool, bool) {
		raw := profileCell(row, idx)
		if idx < 0 || raw == "" {
			return decimal.Zero, false, true
		}
		d, err := parseProfileDecimal(raw, profile.DecimalLocale)
		if err != nil {
			addWarn("invalid %s %q", field, raw)
			return decimal.Zero, true, false
		}
		if max, ok := maxAbsForField[field]; ok && d.Abs().GreaterThan(max) {
			addWarn("invalid %s %q", field, raw)
			return decimal.Zero, true, false
		}
		return d, true, true
	}
	qty, _, qtyOK := parseCell(cols.quantity, "quantity")
	price, _, priceOK := parseCell(cols.unitPrice, "unit_price")
	grossRaw, _, _ := parseCell(cols.grossAmount, "gross_amount")
	feeRaw, _, _ := parseCell(cols.fee, "fee")
	taxRaw, _, _ := parseCell(cols.tax, "tax")
	netRaw, netPresent, netOK := parseCell(cols.netAmount, "net_amount")
	fxRaw, fxPresent, fxOK := parseCell(cols.fxRate, "fx_rate")

	rawCurrency := firstNonEmpty(profileCell(row, cols.currency), profile.DefaultCurrency, "PLN")
	outputCurrency := rawCurrency
	rowTransform, hasRowTransform := lookupCurrencyTransform(profile.CurrencyTransforms, rawCurrency)
	if hasRowTransform {
		outputCurrency = rowTransform.To
	}
	outputNorm, outputOK := normalizeCurrency(outputCurrency)
	if outputOK {
		canonical.Currency = outputNorm
	} else {
		addWarn("invalid currency %q", rawCurrency)
		canonical.Currency = "PLN"
	}
	transformDivisor := func(tr CurrencyTransform, label string) *decimal.Decimal {
		divisor, err := decimal.NewFromString(strings.TrimSpace(tr.Divisor))
		if err != nil || divisor.LessThan(decimal.NewFromInt(1)) {
			addWarn("invalid currency transform divisor for %s", label)
			return nil
		}
		toNorm, toOK := normalizeCurrency(tr.To)
		if !toOK || !outputOK || toNorm != outputNorm {
			addWarn("%s currency converts to %s but row currency is %s", label, tr.To, rawCurrency)
			return nil
		}
		return &divisor
	}
	if hasRowTransform {
		if divisor := transformDivisor(rowTransform, "row"); divisor != nil {
			grossRaw = applyDivided(grossRaw, *divisor)
			taxRaw = applyDivided(taxRaw, *divisor)
			netRaw = applyDivided(netRaw, *divisor)
		}
	}
	priceCcyRaw := firstNonEmpty(profileCell(row, cols.priceCurrency), rawCurrency)
	if tr, ok := lookupCurrencyTransform(profile.CurrencyTransforms, priceCcyRaw); ok {
		if divisor := transformDivisor(tr, "price"); divisor != nil {
			price = applyDivided(price, *divisor)
		}
	}
	feeCcyRaw := firstNonEmpty(profileCell(row, cols.feeCurrency), rawCurrency)
	if tr, ok := lookupCurrencyTransform(profile.CurrencyTransforms, feeCcyRaw); ok {
		if divisor := transformDivisor(tr, "fee"); divisor != nil {
			feeRaw = applyDivided(feeRaw, *divisor)
		}
	}

	if qtyOK {
		canonical.Quantity = qty.Abs()
	}
	if priceOK {
		canonical.UnitPrice = price.Abs()
	}
	gross := grossRaw.Abs()
	fee := feeRaw.Abs()
	tax := taxRaw.Abs()
	tx := canonical.TxType
	signedGross := grossRaw
	if gross.IsZero() && !canonical.Quantity.IsZero() && !canonical.UnitPrice.IsZero() {
		gross = canonical.Quantity.Mul(canonical.UnitPrice).Abs()
		signedGross = gross
	}
	if tx == "FEE" && fee.IsZero() {
		fee = firstNonZeroAbs(netRaw, gross, tax)
	}
	if tx == "TAX" && tax.IsZero() {
		tax = firstNonZeroAbs(netRaw, gross, fee)
	}
	var net decimal.Decimal
	sign := profileSignFor(tx, profile.SignRules)
	if netPresent && netOK {
		net = netRaw
		switch sign {
		case 1:
			net = net.Abs()
		case -1:
			net = net.Abs().Neg()
		}
	} else {
		switch tx {
		case "BUY":
			net = gross.Add(fee).Add(tax).Neg()
		case "SELL":
			net = gross.Sub(fee).Sub(tax)
		case "DIVIDEND":
			net = gross.Sub(tax).Sub(fee)
		case "DIVIDEND_REVERSAL":
			net = gross.Sub(tax).Sub(fee).Neg()
		case "FEE":
			net = fee.Add(tax).Neg()
		case "TAX":
			net = tax.Add(fee).Neg()
		case "WITHDRAWAL", "FX_OUT":
			net = gross.Add(fee).Add(tax).Neg()
		case "DEPOSIT", "INTEREST", "FX_IN":
			net = gross.Sub(fee).Sub(tax)
		default:
			signedBase := signedGross.Add(feeRaw).Add(taxRaw)
			switch sign {
			case 1:
				net = signedBase.Abs()
			case -1:
				net = signedBase.Abs().Neg()
			default:
				net = signedBase
			}
		}
	}
	if explicitSign, ok := explicitProfileSignFor(tx, profile.SignRules); ok {
		switch explicitSign {
		case 1:
			net = net.Abs()
		case -1:
			net = net.Abs().Neg()
		}
	}
	canonical.GrossAmount = gross
	canonical.Fee = fee
	canonical.Tax = tax
	canonical.NetAmount = net
	if fxPresent && fxOK && fxRaw.IsPositive() {
		v := fxRaw.Abs()
		canonical.FxRate = &v
	}
	checkFinalBound := func(field string, value decimal.Decimal) {
		max, ok := maxAbsForField[field]
		if ok && value.Abs().GreaterThan(max) {
			addWarn("invalid %s %q", field, value.String())
		}
	}
	checkFinalBound("quantity", canonical.Quantity)
	checkFinalBound("unit_price", canonical.UnitPrice)
	checkFinalBound("gross_amount", canonical.GrossAmount)
	checkFinalBound("fee", canonical.Fee)
	checkFinalBound("tax", canonical.Tax)
	checkFinalBound("net_amount", canonical.NetAmount)
	if canonical.FxRate != nil {
		checkFinalBound("fx_rate", *canonical.FxRate)
	}
	if len(warnings) > 0 {
		canonical.Warning = strings.Join(warnings, "; ")
		canonical.Status = RowStatusWarning
	}
	return canonical
}

func parseProfileFile(profile BrokerProfile, file ExtractedFile) ([]*CanonicalRow, []string, error) {
	var rows []*CanonicalRow
	var allWarnings []string
	matchedSheet := false
	tablesParsed := 0
	for _, table := range file.Tables {
		if profile.SheetName != "" && !strings.EqualFold(strings.TrimSpace(table.SheetName), strings.TrimSpace(profile.SheetName)) {
			continue
		}
		matchedSheet = true
		headerIdx, err := findProfileHeaderRow(table.Rows, profile.Detect)
		if err != nil {
			if profile.SheetName != "" || len(file.Tables) == 1 {
				return nil, nil, err
			}
			continue
		}
		headerIndex := buildHeaderIndex(table.Rows[headerIdx])
		cols := resolveProfileColumns(headerIndex, profile.Columns)
		tablesParsed++
		for i := headerIdx + 1; i < len(table.Rows); i++ {
			rawRow := table.Rows[i]
			rowNumber := i + 1
			if i < len(table.RowNumbers) && table.RowNumbers[i] > 0 {
				rowNumber = table.RowNumbers[i]
			}
			blank := true
			for _, cell := range rawRow {
				if strings.TrimSpace(cell) != "" {
					blank = false
					break
				}
			}
			if blank {
				continue
			}
			if shouldSkipProfileRow(rawRow, cols, profile.SkipRows, headerIndex) {
				continue
			}
			row := parseProfileRow(profile, file.Filename, rowNumber, rawRow, cols)
			rows = append(rows, row)
			if row.Warning != "" {
				allWarnings = append(allWarnings, fmt.Sprintf("Line %d: %s", row.RowNumber, row.Warning))
			}
		}
	}
	if profile.SheetName != "" && !matchedSheet {
		return nil, nil, fmt.Errorf("sheet %q not found", profile.SheetName)
	}
	if tablesParsed == 0 {
		return nil, nil, fmt.Errorf("required headers not found in any table")
	}
	return rows, allWarnings, nil
}
