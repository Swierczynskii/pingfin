package etl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"pingfin/internal/benchmarks"
	pdb "pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

type BenchmarkSyncOutcome struct {
	BenchmarkKey  string  `json:"benchmark_key"`
	Symbol        string  `json:"symbol"`
	ProviderUsed  *string `json:"provider_used,omitempty"`
	Status        string  `json:"status"`
	PricesWritten int64   `json:"prices_written"`
	Error         *string `json:"error,omitempty"`
}

type benchmarkSyncSummary struct {
	total         int
	synced        int
	upToDate      int
	noData        int
	failed        int
	pricesWritten int64
	outcomes      []BenchmarkSyncOutcome
}

func benchmarkMarketInstrument(cfg pdb.BenchmarkConfig) MarketInstrument {
	if def, ok := benchmarks.ByKey(cfg.Key); ok {
		return MarketInstrument{
			ExchangeMIC:       def.ExchangeMIC,
			Ticker:            def.Ticker,
			Name:              def.FallbackEN,
			Currency:          def.Currency,
			AssetClass:        "INDEX",
			YfinanceSymbol:    def.YFinanceSymbol,
			PreferredProvider: PreferredAuto,
		}
	}
	return MarketInstrument{
		Ticker:            cfg.Symbol,
		Name:              cfg.Label,
		Currency:          cfg.Currency,
		AssetClass:        "INDEX",
		YfinanceSymbol:    cfg.Symbol,
		PreferredProvider: PreferredAuto,
	}
}

func lastBenchmarkPriceDate(ctx context.Context, db *sql.DB, benchmarkKey string) (string, bool, error) {
	var maxDate sql.NullString
	err := db.QueryRowContext(ctx,
		"SELECT MAX(price_date) AS max_date FROM benchmark_prices WHERE benchmark_key = ?", benchmarkKey,
	).Scan(&maxDate)
	if err != nil {
		return "", false, err
	}
	if !maxDate.Valid || maxDate.String == "" {
		return "", false, nil
	}
	return maxDate.String, true, nil
}

func benchmarkHasMismatchedSymbol(ctx context.Context, db *sql.DB, benchmarkKey, currentSymbol string) (bool, error) {
	var mismatched int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = ? AND symbol <> ?",
		benchmarkKey, currentSymbol,
	).Scan(&mismatched); err != nil {
		return false, err
	}
	return mismatched > 0, nil
}

func syncSingleBenchmark(ctx context.Context, db *sql.DB, cfg pdb.BenchmarkConfig, chain []MarketDataSource, providers map[MarketDataSource]MarketProvider, startDate, endDate string, replaceExisting, yfinanceAvailable bool, opts MarketSyncOptions) BenchmarkSyncOutcome {
	outcome := BenchmarkSyncOutcome{
		BenchmarkKey: cfg.Key,
		Symbol:       cfg.Symbol,
	}
	if startDate != "" && endDate != "" && startDate > endDate {
		outcome.Status = "up_to_date"
		return outcome
	}
	if len(chain) == 0 {
		outcome.Status = "failed"
		msg := noProviderMessage(yfinanceAvailable)
		outcome.Error = &msg
		return outcome
	}
	instrument := benchmarkMarketInstrument(cfg)
	chosenProvider, chosenResult, errs := fetchFromProviderChain(ctx, instrument, chain, providers, startDate, endDate, opts)
	if chosenResult == nil {
		outcome.Status = "failed"
		msg := "All providers failed"
		if len(errs) > 0 {
			msg = strings.Join(errs, "; ")
		}
		outcome.Error = &msg
		return outcome
	}
	if chosenProvider != nil {
		s := string(*chosenProvider)
		outcome.ProviderUsed = &s
	}
	if len(chosenResult.Prices) == 0 {
		if startDate == "" {
			outcome.Status = "no_data"
		} else {
			outcome.Status = "up_to_date"
		}
		return outcome
	}
	fetchedAt := formatFetchedAt(opts.now())
	symbol := ResolveYFinanceSymbol(instrument)
	written, err := persistBenchmarkPrices(ctx, db, cfg.Key, symbol, chosenResult.Prices, fetchedAt, replaceExisting)
	if err != nil {
		outcome.Status = "failed"
		msg := err.Error()
		outcome.Error = &msg
		return outcome
	}
	if written == 0 {
		outcome.Status = "failed"
		msg := "missing currency for benchmark prices"
		outcome.Error = &msg
		return outcome
	}
	outcome.PricesWritten = written
	outcome.Status = "synced"
	return outcome
}

func syncBenchmarkIndices(ctx context.Context, db *sql.DB, settings pdb.MarketDataSettings, providers map[MarketDataSource]MarketProvider, endDate string, yfinanceAvailable bool, opts MarketSyncOptions, throttle *requestThrottle, existingRows int64) (benchmarkSyncSummary, error) {
	configs := settings.EnabledBenchmarks
	if throttle == nil {
		throttle = newRequestThrottle(opts)
	}
	summary := benchmarkSyncSummary{
		total:    len(configs),
		outcomes: make([]BenchmarkSyncOutcome, 0, len(configs)),
	}
	for _, cfg := range configs {
		if err := throttle.wait(ctx); err != nil {
			return summary, err
		}
		instrument := benchmarkMarketInstrument(cfg)
		symbol := ResolveYFinanceSymbol(instrument)
		replaceExisting, err := benchmarkHasMismatchedSymbol(ctx, db, cfg.Key, symbol)
		if err != nil {
			return summary, err
		}
		startDate := ""
		if !replaceExisting {
			last, has, err := lastBenchmarkPriceDate(ctx, db, cfg.Key)
			if err != nil {
				return summary, err
			}
			if has {
				if t, parseErr := parseDate(last); parseErr == nil {
					startDate = formatDate(t.AddDate(0, 0, 1))
				}
			}
		}
		chain := ResolveProviderChain(instrument, settings, yfinanceAvailable)
		if opts.ActiveRun != nil {
			label := "BENCHMARK"
			if len(chain) > 0 {
				label = string(chain[0])
			}
			src := fmt.Sprintf("%s:%s", label, instrument.Ticker)
			rowsNow := existingRows + summary.pricesWritten
			_ = opts.ActiveRun.UpdateProgress(ctx, &src, &rowsNow)
		}
		outcome := func() (out BenchmarkSyncOutcome) {
			defer func() {
				if r := recover(); r != nil {
					opts.logWarn("unexpected error syncing benchmark",
						"benchmark", cfg.Key, "symbol", cfg.Symbol, "error", fmt.Sprint(r))
					out = BenchmarkSyncOutcome{
						BenchmarkKey: cfg.Key, Symbol: cfg.Symbol,
						Status: "failed", Error: sqlutil.StrPtr(fmt.Sprint(r)),
					}
				}
			}()
			return syncSingleBenchmark(ctx, db, cfg, chain, providers, startDate, endDate, replaceExisting, yfinanceAvailable, opts)
		}()
		summary.outcomes = append(summary.outcomes, outcome)
		switch outcome.Status {
		case "synced":
			summary.synced++
		case "up_to_date":
			summary.upToDate++
		case "no_data":
			summary.noData++
		case "failed":
			summary.failed++
		}
		summary.pricesWritten += outcome.PricesWritten
	}
	return summary, nil
}

func topUpBenchmarkFXRates(ctx context.Context, q *sqlcdb.Queries, initialCurrencies map[string]bool, opts MarketSyncOptions) {
	benchCurrencies, err := q.ListBenchmarkCurrencies(ctx)
	if err != nil {
		if !sqlutil.IsNoSuchTable(err) {
			opts.logWarn("benchmark FX currency discovery failed", "error", err.Error())
		}
		return
	}
	seen := make(map[string]bool, len(benchCurrencies))
	targets := make([]string, 0, len(benchCurrencies))
	for _, raw := range benchCurrencies {
		code, nerr := NormalizeCurrency(raw)
		if nerr != nil || code == "PLN" || seen[code] {
			continue
		}
		seen[code] = true
		needsSync := !initialCurrencies[code]
		if !needsSync {
			maxDate, merr := q.GetMaxFxRateDate(ctx, code)
			if errors.Is(merr, sql.ErrNoRows) || (merr == nil && strings.TrimSpace(maxDate) == "") {
				needsSync = true
			}
		}
		if needsSync {
			targets = append(targets, code)
		}
	}
	if len(targets) == 0 {
		return
	}
	if _, err := SyncNBPFXRates(ctx, q, targets, NBPSyncOptions{
		Fetcher: opts.NBPFetcher,
		BaseURL: opts.NBPBaseURL,
		Now:     opts.now(),
	}); err != nil {
		opts.logWarn("benchmark FX top-up failed", "error", err.Error())
	}
}
