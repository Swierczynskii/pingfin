package imports

import (
	"strings"

	"pingfin/internal/marketsymbols"
)

func bossaInferAssetClass(ticker, name string) string {
	if marketsymbols.IsConfidentCryptoName(ticker) || marketsymbols.IsConfidentCryptoName(name) {
		return "CRYPTO"
	}
	if name == "" {
		return "EQUITY"
	}
	upper := strings.ToUpper(name)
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
	if externalID != nil && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(*externalID)), "Z") && ccy == "PLN" {
		return "XLON"
	}
	value := ""
	if isin != nil {
		value = *isin
	}
	return inferExchangeMIC(value, currency)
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
