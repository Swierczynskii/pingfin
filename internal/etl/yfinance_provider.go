package etl

import (
	"context"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

var exchangeMICWhoSuffixes = map[string]string{
	"XWAR": ".WA",
	"XLON": ".L",
	"XETR": ".DE",
	"XNAS": "",
	"XNYS": "",
	"ARCX": "",
	"BATS": "",
	"XAMS": ".AS",
	"XPAR": ".PA",
	"XSWX": ".SW",
	"XMIL": ".MI",
}

var subunitCurrencyDivisors = map[string]struct {
	currency string
	divisor  decimal.Decimal
}{
	"GBp": {"GBP", decimal.NewFromInt(100)},
	"GBX": {"GBP", decimal.NewFromInt(100)},
}

var europeanETFFallbackSuffixes = []string{".L", ".DE", ".AS", ".MI", ".PA", ".SW"}

var gramPerTroyOunce = decimal.RequireFromString("31.1034768")

type YFinanceFetchError struct {
	Msg        string
	StatusCode int
}

func (e *YFinanceFetchError) Error() string { return e.Msg }

func ResolveYFinanceSymbol(instrument MarketInstrument) string {
	if strings.TrimSpace(instrument.YfinanceSymbol) != "" {
		return strings.TrimSpace(instrument.YfinanceSymbol)
	}
	if base, ok := cryptoBaseForInstrument(instrument); ok {
		return base + "-USD"
	}
	ticker := strings.TrimSpace(instrument.Ticker)
	mic := strings.ToUpper(strings.TrimSpace(instrument.ExchangeMIC))
	suffix := exchangeMICWhoSuffixes[mic]
	if suffix != "" && !strings.HasSuffix(strings.ToUpper(ticker), strings.ToUpper(suffix)) {
		return ticker + suffix
	}
	return ticker
}

func CandidateYFinanceSymbols(instrument MarketInstrument) []string {
	primary := ResolveYFinanceSymbol(instrument)
	if strings.TrimSpace(instrument.YfinanceSymbol) != "" {
		return []string{primary}
	}
	if base, ok := cryptoBaseForInstrument(instrument); ok {
		return cryptoYFinanceSymbols(base, instrument.Currency)
	}
	isin := strings.TrimSpace(instrument.ISIN)
	prefix := ""
	if len(isin) >= 2 {
		prefix = strings.ToUpper(isin[:2])
	}
	asset := strings.ToUpper(strings.TrimSpace(instrument.AssetClass))
	isEUETF := prefix == "IE" || prefix == "LU" || asset == "ETF" || asset == "BOND_ETF"
	if !isEUETF {
		return []string{primary}
	}
	baseTicker := strings.TrimSpace(instrument.Ticker)
	if idx := strings.Index(baseTicker, "."); idx >= 0 {
		baseTicker = baseTicker[:idx]
	}
	candidates := []string{primary}
	for _, suffix := range europeanETFFallbackSuffixes {
		cand := baseTicker + suffix
		found := false
		for _, c := range candidates {
			if c == cand {
				found = true
				break
			}
		}
		if !found {
			candidates = append(candidates, cand)
		}
	}
	return candidates
}

func quantityUnitDivisor(unit string) decimal.Decimal {
	switch strings.ToUpper(strings.TrimSpace(unit)) {
	case "GRAM":
		return gramPerTroyOunce
	default:
		return decimal.NewFromInt(1)
	}
}

func normalizeCurrencyAndDivisor(rawCurrency, fallback string) (string, decimal.Decimal) {
	if cleaned := strings.TrimSpace(rawCurrency); cleaned != "" {
		if entry, ok := subunitCurrencyDivisors[cleaned]; ok {
			return entry.currency, entry.divisor
		}
		upper := strings.ToUpper(cleaned)
		if money.IsValidCurrency(upper) {
			return upper, decimal.NewFromInt(1)
		}
	}
	return strings.ToUpper(strings.TrimSpace(fallback)), decimal.NewFromInt(1)
}

type RawPriceRow struct {
	Date   string `json:"date"`
	Open   any    `json:"open,omitempty"`
	High   any    `json:"high,omitempty"`
	Low    any    `json:"low,omitempty"`
	Close  any    `json:"close,omitempty"`
	Volume any    `json:"volume,omitempty"`
}

type RawDividendRow struct {
	Date   string `json:"date"`
	Amount any    `json:"amount"`
}

type RawSplitRow struct {
	Date  string `json:"date"`
	Ratio any    `json:"ratio"`
}

type RawYFinanceHistory struct {
	Prices    []RawPriceRow    `json:"prices"`
	Dividends []RawDividendRow `json:"dividends"`
	Splits    []RawSplitRow    `json:"splits"`
	Currency  string           `json:"currency,omitempty"`
}

func (r RawYFinanceHistory) IsEmptyRaw() bool {
	return len(r.Prices) == 0 && len(r.Dividends) == 0 && len(r.Splits) == 0
}

type RawYFinanceQuote struct {
	Symbol        string `json:"symbol"`
	Price         any    `json:"price"`
	PreviousClose any    `json:"previous_close"`
	Currency      string `json:"currency"`
	QuotedAt      string `json:"quoted_at"`
}

type YFinanceQuoteFetcher interface {
	FetchQuote(ctx context.Context, symbol string) (RawYFinanceQuote, error)
}

type YFinanceQuoteFetcherFunc func(ctx context.Context, symbol string) (RawYFinanceQuote, error)

func (f YFinanceQuoteFetcherFunc) FetchQuote(ctx context.Context, symbol string) (RawYFinanceQuote, error) {
	return f(ctx, symbol)
}

type YFinanceFetcher interface {
	FetchHistory(ctx context.Context, symbol, startDate, endDate string) (RawYFinanceHistory, error)
}

type YFinanceFetcherFunc func(ctx context.Context, symbol, startDate, endDate string) (RawYFinanceHistory, error)

func (f YFinanceFetcherFunc) FetchHistory(ctx context.Context, symbol, startDate, endDate string) (RawYFinanceHistory, error) {
	return f(ctx, symbol, startDate, endDate)
}

func scaleOptionalPrice(value any, divisor decimal.Decimal) *int64 {
	dec, ok := ParseDecimalValue(value)
	if !ok {
		return nil
	}
	adjusted := dec.Div(divisor)
	if adjusted.Sign() < 0 {
		return nil
	}
	scaled, ok := ScaleDecimalToMicros(adjusted, true)
	if !ok {
		return nil
	}
	return &scaled
}

type YFinanceProvider struct {
	Fetcher YFinanceFetcher
}

func (p *YFinanceProvider) Fetch(ctx context.Context, instrument MarketInstrument, startDate, endDate string) (ProviderFetchResult, error) {
	if p.Fetcher == nil {
		return ProviderFetchResult{}, &YFinanceFetchError{Msg: "yfinance fetcher not configured"}
	}
	candidates := CandidateYFinanceSymbols(instrument)
	primary := candidates[0]
	var lastErr error
	chosen := primary
	var raw *RawYFinanceHistory
	for idx, symbol := range candidates {
		attempt, err := p.Fetcher.FetchHistory(ctx, symbol, startDate, endDate)
		if err != nil {
			if idx == 0 && len(candidates) == 1 {
				return ProviderFetchResult{}, err
			}
			lastErr = err
			continue
		}
		if !attempt.IsEmptyRaw() {
			a := attempt
			raw = &a
			chosen = symbol
			break
		}
		if raw == nil {
			a := attempt
			raw = &a
		}
	}
	if raw == nil {
		if lastErr != nil {
			return ProviderFetchResult{}, lastErr
		}
		return ProviderFetchResult{ResolvedSymbol: &primary}, nil
	}
	currency, divisor := normalizeCurrencyAndDivisor(raw.Currency, yfinanceFallbackCurrency(chosen, instrument.Currency))
	divisor = divisor.Mul(quantityUnitDivisor(instrument.QuantityUnit))

	pricesByDate := map[string]PriceBar{}
	for _, row := range raw.Prices {
		isoDate, ok := extractISODate(row.Date)
		if !ok || !dateInRange(isoDate, startDate, endDate) {
			continue
		}
		closeDec, ok := ParseDecimalValue(row.Close)
		if !ok || closeDec.Sign() <= 0 {
			continue
		}
		closeMicros, ok := ScaleDecimalToMicros(closeDec.Div(divisor), false)
		if !ok {
			continue
		}
		pricesByDate[isoDate] = PriceBar{
			PriceDate:   isoDate,
			OpenMicros:  scaleOptionalPrice(row.Open, divisor),
			HighMicros:  scaleOptionalPrice(row.High, divisor),
			LowMicros:   scaleOptionalPrice(row.Low, divisor),
			CloseMicros: closeMicros,
			Volume:      ParseOptionalVolume(row.Volume),
			Currency:    currency,
			Source:      SourceYFinance,
		}
	}
	dividendsByDate := map[string]DividendEvent{}
	for _, d := range raw.Dividends {
		isoDate, ok := extractISODate(d.Date)
		if !ok || !dateInRange(isoDate, startDate, endDate) {
			continue
		}
		amountDec, ok := ParseDecimalValue(d.Amount)
		if !ok || amountDec.Sign() <= 0 {
			continue
		}
		amountMicros, ok := ScaleDecimalToMicros(amountDec.Div(divisor), false)
		if !ok {
			continue
		}
		dividendsByDate[isoDate] = DividendEvent{
			ExDate: isoDate, AmountMicros: amountMicros, Currency: currency, Source: SourceYFinance,
		}
	}
	splitsByDate := map[string]SplitEvent{}
	for _, s := range raw.Splits {
		isoDate, ok := extractISODate(s.Date)
		if !ok || !dateInRange(isoDate, startDate, endDate) {
			continue
		}
		ratioDec, ok := ParseDecimalValue(s.Ratio)
		if !ok || ratioDec.Sign() <= 0 {
			continue
		}
		ratioE6, ok := DecimalToScaledInt(ratioDec, RatioE6Scale, false)
		if !ok {
			continue
		}
		splitsByDate[isoDate] = SplitEvent{SplitDate: isoDate, RatioE6: ratioE6, Source: SourceYFinance}
	}
	prices := sortedByKey(pricesByDate)
	dividends := sortedByKey(dividendsByDate)
	splits := sortedByKey(splitsByDate)
	resolved := chosen
	return ProviderFetchResult{
		Prices: prices, Dividends: dividends, Splits: splits, ResolvedSymbol: &resolved,
	}, nil
}

func sortedByKey[V any](m map[string]V) []V {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]V, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}
