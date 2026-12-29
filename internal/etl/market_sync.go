package etl

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	pdb "pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

const (
	DefaultMarketRequestInterval = 250 * time.Millisecond
	DefaultMarket429Retries      = 2
	DefaultMarket429Backoff      = time.Second
)

type InstrumentSyncOutcome struct {
	InstrumentID     int64   `json:"instrument_id"`
	Ticker           string  `json:"ticker"`
	ExchangeMIC      string  `json:"exchange_mic"`
	ProviderUsed     *string `json:"provider_used,omitempty"`
	ResolvedSymbol   *string `json:"resolved_symbol,omitempty"`
	Status           string  `json:"status"`
	PricesWritten    int64   `json:"prices_written"`
	DividendsWritten int64   `json:"dividends_written"`
	SplitsWritten    int64   `json:"splits_written"`
	Error            *string `json:"error,omitempty"`
}

type MarketSyncSummary struct {
	InstrumentsTotal       int                     `json:"instruments_total"`
	InstrumentsSynced      int                     `json:"instruments_synced"`
	InstrumentsUpToDate    int                     `json:"instruments_up_to_date"`
	InstrumentsNoData      int                     `json:"instruments_no_data"`
	InstrumentsSkipped     int                     `json:"instruments_skipped"`
	InstrumentsFailed      int                     `json:"instruments_failed"`
	PricesWritten          int64                   `json:"prices_written"`
	DividendsWritten       int64                   `json:"dividends_written"`
	SplitsWritten          int64                   `json:"splits_written"`
	RowsWritten            int64                   `json:"rows_written"`
	BenchmarksTotal        int                     `json:"benchmarks_total"`
	BenchmarksSynced       int                     `json:"benchmarks_synced"`
	BenchmarksUpToDate     int                     `json:"benchmarks_up_to_date"`
	BenchmarksNoData       int                     `json:"benchmarks_no_data"`
	BenchmarksFailed       int                     `json:"benchmarks_failed"`
	BenchmarkPricesWritten int64                   `json:"benchmark_prices_written"`
	BenchmarkOutcomes      []BenchmarkSyncOutcome  `json:"benchmark_outcomes"`
	Outcomes               []InstrumentSyncOutcome `json:"outcomes"`
}

type MarketSyncOptions struct {
	ActiveRun          *ActiveRun
	BaseRowsWritten    int64
	AsOfDate           string
	IncludeHistorical  bool
	Providers          map[MarketDataSource]MarketProvider
	YFinanceFetcher    YFinanceFetcher
	YfinanceCmd        string
	NBPFetcher         Fetcher
	NBPBaseURL         string
	SyncBenchmarkFX    bool
	MinRequestInterval time.Duration
	Max429Retries      int
	Backoff429         time.Duration
	Sleep              func(ctx context.Context, d time.Duration) error
	Now                func() time.Time
	Log                func(msg string, args ...any)
}

func (o *MarketSyncOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *MarketSyncOptions) logWarn(msg string, args ...any) {
	if o.Log != nil {
		o.Log(msg, args...)
		return
	}
	slog.Warn(msg, args...)
}

func (o *MarketSyncOptions) sleepFn() func(context.Context, time.Duration) error {
	if o.Sleep != nil {
		return o.Sleep
	}
	return timeutil.SleepContext
}

type requestThrottle struct {
	prior    bool
	interval time.Duration
	sleep    func(context.Context, time.Duration) error
}

func newRequestThrottle(opts MarketSyncOptions) *requestThrottle {
	return &requestThrottle{interval: opts.MinRequestInterval, sleep: opts.sleepFn()}
}

func (t *requestThrottle) wait(ctx context.Context) error {
	if t.prior && t.interval > 0 {
		if err := t.sleep(ctx, t.interval); err != nil {
			return err
		}
	}
	t.prior = true
	return nil
}

func (o *MarketSyncOptions) fetchWithRetries(ctx context.Context, provider MarketProvider, instrument MarketInstrument, source MarketDataSource, startDate, endDate string) (ProviderFetchResult, error) {
	backoff := o.Backoff429
	if backoff <= 0 {
		backoff = DefaultMarket429Backoff
	}
	onErr := func(err error) {
		o.logWarn("market data fetch failed", "instrument", instrument.ExchangeMIC+":"+instrument.Ticker, "provider", string(source), "error", err.Error())
	}
	return retryWithBackoff(ctx, o.Max429Retries, backoff, o.sleepFn(), is429, onErr, func() (ProviderFetchResult, error) {
		return provider.Fetch(ctx, instrument, startDate, endDate)
	})
}

func fetchFromProviderChain(ctx context.Context, instrument MarketInstrument, chain []MarketDataSource, providers map[MarketDataSource]MarketProvider, startDate, endDate string, opts MarketSyncOptions) (*MarketDataSource, *ProviderFetchResult, []string) {
	var errs []string
	var chosenProvider *MarketDataSource
	var chosenResult *ProviderFetchResult
	for _, source := range chain {
		provider, ok := providers[source]
		if !ok || provider == nil {
			errs = append(errs, fmt.Sprintf("%s: provider not configured", source))
			continue
		}
		result, err := opts.fetchWithRetries(ctx, provider, instrument, source, startDate, endDate)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %s", source, err.Error()))
			continue
		}
		src := source
		chosenProvider = &src
		r := result
		chosenResult = &r
		if !result.IsEmpty() {
			break
		}
	}
	return chosenProvider, chosenResult, errs
}

func noProviderMessage(yfinanceAvailable bool) string {
	if !yfinanceAvailable {
		return "yfinance is not configured (set PINGFIN_YFINANCE_CMD) and no other market data provider is enabled for this instrument"
	}
	return "No enabled market data provider configured for this instrument"
}

func syncSingleInstrument(ctx context.Context, db *sql.DB, instrument MarketInstrument, chain []MarketDataSource, providers map[MarketDataSource]MarketProvider, startDate, endDate string, yfinanceAvailable bool, opts MarketSyncOptions) InstrumentSyncOutcome {
	base := InstrumentSyncOutcome{
		InstrumentID: instrument.ID,
		Ticker:       instrument.Ticker,
		ExchangeMIC:  instrument.ExchangeMIC,
	}
	if instrument.PreferredProvider == PreferredManual {
		base.Status = "skipped_manual"
		return base
	}
	if startDate != "" && endDate != "" && startDate > endDate {
		base.Status = "up_to_date"
		return base
	}
	if len(chain) == 0 {
		base.Status = "failed"
		msg := noProviderMessage(yfinanceAvailable)
		base.Error = &msg
		return base
	}
	chosenProvider, chosenResult, errs := fetchFromProviderChain(ctx, instrument, chain, providers, startDate, endDate, opts)
	if chosenResult == nil {
		base.Status = "failed"
		msg := strings.Join(errs, "; ")
		if msg == "" {
			msg = "All providers failed"
		}
		base.Error = &msg
		return base
	}
	if chosenProvider != nil {
		s := string(*chosenProvider)
		base.ProviderUsed = &s
	}
	base.ResolvedSymbol = chosenResult.ResolvedSymbol
	if chosenResult.IsEmpty() {
		if startDate == "" {
			base.Status = "no_data"
		} else {
			base.Status = "up_to_date"
		}
		return base
	}
	fetchedAt := formatFetchedAt(opts.now())
	var persistedYFSymbol *string
	if chosenProvider != nil && *chosenProvider == SourceYFinance &&
		chosenResult.ResolvedSymbol != nil && *chosenResult.ResolvedSymbol != "" &&
		strings.TrimSpace(instrument.YfinanceSymbol) == "" &&
		*chosenResult.ResolvedSymbol != ResolveYFinanceSymbol(instrument) {
		persistedYFSymbol = chosenResult.ResolvedSymbol
	}
	pricesWritten, divWritten, splitsWritten, err := persistInstrumentMarketData(ctx, db, instrument.ID, chosenResult, fetchedAt, persistedYFSymbol)
	if err != nil {
		base.Status = "failed"
		msg := err.Error()
		base.Error = &msg
		return base
	}
	base.PricesWritten = pricesWritten
	base.DividendsWritten = divWritten
	base.SplitsWritten = splitsWritten
	base.Status = "synced"
	return base
}

func SyncMarketData(ctx context.Context, db *sql.DB, q *sqlcdb.Queries, opts MarketSyncOptions) (MarketSyncSummary, error) {
	endDate := strings.TrimSpace(opts.AsOfDate)
	if endDate == "" {
		endDate = formatDate(opts.now().UTC())
	}
	settings, err := pdb.LoadMarketDataSettings(ctx, q)
	if err != nil {
		return MarketSyncSummary{}, err
	}
	rows, err := q.ListInstruments(ctx)
	if err != nil {
		if sqlutil.IsNoSuchTable(err) {
			rows = nil
		} else {
			return MarketSyncSummary{}, err
		}
	}
	instruments := make([]MarketInstrument, 0, len(rows))
	for _, r := range rows {
		instruments = append(instruments, MarketInstrumentFromRow(r))
	}
	sort.Slice(instruments, func(i, j int) bool { return instruments[i].ID < instruments[j].ID })

	yfAvailable := false
	yfCmd := resolveYFinanceCmd(opts.YfinanceCmd)
	if opts.YFinanceFetcher != nil {
		yfAvailable = true
	} else if opts.Providers != nil {
		if _, ok := opts.Providers[SourceYFinance]; ok {
			yfAvailable = true
		}
	} else {
		yfAvailable = YFinanceAvailable(yfCmd)
	}

	providers := map[MarketDataSource]MarketProvider{}
	if opts.Providers != nil {
		for k, v := range opts.Providers {
			providers[k] = v
		}
	}
	if _, ok := providers[SourceYFinance]; !ok {
		if opts.YFinanceFetcher != nil {
			providers[SourceYFinance] = &YFinanceProvider{Fetcher: opts.YFinanceFetcher}
		} else {
			providers[SourceYFinance] = &YFinanceProvider{Fetcher: &SubprocessYFinanceFetcher{Command: yfCmd}}
		}
	}

	var activity map[int64]instrumentActivity
	if !opts.IncludeHistorical {
		activity, err = loadInstrumentActivity(ctx, q)
		if err != nil {
			return MarketSyncSummary{}, err
		}
	}

	type instrumentSyncTarget struct {
		instrument MarketInstrument
		startDate  string
		endDate    string
	}
	targets := make([]instrumentSyncTarget, 0, len(instruments))
	for _, inst := range instruments {
		bounds, berr := getPriceDateBounds(ctx, db, inst.ID)
		if berr != nil {
			return MarketSyncSummary{}, berr
		}
		if opts.IncludeHistorical {
			startDate := ""
			if bounds.has {
				if t, err := parseDate(bounds.maxDate); err == nil {
					startDate = formatDate(t.AddDate(0, 0, 1))
				}
			}
			targets = append(targets, instrumentSyncTarget{
				instrument: inst,
				startDate:  startDate,
				endDate:    endDate,
			})
			continue
		}
		act := activity[inst.ID]
		if act.hasOpenPosition {
			startDate := ""
			if bounds.has {
				if t, err := parseDate(bounds.maxDate); err == nil {
					startDate = formatDate(t.AddDate(0, 0, 1))
				}
			}
			targets = append(targets, instrumentSyncTarget{
				instrument: inst,
				startDate:  startDate,
				endDate:    endDate,
			})
			continue
		}
		if act.hasClosedWindow && inst.PreferredProvider != PreferredManual {
			startDate, targetEnd, needsSync := closedWindowSyncRange(inst, act.firstBuyDate, act.lastSellDate, endDate, bounds)
			if needsSync {
				targets = append(targets, instrumentSyncTarget{
					instrument: inst,
					startDate:  startDate,
					endDate:    targetEnd,
				})
			}
		}
	}

	summary := MarketSyncSummary{
		InstrumentsTotal: len(targets),
		Outcomes:         []InstrumentSyncOutcome{},
	}
	throttle := newRequestThrottle(opts)
	for _, target := range targets {
		instrument := target.instrument
		if instrument.PreferredProvider != PreferredManual &&
			(target.startDate == "" || target.endDate == "" || target.startDate <= target.endDate) {
			if err := throttle.wait(ctx); err != nil {
				return summary, err
			}
		}
		chain := ResolveProviderChain(instrument, settings, yfAvailable)
		if opts.ActiveRun != nil {
			label := "PRICES"
			if len(chain) > 0 {
				label = string(chain[0])
			}
			src := fmt.Sprintf("%s:%s", label, instrument.Ticker)
			rowsNow := opts.BaseRowsWritten + summary.RowsWritten
			_ = opts.ActiveRun.UpdateProgress(ctx, &src, &rowsNow)
		}
		outcome := func() (out InstrumentSyncOutcome) {
			defer func() {
				if r := recover(); r != nil {
					opts.logWarn("unexpected error syncing instrument",
						"instrument", instrument.ExchangeMIC+":"+instrument.Ticker, "error", fmt.Sprint(r))
					out = InstrumentSyncOutcome{
						InstrumentID: instrument.ID, Ticker: instrument.Ticker,
						ExchangeMIC: instrument.ExchangeMIC, Status: "failed",
						Error: sqlutil.StrPtr(fmt.Sprint(r)),
					}
				}
			}()
			return syncSingleInstrument(ctx, db, instrument, chain, providers, target.startDate, target.endDate, yfAvailable, opts)
		}()
		summary.Outcomes = append(summary.Outcomes, outcome)
		switch outcome.Status {
		case "synced":
			summary.InstrumentsSynced++
		case "up_to_date":
			summary.InstrumentsUpToDate++
		case "no_data":
			summary.InstrumentsNoData++
		case "skipped_manual":
			summary.InstrumentsSkipped++
		case "failed":
			summary.InstrumentsFailed++
		}
		summary.PricesWritten += outcome.PricesWritten
		summary.DividendsWritten += outcome.DividendsWritten
		summary.SplitsWritten += outcome.SplitsWritten
		summary.RowsWritten += outcome.PricesWritten + outcome.DividendsWritten + outcome.SplitsWritten
		if opts.ActiveRun != nil {
			rowsNow := opts.BaseRowsWritten + summary.RowsWritten
			_ = opts.ActiveRun.UpdateProgress(ctx, nil, &rowsNow)
		}
	}

	var initialFXCurrencies map[string]bool
	if opts.SyncBenchmarkFX || opts.NBPFetcher != nil {
		if discovered, derr := DiscoverNBPCurrencies(ctx, q); derr == nil {
			initialFXCurrencies = make(map[string]bool, len(discovered))
			for _, c := range discovered {
				initialFXCurrencies[strings.ToUpper(strings.TrimSpace(c))] = true
			}
		}
	}

	benchmarks, err := syncBenchmarkIndices(ctx, db, settings, providers, endDate, yfAvailable, opts, throttle, opts.BaseRowsWritten+summary.RowsWritten)
	if err != nil {
		return summary, err
	}
	summary.BenchmarksTotal = benchmarks.total
	summary.BenchmarksSynced = benchmarks.synced
	summary.BenchmarksUpToDate = benchmarks.upToDate
	summary.BenchmarksNoData = benchmarks.noData
	summary.BenchmarksFailed = benchmarks.failed
	summary.BenchmarkPricesWritten = benchmarks.pricesWritten
	summary.BenchmarkOutcomes = benchmarks.outcomes
	summary.RowsWritten += benchmarks.pricesWritten

	if (opts.SyncBenchmarkFX || opts.NBPFetcher != nil) && benchmarks.pricesWritten > 0 {
		topUpBenchmarkFXRates(ctx, q, initialFXCurrencies, opts)
	}

	if opts.ActiveRun != nil {
		rowsNow := opts.BaseRowsWritten + summary.RowsWritten
		_ = opts.ActiveRun.UpdateProgress(ctx, nil, &rowsNow)
	}
	return summary, nil
}
