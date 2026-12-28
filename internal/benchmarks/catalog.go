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
	StooqSymbol    string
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
		StooqSymbol:    "wig20",
		Aliases:        []string{"wig", "WIG20.WA"},
	},
	{
		Key:            "mwig40",
		Ticker:         "MWIG40",
		LabelKey:       "investments.benchmark_index_mwig40",
		FallbackEN:     "mWIG40 (Warsaw)",
		Currency:       "PLN",
		ExchangeMIC:    "XWAR",
		YFinanceSymbol: "MWIG40.WA",
		StooqSymbol:    "mwig40",
		Aliases:        []string{"mwig"},
	},
	{
		Key:            "sp500",
		Ticker:         "SPX",
		LabelKey:       "investments.benchmark_index_sp500",
		FallbackEN:     "S&P 500 (US)",
		Currency:       "USD",
		ExchangeMIC:    "XNYS",
		YFinanceSymbol: "^GSPC",
		StooqSymbol:    "^spx",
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
		StooqSymbol:    "^ndx",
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
		StooqSymbol:    "urth.us",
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
		StooqSymbol:    "acwi.us",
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
		StooqSymbol:    "^dax",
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
		StooqSymbol:    "^ukx",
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
		StooqSymbol:    "^nkx",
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
		StooqSymbol:    "^stx50",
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
		StooqSymbol:    "^cac",
		Aliases:        []string{"cac"},
	},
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
		def.Key, def.Ticker, def.YFinanceSymbol, def.StooqSymbol,
	}
	candidates = append(candidates, def.Aliases...)
	for _, candidate := range candidates {
		if strings.EqualFold(strings.TrimSpace(candidate), raw) {
			return true
		}
	}
	return false
}
