package etl

import (
	"context"
	"encoding/csv"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"pingfin/internal/db"
)

const (
	DefaultLiveQuotesInterval       = 5
	DefaultMarketHoursOnly          = true
	DefaultStooqQuoteURL            = "https://stooq.com/q/l/?s={symbol}&f=sd2t2ohlcv&h&e=csv"
	DefaultLiveQuoteRequestInterval = 250 * time.Millisecond
	DefaultLiveQuote429Backoff      = time.Second
	DefaultLiveQuote429Retries      = 2
)

type LiveQuotesSyncOptions struct {
	StooqFetcher         TextFetcher
	YFinanceFetcher      YFinanceFetcher
	YFinanceQuoteFetcher YFinanceQuoteFetcher
	YfinanceCmd          string
	StooqQuoteURL        string
	Now                  func() time.Time
	MarketHoursOnly      bool
	MinRequestInterval   time.Duration
	Max429Retries        int
	Backoff429           time.Duration
	Sleep                func(ctx context.Context, d time.Duration) error
	Log                  func(msg string, args ...any)
	ActiveRun            *ActiveRun
	BaseRowsWritten      int64
}

type LiveQuotesSyncSummary struct {
	InstrumentsTotal    int               `json:"instruments_total"`
	InstrumentsFetched  int               `json:"instruments_fetched"`
	RowsWritten         int64             `json:"rows_written"`
	QuotesStooq         int               `json:"quotes_stooq"`
	QuotesYFinance      int               `json:"quotes_yfinance"`
	SkippedMarketClosed int               `json:"skipped_market_closed"`
	SkippedNoData       int               `json:"skipped_no_data"`
	SkippedManual       int               `json:"skipped_manual"`
	MarketClosed        bool              `json:"market_closed"`
	SkippedLocked       bool              `json:"skipped_locked,omitempty"`
	Errors              map[string]string `json:"errors,omitempty"`
}

type LiveQuote struct {
	PriceMicros     int64
	PrevCloseMicros *int64
	Currency        string
	QuotedAt        string
	FetchedAt       string
}

type historyYFinanceQuoteFetcher struct {
	fetcher YFinanceFetcher
	now     func() time.Time
}

func (h *historyYFinanceQuoteFetcher) FetchQuote(ctx context.Context, symbol string) (RawYFinanceQuote, error) {
	now := h.now().UTC()
	start := now.AddDate(0, 0, -10).Format("2006-01-02")
	end := now.Format("2006-01-02")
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

func SyncLiveQuotes(ctx context.Context, mgr *db.DBManager, opts LiveQuotesSyncOptions) (LiveQuotesSyncSummary, error) {
	if mgr == nil {
		return LiveQuotesSyncSummary{}, fmt.Errorf("live quotes: nil db manager")
	}
	lock := NewQuoteLock(mgr.Path())
	ok, err := lock.TryAcquire()
	if err != nil {
		return LiveQuotesSyncSummary{}, err
	}
	if !ok {
		return LiveQuotesSyncSummary{SkippedLocked: true}, nil
	}
	defer lock.Release()
	return SyncLiveQuotesLocked(ctx, mgr, opts)
}

func SyncLiveQuotesLocked(ctx context.Context, mgr *db.DBManager, opts LiveQuotesSyncOptions) (LiveQuotesSyncSummary, error) {
	if mgr == nil {
		return LiveQuotesSyncSummary{}, fmt.Errorf("live quotes: nil db manager")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	summary := LiveQuotesSyncSummary{}

	settings, err := db.LoadMarketDataSettings(ctx, mgr.ReadQueries())
	if err != nil {
		return summary, err
	}
	instruments, err := mgr.ReadQueries().ListInstrumentsWithOpenQuantity(ctx)
	if err != nil {
		return summary, fmt.Errorf("list instruments with open quantity: %w", err)
	}
	summary.InstrumentsTotal = len(instruments)
	if len(instruments) == 0 {
		return summary, nil
	}
	yfState := buildLiveYFinanceState(&opts, nowFn)
	type quoteCandidate struct {
		instrument MarketInstrument
		chain      []MarketDataSource
	}
	eligible := make([]quoteCandidate, 0, len(instruments))
	for _, instrument := range instruments {
		marketInstrument := MarketInstrumentFromRow(instrument)
		if marketInstrument.PreferredProvider == PreferredManual {
			summary.SkippedManual++
			continue
		}
		chain := ResolveProviderChain(marketInstrument, settings, yfState.available)
		if len(chain) == 0 {
			setLiveQuoteError(&summary, opts, marketInstrument.Ticker, "no enabled market data provider configured")
			continue
		}
		if opts.MarketHoursOnly && !IsMarketOpenForMIC(marketInstrument.ExchangeMIC, now) {
			summary.SkippedMarketClosed++
			continue
		}
		eligible = append(eligible, quoteCandidate{instrument: marketInstrument, chain: chain})
	}
	if len(eligible) == 0 {
		if opts.MarketHoursOnly && summary.SkippedMarketClosed > 0 {
			summary.MarketClosed = true
		}
		return summary, nil
	}

	stooqProvider := buildLiveStooqProvider(opts, settings)

	sleep := opts.Sleep
	if sleep == nil {
		sleep = sleepContext
	}

	inputs := make([]db.LiveQuoteInput, 0, len(eligible))
	sources := make([]string, 0, len(eligible))

	for idx, candidate := range eligible {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		if idx > 0 && opts.MinRequestInterval > 0 {
			if err := sleep(ctx, opts.MinRequestInterval); err != nil {
				return summary, err
			}
		}
		marketInstrument := candidate.instrument
		chain := candidate.chain
		if opts.ActiveRun != nil {
			source := fmt.Sprintf("QUOTES:%s", marketInstrument.Ticker)
			rows := opts.BaseRowsWritten + summary.RowsWritten
			_ = opts.ActiveRun.UpdateProgress(ctx, &source, &rows)
		}
		var quote *LiveQuote
		var chosenSource string
		var providerErrors []string
		for _, source := range chain {
			if err := ctx.Err(); err != nil {
				return summary, err
			}
			switch source {
			case SourceStooq:
				if stooqProvider == nil {
					providerErrors = append(providerErrors, "STOOQ: provider not configured")
					continue
				}
				fetched, fetchErr := fetchStooqLiveQuote(ctx, stooqProvider, marketInstrument, now)
				if fetchErr != nil {
					providerErrors = append(providerErrors, "STOOQ: "+fetchErr.Error())
					continue
				}
				if fetched != nil {
					fetched.FetchedAt = formatFetchedAt(now)
					quote = fetched
					chosenSource = string(db.LiveQuoteSourceStooq)
				}
			case SourceYFinance:
				if !yfState.available || yfState.fetcher == nil {
					providerErrors = append(providerErrors, "YFINANCE: provider not configured")
					continue
				}
				fetched, fetchErr := fetchYFinanceLiveQuote(ctx, &opts, yfState.fetcher, marketInstrument, now)
				if fetchErr != nil {
					providerErrors = append(providerErrors, "YFINANCE: "+fetchErr.Error())
					continue
				}
				if fetched != nil {
					fetched.FetchedAt = formatFetchedAt(now)
					quote = fetched
					chosenSource = string(db.LiveQuoteSourceYFinance)
				}
			}
			if quote != nil {
				break
			}
		}
		if quote == nil {
			if len(providerErrors) > 0 {
				setLiveQuoteError(&summary, opts, marketInstrument.Ticker, strings.Join(providerErrors, "; "))
			} else {
				summary.SkippedNoData++
			}
			continue
		}
		inputs = append(inputs, db.LiveQuoteInput{
			InstrumentID:    marketInstrument.ID,
			PriceMicros:     quote.PriceMicros,
			PrevCloseMicros: quote.PrevCloseMicros,
			Currency:        quote.Currency,
			Source:          chosenSource,
			QuotedAt:        quote.QuotedAt,
			FetchedAt:       quote.FetchedAt,
		})
		sources = append(sources, chosenSource)
	}

	if len(inputs) == 0 {
		return summary, nil
	}
	written, err := db.WriteLiveQuotes(ctx, mgr, inputs)
	if err != nil {
		return summary, fmt.Errorf("write live quotes: %w", err)
	}
	summary.RowsWritten = written
	summary.InstrumentsFetched = len(inputs)
	for _, source := range sources {
		switch source {
		case string(db.LiveQuoteSourceStooq):
			summary.QuotesStooq++
		case string(db.LiveQuoteSourceYFinance):
			summary.QuotesYFinance++
		}
	}
	return summary, nil
}

func setLiveQuoteError(summary *LiveQuotesSyncSummary, opts LiveQuotesSyncOptions, ticker, message string) {
	if summary.Errors == nil {
		summary.Errors = map[string]string{}
	}
	summary.Errors[ticker] = message
	if opts.Log != nil {
		opts.Log("live quote fetch failed", "ticker", ticker, "error", message)
		return
	}
	slog.Warn("live quote fetch failed", "ticker", ticker, "error", message)
}

type liveYFinanceState struct {
	fetcher   YFinanceQuoteFetcher
	available bool
}

func buildLiveYFinanceState(opts *LiveQuotesSyncOptions, nowFn func() time.Time) liveYFinanceState {
	if opts.YFinanceQuoteFetcher != nil {
		return liveYFinanceState{fetcher: opts.YFinanceQuoteFetcher, available: true}
	}
	if opts.YFinanceFetcher != nil {
		if fetcher, ok := opts.YFinanceFetcher.(YFinanceQuoteFetcher); ok {
			return liveYFinanceState{fetcher: fetcher, available: true}
		}
		return liveYFinanceState{
			fetcher:   &historyYFinanceQuoteFetcher{fetcher: opts.YFinanceFetcher, now: nowFn},
			available: true,
		}
	}
	cmd := strings.TrimSpace(opts.YfinanceCmd)
	if cmd == "" {
		cmd = YFinanceCmdFromEnv()
	}
	sub := &SubprocessYFinanceFetcher{Command: cmd, Timeout: DefaultYFinanceTimeout}
	if !YFinanceAvailable(cmd) {
		return liveYFinanceState{}
	}
	return liveYFinanceState{fetcher: sub, available: true}
}

func buildLiveStooqProvider(opts LiveQuotesSyncOptions, settings db.MarketDataSettings) *StooqProvider {
	quoteURL := strings.TrimSpace(opts.StooqQuoteURL)
	if quoteURL == "" {
		quoteURL = DefaultStooqQuoteURL
	}
	config := StooqConfig{
		Enabled: true,
		BaseURL: quoteURL,
		APIKey:  strings.TrimSpace(settings.StooqAPIKey),
		Timeout: DefaultStooqTimeout,
	}
	provider := NewStooqProvider(config, opts.StooqFetcher)
	if opts.Max429Retries > 0 {
		provider.MaxRetries = opts.Max429Retries
	} else if opts.Max429Retries < 0 {
		provider.MaxRetries = 0
	}
	if opts.Backoff429 > 0 {
		provider.Backoff = opts.Backoff429
	}
	if opts.Sleep != nil {
		provider.Sleep = opts.Sleep
	}
	return provider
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
	stripped := strings.TrimSpace(csvText)
	if stripped == "" {
		return nil, nil
	}
	lowerBody := strings.ToLower(stripped)
	if stooqEmptyMarkers[lowerBody] {
		return nil, nil
	}
	firstLine := stripped
	if idx := strings.Index(firstLine, "\n"); idx >= 0 {
		firstLine = firstLine[:idx]
	}
	if stooqEmptyMarkers[strings.ToLower(strings.TrimSpace(firstLine))] {
		return nil, nil
	}
	for _, marker := range stooqRateLimitMarkers {
		if strings.Contains(lowerBody, marker) {
			msg := strings.TrimSpace(firstLine)
			if len(msg) > 120 {
				msg = msg[:120]
			}
			return nil, &StooqFetchError{Msg: fmt.Sprintf("Stooq rate limit or access error: %s", msg)}
		}
	}
	reader := csv.NewReader(strings.NewReader(stripped))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, &StooqFetchError{Msg: fmt.Sprintf("parse Stooq quote CSV: %v", err)}
	}
	if len(records) == 0 {
		return nil, nil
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
			QuotedAt:        quoted.UTC().Format(dateTimeLayout),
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
		quote, parseErr := ParseRawYFinanceQuote(raw, instrument.Currency, now)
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
	sleep := opts.Sleep
	if sleep == nil {
		sleep = sleepContext
	}
	var lastErr error
	for attempt := 0; ; attempt++ {
		raw, err := fetcher.FetchQuote(ctx, symbol)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		if isRateLimitError(err) && attempt < maxRetries {
			if serr := sleep(ctx, backoff<<attempt); serr != nil {
				return RawYFinanceQuote{}, serr
			}
			continue
		}
		return RawYFinanceQuote{}, lastErr
	}
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	if StatusCodeOfAny(err) == http.StatusTooManyRequests {
		return true
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "429") || strings.Contains(lower, "too many requests") || strings.Contains(lower, "rate limit") {
		return true
	}
	for _, marker := range stooqRateLimitMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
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
		return fallback.UTC().Format(dateTimeLayout), nil
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, cleaned); err == nil {
			return parsed.UTC().Format(dateTimeLayout), nil
		}
	}
	return "", fmt.Errorf("invalid quoted_at %q", raw)
}
