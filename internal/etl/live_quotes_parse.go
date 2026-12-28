package etl

import (
	"context"
	"fmt"
	"strings"
	"time"

	"pingfin/internal/timeutil"
)

type historyYFinanceQuoteFetcher struct {
	fetcher YFinanceFetcher
	now     func() time.Time
}

func (h *historyYFinanceQuoteFetcher) FetchQuote(ctx context.Context, symbol string) (RawYFinanceQuote, error) {
	now := h.now().UTC()
	start := now.AddDate(0, 0, -10).Format(timeutil.DateLayout)
	end := now.Format(timeutil.DateLayout)
	raw, err := h.fetcher.FetchHistory(ctx, symbol, start, end)
	if err != nil {
		return RawYFinanceQuote{}, err
	}
	if len(raw.Prices) == 0 {
		return RawYFinanceQuote{Symbol: symbol, Currency: raw.Currency}, nil
	}
	latest := raw.Prices[len(raw.Prices)-1]
	quote := RawYFinanceQuote{
		Symbol:   symbol,
		Price:    latest.Close,
		Currency: raw.Currency,
		QuotedAt: latest.Date + "T00:00:00Z",
	}
	if len(raw.Prices) >= 2 {
		quote.PreviousClose = raw.Prices[len(raw.Prices)-2].Close
	}
	return quote, nil
}

func fetchStooqLiveQuote(ctx context.Context, provider *StooqProvider, instrument MarketInstrument, now time.Time) (*LiveQuote, error) {
	symbol := ResolveStooqSymbol(instrument)
	urlStr, err := BuildStooqURL(provider.Config, symbol, "", "")
	if err != nil {
		return nil, err
	}
	csvText, err := provider.fetchTextWithRetries(ctx, urlStr)
	if err != nil {
		return nil, err
	}
	quote, err := ParseStooqLiveQuoteCSV(csvText, instrument.Currency, instrument.ExchangeMIC)
	if err != nil {
		return nil, err
	}
	if quote != nil {
		quote.FetchedAt = formatFetchedAt(now)
	}
	return quote, nil
}

func ParseStooqLiveQuoteCSV(csvText, currency, exchangeMIC string) (*LiveQuote, error) {
	records, err := parseStooqCSVRecords(csvText, "parse Stooq quote CSV")
	if err != nil || len(records) == 0 {
		return nil, err
	}
	header := records[0]
	idx := map[string]int{}
	for i, name := range header {
		key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, "\ufeff")))
		key = strings.ReplaceAll(key, " ", "_")
		idx[key] = i
	}
	find := func(aliases ...string) int {
		for _, alias := range aliases {
			if i, ok := idx[alias]; ok {
				return i
			}
		}
		return -1
	}
	closeIdx := find("close", "zamkniecie")
	if closeIdx < 0 {
		return nil, &StooqFetchError{Msg: fmt.Sprintf("Unexpected Stooq quote CSV header: %v", header)}
	}
	dateIdx := find("date", "data")
	timeIdx := find("time", "godzina", "czas")
	prevIdx := find("prev_close", "previous_close", "prevclose", "prev", "poprzednie_zamkniecie")
	cell := func(rec []string, i int) string {
		if i < 0 || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}
	for _, rec := range records[1:] {
		rawDate := cell(rec, dateIdx)
		rawClose := cell(rec, closeIdx)
		if rawDate == "" && rawClose == "" {
			continue
		}
		if rawClose == "" || strings.EqualFold(rawClose, "N/D") || rawClose == "-" {
			return nil, nil
		}
		if len(rawDate) > 10 {
			rawDate = rawDate[:10]
		}
		parsedDate, err := parseDate(rawDate)
		if err != nil {
			return nil, nil
		}
		closeDec, ok := ParseDecimalValue(rawClose)
		if !ok || closeDec.Sign() <= 0 {
			return nil, nil
		}
		closeMicros, ok := ScaleDecimalToMicros(closeDec, false)
		if !ok {
			return nil, nil
		}
		var prevClose *int64
		if prevIdx >= 0 {
			rawPrev := cell(rec, prevIdx)
			if rawPrev != "" && !strings.EqualFold(rawPrev, "N/D") && rawPrev != "-" {
				if prevDec, ok := ParseDecimalValue(rawPrev); ok && prevDec.Sign() > 0 {
					if micros, ok := ScaleDecimalToMicros(prevDec, false); ok {
						prevClose = &micros
					}
				}
			}
		}
		timeStr := cell(rec, timeIdx)
		if timeStr == "" {
			timeStr = "00:00:00"
		}
		location := marketLocationForMIC(exchangeMIC)
		var quoted time.Time
		for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
			parsed, parseErr := time.ParseInLocation(layout, formatDate(parsedDate)+" "+timeStr, location)
			if parseErr == nil {
				quoted = parsed
				break
			}
		}
		if quoted.IsZero() {
			return nil, &StooqFetchError{Msg: fmt.Sprintf("invalid Stooq quote time %q", timeStr)}
		}
		return &LiveQuote{
			PriceMicros:     closeMicros,
			PrevCloseMicros: prevClose,
			Currency:        strings.ToUpper(strings.TrimSpace(currency)),
			QuotedAt:        quoted.UTC().Format(timeutil.TimestampUTCLayout),
		}, nil
	}
	return nil, nil
}

func fetchYFinanceLiveQuote(ctx context.Context, opts *LiveQuotesSyncOptions, fetcher YFinanceQuoteFetcher, instrument MarketInstrument, now time.Time) (*LiveQuote, error) {
	candidates := CandidateYFinanceSymbols(instrument)
	var lastErr error
	for _, symbol := range candidates {
		raw, err := fetchYFinanceQuoteWithRetries(ctx, opts, symbol, fetcher)
		if err != nil {
			lastErr = err
			continue
		}
		quote, parseErr := ParseRawYFinanceQuote(raw, yfinanceFallbackCurrency(symbol, instrument.Currency), now)
		if parseErr != nil {
			lastErr = parseErr
			continue
		}
		if quote != nil {
			return quote, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func fetchYFinanceQuoteWithRetries(ctx context.Context, opts *LiveQuotesSyncOptions, symbol string, fetcher YFinanceQuoteFetcher) (RawYFinanceQuote, error) {
	maxRetries := DefaultLiveQuote429Retries
	if opts.Max429Retries > 0 {
		maxRetries = opts.Max429Retries
	} else if opts.Max429Retries < 0 {
		maxRetries = 0
	}
	backoff := opts.Backoff429
	if backoff <= 0 {
		backoff = DefaultLiveQuote429Backoff
	}
	return retryWithBackoff(ctx, maxRetries, backoff, opts.Sleep, isRateLimitError, nil, func() (RawYFinanceQuote, error) {
		return fetcher.FetchQuote(ctx, symbol)
	})
}

func ParseRawYFinanceQuote(raw RawYFinanceQuote, fallbackCurrency string, now time.Time) (*LiveQuote, error) {
	priceDec, ok := ParseDecimalValue(raw.Price)
	if !ok || priceDec.Sign() <= 0 {
		return nil, nil
	}
	currency, divisor := normalizeCurrencyAndDivisor(raw.Currency, fallbackCurrency)
	adjusted := priceDec.Div(divisor)
	priceMicros, ok := ScaleDecimalToMicros(adjusted, false)
	if !ok {
		return nil, nil
	}
	var prevClose *int64
	if prevDec, ok := ParseDecimalValue(raw.PreviousClose); ok && prevDec.Sign() > 0 {
		if micros, ok := ScaleDecimalToMicros(prevDec.Div(divisor), false); ok {
			prevClose = &micros
		}
	}
	quotedAt, err := normalizeQuotedAt(raw.QuotedAt, now)
	if err != nil {
		return nil, err
	}
	return &LiveQuote{
		PriceMicros:     priceMicros,
		PrevCloseMicros: prevClose,
		Currency:        currency,
		QuotedAt:        quotedAt,
		FetchedAt:       formatFetchedAt(now),
	}, nil
}

func normalizeQuotedAt(raw string, fallback time.Time) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return fallback.UTC().Format(timeutil.TimestampUTCLayout), nil
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		timeutil.DateLayout,
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, cleaned); err == nil {
			return parsed.UTC().Format(timeutil.TimestampUTCLayout), nil
		}
	}
	return "", fmt.Errorf("invalid quoted_at %q", raw)
}
