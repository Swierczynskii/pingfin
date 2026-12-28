package etl

import (
	"strings"

	"pingfin/internal/marketsymbols"
	"pingfin/internal/money"
)

func cryptoBaseForInstrument(instrument MarketInstrument) (string, bool) {
	base, ok := marketsymbols.CryptoBaseSymbol(instrument.Ticker, instrument.Name)
	if !ok {
		return "", false
	}
	asset := strings.ToUpper(strings.TrimSpace(instrument.AssetClass))
	mic := strings.ToUpper(strings.TrimSpace(instrument.ExchangeMIC))
	if asset == "CRYPTO" || mic == "" || mic == "XXXX" ||
		marketsymbols.IsConfidentCryptoName(instrument.Ticker) ||
		marketsymbols.IsConfidentCryptoName(instrument.Name) {
		return base, true
	}
	return "", false
}

func IsCryptoInstrument(instrument MarketInstrument) bool {
	_, ok := cryptoBaseForInstrument(instrument)
	return ok
}

func cryptoYFinanceSymbols(base, currency string) []string {
	base = strings.ToUpper(strings.TrimSpace(base))
	primary := base + "-USD"
	candidates := []string{primary}
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	if money.IsValidCurrency(ccy) && ccy != "USD" {
		candidates = append(candidates, base+"-"+ccy)
	}
	return candidates
}

func yfinanceFallbackCurrency(symbol, instrumentCurrency string) string {
	if quote, ok := marketsymbols.CryptoQuoteCurrency(symbol); ok {
		return quote
	}
	return instrumentCurrency
}

func AutoYFinanceSymbolSupported(instrument MarketInstrument) bool {
	if strings.TrimSpace(instrument.YfinanceSymbol) != "" {
		return true
	}
	if _, ok := cryptoBaseForInstrument(instrument); ok {
		return true
	}
	asset := strings.ToUpper(strings.TrimSpace(instrument.AssetClass))
	if asset == "CRYPTO" {
		return false
	}
	mic := strings.ToUpper(strings.TrimSpace(instrument.ExchangeMIC))
	if (mic == "" || mic == "XXXX") && (asset == "" || asset == "OTHER") {
		return false
	}
	return true
}
