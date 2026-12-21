package etl

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/timeutil"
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
		sleep = timeutil.SleepContext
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
	cmd := resolveYFinanceCmd(opts.YfinanceCmd)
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
