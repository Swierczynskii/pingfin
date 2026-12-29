package benchmarks

import "strings"

type Definition struct {
	Key            string
	Ticker         string
	LabelKey       string
	FallbackEN     string
	Currency       string
	ExchangeMIC    string
	YFinanceSymbol string
	Aliases        []string
}

var catalog = []Definition{
	{
		Key:            "wig20",
		Ticker:         "WIG20",
		LabelKey:       "investments.benchmark_index_wig20",
		FallbackEN:     "WIG20 (Warsaw)",
		Currency:       "PLN",
		ExchangeMIC:    "XWAR",
		YFinanceSymbol: "ETFBW20TR.WA",
		Aliases:        []string{"wig", "WIG20.WA"},
	},
	{
		Key:            "mwig40",
		Ticker:         "MWIG40",
		LabelKey:       "investments.benchmark_index_mwig40",
		FallbackEN:     "mWIG40 (Warsaw)",
		Currency:       "PLN",
		ExchangeMIC:    "XWAR",
		YFinanceSymbol: "ETFBM40TR.WA",
		Aliases:        []string{"mwig", "MWIG40.WA"},
	},
	{
		Key:            "sp500",
		Ticker:         "SPX",
		LabelKey:       "investments.benchmark_index_sp500",
		FallbackEN:     "S&P 500 (US)",
		Currency:       "USD",
		ExchangeMIC:    "XNYS",
		YFinanceSymbol: "^GSPC",
		Aliases:        []string{"s&p500", "s&p 500", "^gspc"},
	},
	{
		Key:            "nasdaq100",
		Ticker:         "NDX",
		LabelKey:       "investments.benchmark_index_nasdaq100",
		FallbackEN:     "NASDAQ-100 (US)",
		Currency:       "USD",
		ExchangeMIC:    "XNAS",
		YFinanceSymbol: "^NDX",
		Aliases:        []string{"ndx", "nasdaq"},
	},
	{
		Key:            "msci_world",
		Ticker:         "URTH",
		LabelKey:       "investments.benchmark_index_msci_world",
		FallbackEN:     "MSCI World (developed markets)",
		Currency:       "USD",
		ExchangeMIC:    "ARCX",
		YFinanceSymbol: "URTH",
		Aliases:        []string{"msciworld"},
	},
	{
		Key:            "msci_acwi",
		Ticker:         "ACWI",
		LabelKey:       "investments.benchmark_index_msci_acwi",
		FallbackEN:     "MSCI ACWI (all world)",
		Currency:       "USD",
		ExchangeMIC:    "XNAS",
		YFinanceSymbol: "ACWI",
		Aliases:        []string{"msciacwi"},
	},
	{
		Key:            "dax",
		Ticker:         "DAX",
		LabelKey:       "investments.benchmark_index_dax",
		FallbackEN:     "DAX (Germany)",
		Currency:       "EUR",
		ExchangeMIC:    "XETR",
		YFinanceSymbol: "^GDAXI",
		Aliases:        []string{"gdaxi"},
	},
	{
		Key:            "ftse100",
		Ticker:         "UKX",
		LabelKey:       "investments.benchmark_index_ftse100",
		FallbackEN:     "FTSE 100 (UK)",
		Currency:       "GBP",
		ExchangeMIC:    "XLON",
		YFinanceSymbol: "^FTSE",
		Aliases:        []string{"ftse"},
	},
	{
		Key:            "nikkei225",
		Ticker:         "NKY",
		LabelKey:       "investments.benchmark_index_nikkei225",
		FallbackEN:     "Nikkei 225 (Japan)",
		Currency:       "JPY",
		ExchangeMIC:    "XTKS",
		YFinanceSymbol: "^N225",
		Aliases:        []string{"nikkei"},
	},
	{
		Key:            "eurostoxx50",
		Ticker:         "SX5E",
		LabelKey:       "investments.benchmark_index_eurostoxx50",
		FallbackEN:     "Euro Stoxx 50 (Europe)",
		Currency:       "EUR",
		ExchangeMIC:    "XETR",
		YFinanceSymbol: "^STOXX50E",
		Aliases:        []string{"stoxx50"},
	},
	{
		Key:            "cac40",
		Ticker:         "CAC",
		LabelKey:       "investments.benchmark_index_cac40",
		FallbackEN:     "CAC 40 (France)",
		Currency:       "EUR",
		ExchangeMIC:    "XPAR",
		YFinanceSymbol: "^FCHI",
		Aliases:        []string{"cac"},
	},
}

var defaultKeys = []string{"wig20", "sp500", "nasdaq100", "dax"}

func DefaultKeys() []string {
	return append([]string(nil), defaultKeys...)
}

func IsValidKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	for _, def := range catalog {
		if def.Key == trimmed {
			return true
		}
	}
	return false
}

func FilterByKeys(keys []string) []Definition {
	if len(keys) == 0 {
		return []Definition{}
	}
	wanted := make(map[string]bool, len(keys))
	for _, k := range keys {
		trimmed := strings.TrimSpace(k)
		if trimmed != "" {
			wanted[trimmed] = true
		}
	}
	out := make([]Definition, 0, len(wanted))
	for _, def := range catalog {
		if wanted[def.Key] {
			out = append(out, cloneDefinition(def))
		}
	}
	return out
}

func ByKey(key string) (Definition, bool) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return Definition{}, false
	}
	for _, def := range catalog {
		if strings.EqualFold(def.Key, trimmed) {
			return cloneDefinition(def), true
		}
	}
	return Definition{}, false
}

func NormalizeKeys(keys []string) ([]string, []string) {
	seen := make(map[string]bool, len(keys))
	var invalid []string
	for _, raw := range keys {
		trimmed := strings.ToLower(strings.TrimSpace(raw))
		if trimmed == "" {
			continue
		}
		if IsValidKey(trimmed) {
			seen[trimmed] = true
			continue
		}
		invalid = append(invalid, raw)
	}
	valid := make([]string, 0, len(seen))
	for _, def := range catalog {
		if seen[def.Key] {
			valid = append(valid, def.Key)
		}
	}
	return valid, invalid
}

func cloneDefinition(def Definition) Definition {
	copied := def
	if def.Aliases != nil {
		copied.Aliases = append([]string(nil), def.Aliases...)
	}
	return copied
}

func All() []Definition {
	out := make([]Definition, len(catalog))
	for i, def := range catalog {
		out[i] = cloneDefinition(def)
	}
	return out
}

func Lookup(raw string) (Definition, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Definition{}, false
	}
	for _, def := range catalog {
		if matches(def, trimmed) {
			return cloneDefinition(def), true
		}
	}
	return Definition{}, false
}

func matches(def Definition, raw string) bool {
	candidates := []string{
		def.Key, def.Ticker, def.YFinanceSymbol,
	}
	candidates = append(candidates, def.Aliases...)
	for _, candidate := range candidates {
		if strings.EqualFold(strings.TrimSpace(candidate), raw) {
			return true
		}
	}
	return false
}
