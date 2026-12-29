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

func fetchYFinanceLiveQuote(ctx context.Context, opts *LiveQuotesSyncOptions, fetcher YFinanceQuoteFetcher, instrument MarketInstrument, now time.Time) (*LiveQuote, error) {
	candidates := CandidateYFinanceSymbols(instrument)
	var lastErr error
	for _, symbol := range candidates {
		raw, err := fetchYFinanceQuoteWithRetries(ctx, opts, symbol, fetcher)
		if err != nil {
			lastErr = err
			continue
		}
		quote, parseErr := ParseRawYFinanceQuote(raw, yfinanceFallbackCurrency(symbol, instrument.Currency), instrument.QuantityUnit, now)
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

func ParseRawYFinanceQuote(raw RawYFinanceQuote, fallbackCurrency, quantityUnit string, now time.Time) (*LiveQuote, error) {
	priceDec, ok := ParseDecimalValue(raw.Price)
	if !ok || priceDec.Sign() <= 0 {
		return nil, nil
	}
	currency, divisor := normalizeCurrencyAndDivisor(raw.Currency, fallbackCurrency)
	divisor = divisor.Mul(quantityUnitDivisor(quantityUnit))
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
