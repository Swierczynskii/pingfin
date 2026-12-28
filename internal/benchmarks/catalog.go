package benchmarks

import "strings"

type Definition struct {
	Key            string
	Ticker         string
	LabelKey       string
	FallbackEN     string
	FallbackPL     string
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
		FallbackPL:     "WIG20 (Warszawa)",
		Currency:       "PLN",
		ExchangeMIC:    "XWAR",
		YFinanceSymbol: "WIG20.WA",
		StooqSymbol:    "wig20",
		Aliases:        []string{"wig"},
	},
	{
		Key:            "mwig40",
		Ticker:         "MWIG40",
		LabelKey:       "investments.benchmark_index_mwig40",
		FallbackEN:     "mWIG40 (Warsaw)",
		FallbackPL:     "mWIG40 (Warszawa)",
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
		FallbackPL:     "S&P 500 (USA)",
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
		FallbackPL:     "NASDAQ-100 (USA)",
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
		FallbackPL:     "MSCI World (rynki rozwinięte)",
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
		FallbackPL:     "MSCI ACWI (cały świat)",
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
		FallbackPL:     "DAX (Niemcy)",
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
		FallbackPL:     "FTSE 100 (Wielka Brytania)",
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
		FallbackPL:     "Nikkei 225 (Japonia)",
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
		FallbackPL:     "Euro Stoxx 50 (Europa)",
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
		FallbackPL:     "CAC 40 (Francja)",
		Currency:       "EUR",
		ExchangeMIC:    "XPAR",
		YFinanceSymbol: "^FCHI",
		StooqSymbol:    "^cac",
		Aliases:        []string{"cac"},
	},
}

func All() []Definition {
	out := make([]Definition, len(catalog))
	copy(out, catalog)
	return out
}

func Lookup(raw string) (Definition, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Definition{}, false
	}
	for _, def := range catalog {
		if matches(def, trimmed) {
			return def, true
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
