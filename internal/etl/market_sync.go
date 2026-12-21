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
)

// Default bounds for market sync politeness/retries.
const (
	DefaultMarketRequestInterval = 250 * time.Millisecond
	DefaultMarket429Retries      = 2
	DefaultMarket429Backoff      = time.Second
)

func stooqConfigFromSettings(s pdb.MarketDataSettings) StooqConfig {
	base := strings.TrimSpace(s.StooqBaseURL)
	if base == "" {
		base = DefaultStooqBaseURL
	}
	return StooqConfig{Enabled: true, BaseURL: base, APIKey: strings.TrimSpace(s.StooqAPIKey), Timeout: DefaultStooqTimeout}
}

// ResolveProviderChain determines the ordered providers for an instrument.
// Explicit per-instrument overrides are always honored: STOOQ is built into
// the Go binary, and an explicit YFINANCE override never silently falls back
// to Stooq. Only the default (AUTO) chain depends on the global strategy and
// on yfinance runtime availability.
func ResolveProviderChain(instrument MarketInstrument, settings pdb.MarketDataSettings, yfinanceAvailable bool) []MarketDataSource {
	switch instrument.PreferredProvider {
	case PreferredManual:
		return []MarketDataSource{}
	case PreferredYFinance:
		if yfinanceAvailable {
			return []MarketDataSource{SourceYFinance}
		}
		return []MarketDataSource{}
	case PreferredStooq:
		return []MarketDataSource{SourceStooq}
	}
	switch settings.MarketDataProvider {
	case pdb.ProviderYfinance:
		// "yfinance only" never silently substitutes Stooq.
		if yfinanceAvailable {
			return []MarketDataSource{SourceYFinance}
		}
		return []MarketDataSource{}
	case pdb.ProviderStooq:
		return []MarketDataSource{SourceStooq}
	case pdb.ProviderStooqWithYfinanceFallback:
		if yfinanceAvailable {
			return []MarketDataSource{SourceStooq, SourceYFinance}
		}
		return []MarketDataSource{SourceStooq}
	default: // pdb.ProviderYfinanceWithStooqFallback
		if yfinanceAvailable {
			return []MarketDataSource{SourceYFinance, SourceStooq}
		}
		// Keep the Go binary useful without Python/yfinance.
		return []MarketDataSource{SourceStooq}
	}
}

// InstrumentSyncOutcome is the per-instrument result.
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

// MarketSyncSummary aggregates a market-data ETL run.
type MarketSyncSummary struct {
	InstrumentsTotal    int                     `json:"instruments_total"`
	InstrumentsSynced   int                     `json:"instruments_synced"`
	InstrumentsUpToDate int                     `json:"instruments_up_to_date"`
	InstrumentsNoData   int                     `json:"instruments_no_data"`
	InstrumentsSkipped  int                     `json:"instruments_skipped"`
	InstrumentsFailed   int                     `json:"instruments_failed"`
	PricesWritten       int64                   `json:"prices_written"`
	DividendsWritten    int64                   `json:"dividends_written"`
	SplitsWritten       int64                   `json:"splits_written"`
	RowsWritten         int64                   `json:"rows_written"`
	Outcomes            []InstrumentSyncOutcome `json:"outcomes"`
}

// MarketSyncOptions controls SyncMarketData.
type MarketSyncOptions struct {
	ActiveRun       *ActiveRun
	BaseRowsWritten int64
	AsOfDate        string // "" = today (UTC)
	Providers       map[MarketDataSource]MarketProvider
	StooqFetcher    TextFetcher
	YFinanceFetcher YFinanceFetcher
	YfinanceCmd     string // "" = PINGFIN_YFINANCE_CMD env
	// MinRequestInterval politely spaces per-symbol requests (0 = no spacing;
	// CLI wiring passes DefaultMarketRequestInterval).
	MinRequestInterval time.Duration
	// Max429Retries bounds per-provider 429 retries (negative = default 2
	// is NOT applied here; 0 = no sync-level retry, providers may retry).
	Max429Retries int
	Backoff429    time.Duration
	Sleep         func(ctx context.Context, d time.Duration) error
	Now           func() time.Time
	Log           func(msg string, args ...any)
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
	return sleepContext
}

func nullInt64Ptr(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func formatFetchedAt(t time.Time) string { return t.UTC().Format(dateTimeLayout) }

func getLastPriceDate(ctx context.Context, db *sql.DB, instrumentID int64) (string, bool, error) {
	var maxDate sql.NullString
	err := db.QueryRowContext(ctx,
		"SELECT MAX(price_date) AS max_date FROM market_prices WHERE instrument_id = ?", instrumentID,
	).Scan(&maxDate)
	if err != nil {
		return "", false, err
	}
	if !maxDate.Valid || strings.TrimSpace(maxDate.String) == "" {
		return "", false, nil
	}
	return strings.TrimSpace(maxDate.String), true, nil
}

// marketDB is satisfied by both *sql.DB and *sql.Tx.
type marketDB interface {
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func upsertPrices(ctx context.Context, db marketDB, instrumentID int64, prices []PriceBar, fetchedAt string) (int64, error) {
	if len(prices) == 0 {
		return 0, nil
	}
	stmt, err := db.PrepareContext(ctx, `
		INSERT INTO market_prices (
			instrument_id, price_date, open_micros, high_micros, low_micros,
			close_micros, volume, currency, source, fetched_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (instrument_id, price_date) DO UPDATE SET
			open_micros = excluded.open_micros,
			high_micros = excluded.high_micros,
			low_micros = excluded.low_micros,
			close_micros = excluded.close_micros,
			volume = excluded.volume,
			currency = excluded.currency,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, bar := range prices {
		if _, err := stmt.ExecContext(ctx, instrumentID, bar.PriceDate,
			nullInt64Ptr(bar.OpenMicros), nullInt64Ptr(bar.HighMicros), nullInt64Ptr(bar.LowMicros),
			bar.CloseMicros, nullInt64Ptr(bar.Volume), bar.Currency, string(bar.Source), fetchedAt); err != nil {
			return 0, err
		}
	}
	return int64(len(prices)), nil
}

func upsertDividends(ctx context.Context, db marketDB, instrumentID int64, dividends []DividendEvent, fetchedAt string) (int64, error) {
	if len(dividends) == 0 {
		return 0, nil
	}
	stmt, err := db.PrepareContext(ctx, `
		INSERT INTO market_dividends (
			instrument_id, ex_date, amount_micros, currency, source, fetched_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (instrument_id, ex_date) DO UPDATE SET
			amount_micros = excluded.amount_micros,
			currency = excluded.currency,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, d := range dividends {
		if _, err := stmt.ExecContext(ctx, instrumentID, d.ExDate, d.AmountMicros, d.Currency, string(d.Source), fetchedAt); err != nil {
			return 0, err
		}
	}
	return int64(len(dividends)), nil
}

func upsertSplits(ctx context.Context, db marketDB, instrumentID int64, splits []SplitEvent, fetchedAt string) (int64, error) {
	if len(splits) == 0 {
		return 0, nil
	}
	stmt, err := db.PrepareContext(ctx, `
		INSERT INTO market_splits (
			instrument_id, split_date, ratio_e6, source, fetched_at
		) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (instrument_id, split_date) DO UPDATE SET
			ratio_e6 = excluded.ratio_e6,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, s := range splits {
		if _, err := stmt.ExecContext(ctx, instrumentID, s.SplitDate, s.RatioE6, string(s.Source), fetchedAt); err != nil {
			return 0, err
		}
	}
	return int64(len(splits)), nil
}

func is429(err error) bool {
	return err != nil && (StatusCodeOfAny(err) == 429 || strings.Contains(err.Error(), "429"))
}

func (o *MarketSyncOptions) fetchWithRetries(ctx context.Context, provider MarketProvider, instrument MarketInstrument, source MarketDataSource, startDate, endDate string) (ProviderFetchResult, error) {
	backoff := o.Backoff429
	if backoff <= 0 {
		backoff = DefaultMarket429Backoff
	}
	maxRetries := o.Max429Retries
	var lastErr error
	for attempt := 0; ; attempt++ {
		result, err := provider.Fetch(ctx, instrument, startDate, endDate)
		if err == nil {
			return result, nil
		}
		lastErr = err
		o.logWarn("market data fetch failed", "instrument", instrument.ExchangeMIC+":"+instrument.Ticker, "provider", string(source), "error", err.Error())
		if is429(err) && attempt < maxRetries {
			if serr := o.sleepFn()(ctx, backoff<<attempt); serr != nil {
				return ProviderFetchResult{}, serr
			}
			continue
		}
		return ProviderFetchResult{}, lastErr
	}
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
		msg := "No enabled market data provider configured for this instrument"
		if !yfinanceAvailable {
			msg = "yfinance is not configured (set PINGFIN_YFINANCE_CMD) and no other market data provider is enabled for this instrument"
		}
		base.Error = &msg
		return base
	}
	var errors []string
	var chosenProvider *MarketDataSource
	var chosenResult *ProviderFetchResult
	for _, source := range chain {
		provider, ok := providers[source]
		if !ok || provider == nil {
			errors = append(errors, fmt.Sprintf("%s: provider not configured", source))
			continue
		}
		result, err := opts.fetchWithRetries(ctx, provider, instrument, source, startDate, endDate)
		if err != nil {
			errors = append(errors, fmt.Sprintf("%s: %s", source, err.Error()))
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
	if chosenResult == nil {
		base.Status = "failed"
		msg := strings.Join(errors, "; ")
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
	// Single transaction across the three upserts + symbol persistence.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		base.Status = "failed"
		msg := err.Error()
		base.Error = &msg
		return base
	}
	defer func() { _ = tx.Rollback() }()
	pricesWritten, err := upsertPrices(ctx, tx, instrument.ID, chosenResult.Prices, fetchedAt)
	if err == nil {
		var divWritten int64
		divWritten, err = upsertDividends(ctx, tx, instrument.ID, chosenResult.Dividends, fetchedAt)
		base.DividendsWritten = divWritten
	}
	if err == nil {
		var splitsWritten int64
		splitsWritten, err = upsertSplits(ctx, tx, instrument.ID, chosenResult.Splits, fetchedAt)
		base.SplitsWritten = splitsWritten
	}
	if err == nil && persistedYFSymbol != nil {
		_, err = tx.ExecContext(ctx,
			"UPDATE instruments SET yfinance_symbol = ?, updated_at = ? WHERE id = ?",
			*persistedYFSymbol, fetchedAt, instrument.ID)
	}
	if err != nil {
		base.Status = "failed"
		msg := err.Error()
		base.Error = &msg
		base.PricesWritten, base.DividendsWritten, base.SplitsWritten = 0, 0, 0
		return base
	}
	if err := tx.Commit(); err != nil {
		base.Status = "failed"
		msg := err.Error()
		base.Error = &msg
		base.PricesWritten, base.DividendsWritten, base.SplitsWritten = 0, 0, 0
		return base
	}
	base.PricesWritten = pricesWritten
	base.Status = "synced"
	return base
}

// SyncMarketData runs incremental EOD sync for all instruments, isolating
// per-symbol failures and reporting live progress to the active etl_runs row.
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
		if isNoSuchTable(err) {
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

	// Resolve yfinance availability: injected fetcher/provider counts as
	// available; otherwise the subprocess command must resolve.
	yfAvailable := false
	yfCmd := strings.TrimSpace(opts.YfinanceCmd)
	if yfCmd == "" {
		yfCmd = YFinanceCmdFromEnv()
	}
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
	if _, ok := providers[SourceStooq]; !ok {
		providers[SourceStooq] = NewStooqProvider(stooqConfigFromSettings(settings), opts.StooqFetcher)
	}

	lastDates := map[int64]string{}
	for _, inst := range instruments {
		last, has, err := getLastPriceDate(ctx, db, inst.ID)
		if err != nil {
			return MarketSyncSummary{}, err
		}
		if has {
			lastDates[inst.ID] = last
		}
	}

	summary := MarketSyncSummary{
		InstrumentsTotal: len(instruments),
		Outcomes:         []InstrumentSyncOutcome{},
	}
	for idx, instrument := range instruments {
		if idx > 0 && opts.MinRequestInterval > 0 {
			if err := opts.sleepFn()(ctx, opts.MinRequestInterval); err != nil {
				return summary, err
			}
		}
		chain := ResolveProviderChain(instrument, settings, yfAvailable)
		startDate := ""
		if last, ok := lastDates[instrument.ID]; ok {
			if t, err := parseDate(last); err == nil {
				startDate = formatDate(t.AddDate(0, 0, 1))
			}
		}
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
						Error: strPtr(fmt.Sprint(r)),
					}
				}
			}()
			return syncSingleInstrument(ctx, db, instrument, chain, providers, startDate, endDate, yfAvailable, opts)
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
	return summary, nil
}
