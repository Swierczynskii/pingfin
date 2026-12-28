package marketsymbols

import "strings"

var cryptoAliases = map[string]string{
	"BITCOIN":     "BTC",
	"BTC":         "BTC",
	"XBT":         "BTC",
	"ETHEREUM":    "ETH",
	"ETHER":       "ETH",
	"ETH":         "ETH",
	"LITECOIN":    "LTC",
	"LTC":         "LTC",
	"RIPPLE":      "XRP",
	"XRP":         "XRP",
	"BITCOINCASH": "BCH",
	"BCH":         "BCH",
	"CARDANO":     "ADA",
	"ADA":         "ADA",
	"SOLANA":      "SOL",
	"SOL":         "SOL",
	"DOGECOIN":    "DOGE",
	"DOGE":        "DOGE",
	"POLKADOT":    "DOT",
	"DOT":         "DOT",
	"POLYGON":     "MATIC",
	"MATIC":       "MATIC",
	"CHAINLINK":   "LINK",
	"LINK":        "LINK",
	"TETHER":      "USDT",
	"USDT":        "USDT",
	"USDCOIN":     "USDC",
	"USDC":        "USDC",
	"BINANCECOIN": "BNB",
	"BNB":         "BNB",
	"AVALANCHE":   "AVAX",
	"AVAX":        "AVAX",
	"TRON":        "TRX",
	"TRX":         "TRX",
	"STELLAR":     "XLM",
	"XLM":         "XLM",
	"MONERO":      "XMR",
	"XMR":         "XMR",
	"ZCASH":       "ZEC",
	"ZEC":         "ZEC",
	"DASH":        "DASH",
	"EOS":         "EOS",
	"NEO":         "NEO",
	"IOTA":        "IOTA",
	"APTOS":       "APT",
	"APT":         "APT",
	"ARBITRUM":    "ARB",
	"ARB":         "ARB",
	"OPTIMISM":    "OP",
	"OP":          "OP",
	"UNISWAP":     "UNI",
	"UNI":         "UNI",
	"COSMOS":      "ATOM",
	"ATOM":        "ATOM",
	"NEAR":        "NEAR",
	"FILECOIN":    "FIL",
	"FIL":         "FIL",
	"HEDERA":      "HBAR",
	"HBAR":        "HBAR",
	"SHIBAINU":    "SHIB",
	"SHIB":        "SHIB",
	"PEPE":        "PEPE",
	"ALGORAND":    "ALGO",
	"ALGO":        "ALGO",
	"VECHAIN":     "VET",
	"VET":         "VET",
}

var cryptoFullNames = map[string]bool{
	"BITCOIN":     true,
	"ETHEREUM":    true,
	"ETHER":       true,
	"LITECOIN":    true,
	"RIPPLE":      true,
	"BITCOINCASH": true,
	"CARDANO":     true,
	"SOLANA":      true,
	"DOGECOIN":    true,
	"POLKADOT":    true,
	"POLYGON":     true,
	"CHAINLINK":   true,
	"TETHER":      true,
	"USDCOIN":     true,
	"BINANCECOIN": true,
	"AVALANCHE":   true,
	"STELLAR":     true,
	"MONERO":      true,
	"ZCASH":       true,
	"APTOS":       true,
	"ARBITRUM":    true,
	"OPTIMISM":    true,
	"UNISWAP":     true,
	"COSMOS":      true,
	"FILECOIN":    true,
	"HEDERA":      true,
	"SHIBAINU":    true,
	"ALGORAND":    true,
	"VECHAIN":     true,
}

func normalizeCryptoKey(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func aliasBase(raw string) (string, bool) {
	key := normalizeCryptoKey(raw)
	if base, ok := cryptoAliases[key]; ok {
		return base, true
	}
	open := strings.LastIndex(raw, "(")
	closeIdx := strings.LastIndex(raw, ")")
	if open >= 0 && closeIdx > open {
		inner := normalizeCryptoKey(raw[open+1 : closeIdx])
		if base, ok := cryptoAliases[inner]; ok {
			return base, true
		}
	}
	return "", false
}

func isQuoteCode(raw string) bool {
	key := normalizeCryptoKey(raw)
	if key == "USDT" || key == "USDC" {
		return true
	}
	if len(key) != 3 {
		return false
	}
	for _, r := range key {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

func cryptoPairParts(raw string) (string, string, bool) {
	cleaned := strings.ToUpper(strings.TrimSpace(raw))
	if cleaned == "" {
		return "", "", false
	}
	for _, sep := range []string{"-", "/", "_", ".", ":"} {
		idx := strings.Index(cleaned, sep)
		if idx <= 0 || idx >= len(cleaned)-1 {
			continue
		}
		rest := cleaned[idx+1:]
		if strings.ContainsAny(rest, "-/_ :") {
			continue
		}
		if !isQuoteCode(rest) {
			continue
		}
		if base, ok := aliasBase(cleaned[:idx]); ok {
			return base, normalizeCryptoKey(rest), true
		}
	}
	return "", "", false
}

func CryptoBaseSymbol(ticker, name string) (string, bool) {
	for _, raw := range []string{ticker, name} {
		cleaned := strings.TrimSpace(raw)
		if cleaned == "" {
			continue
		}
		if base, _, ok := cryptoPairParts(cleaned); ok {
			return base, true
		}
		if base, ok := aliasBase(cleaned); ok {
			return base, true
		}
	}
	return "", false
}

func IsConfidentCryptoName(value string) bool {
	key := normalizeCryptoKey(value)
	if key == "" {
		return false
	}
	if _, ok := cryptoAliases[key]; !ok {
		return false
	}
	return cryptoFullNames[key]
}

func CryptoQuoteCurrency(symbol string) (string, bool) {
	_, quote, ok := cryptoPairParts(symbol)
	if !ok || len(quote) != 3 {
		return "", false
	}
	return quote, true
}
