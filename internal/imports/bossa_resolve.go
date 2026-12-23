package imports

import "strings"

func bossaInferAssetClass(name *string) string {
	if name == nil || *name == "" {
		return "EQUITY"
	}
	upper := strings.ToUpper(*name)
	if strings.Contains(upper, "ETF") || strings.Contains(upper, "UCITS") {
		return "ETF"
	}
	if strings.Contains(upper, "REIT") {
		return "REIT"
	}
	return "EQUITY"
}

func bossaInferExchangeMic(isin *string, currency string, externalID *string) string {
	ccy := strings.ToUpper(currency)
	if isin != nil && *isin != "" {
		prefix := ""
		if len(*isin) >= 2 {
			prefix = strings.ToUpper((*isin)[:2])
		}
		switch prefix {
		case "PL":
			return "XWAR"
		case "DE":
			return "XETR"
		case "GB":
			return "XLON"
		case "US":
			return "XNAS"
		case "IE", "LU":
			if ccy == "EUR" {
				return "XETR"
			}
			return "XLON"
		}
	}
	if externalID != nil && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(*externalID)), "Z") && ccy == "PLN" {
		return "XLON"
	}
	switch ccy {
	case "PLN":
		return "XWAR"
	case "EUR":
		return "XETR"
	case "GBP":
		return "XLON"
	case "USD":
		return "XNAS"
	}
	return "XXXX"
}

type bossaSymbolHint struct{ isin, ticker, name string }

func bossaBuildSymbolHints(rows []*BossaParsedRow) map[string]bossaSymbolHint {
	hints := map[string]bossaSymbolHint{}
	for _, row := range rows {
		if row.Ticker != nil && *row.Ticker != "" && row.ISIN != nil && *row.ISIN != "" {
			instName := bossaStrVal(row.InstrumentName)
			if instName == "" {
				instName = *row.Ticker
			}
			entry := bossaSymbolHint{isin: *row.ISIN, ticker: *row.Ticker, name: instName}
			if _, ok := hints[strings.ToUpper(*row.Ticker)]; !ok {
				hints[strings.ToUpper(*row.Ticker)] = entry
			}
			if _, ok := hints[strings.ToUpper(instName)]; !ok {
				hints[strings.ToUpper(instName)] = entry
			}
		}
	}
	return hints
}
