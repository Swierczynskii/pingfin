package etl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	pdb "pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

func UpsertFXRates(ctx context.Context, q *sqlcdb.Queries, records []RateRecord, fetchedAt string) (int64, error) {
	if len(records) == 0 {
		return 0, nil
	}
	if fetchedAt == "" {
		fetchedAt = UtcNowISO()
	}
	var total int64
	for _, r := range records {
		res, err := q.UpsertFxRate(ctx, sqlcdb.UpsertFxRateParams{
			RateDate: r.RateDate, Currency: r.Currency, RateE6: r.RateE6,
			TableNo: r.TableNo, Source: r.Source, FetchedAt: fetchedAt,
		})
		if err != nil {
			return total, fmt.Errorf("upsert fx rate %s %s: %w", r.RateDate, r.Currency, err)
		}
		n, _ := res.RowsAffected()
		if n < 0 {
			n = 1
		}
		total += n
	}
	return total, nil
}

func ResolveDefaultStartDate(ctx context.Context, q *sqlcdb.Queries) (string, error) {
	row, err := q.GetMinTransactionTradeDate(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DefaultNBPStartDate, nil
		}
		return "", err
	}
	if row != "" {
		d, err := parseDate(row)
		if err != nil {
			return "", err
		}
		return formatDate(d), nil
	}
	return DefaultNBPStartDate, nil
}

func DiscoverNBPCurrencies(ctx context.Context, q *sqlcdb.Queries) ([]string, error) {
	return DiscoverNBPCurrenciesWithDefaults(ctx, q, DefaultNBPCurrencies)
}

func DiscoverNBPCurrenciesWithDefaults(ctx context.Context, q *sqlcdb.Queries, defaults []string) ([]string, error) {
	seen := map[string]bool{}
	ordered := []string{}
	for _, code := range defaults {
		n, err := NormalizeCurrency(code)
		if err != nil {
			return nil, err
		}
		if n != "PLN" && !seen[n] {
			seen[n] = true
			ordered = append(ordered, n)
		}
	}
	discoveredSet := map[string]bool{}
	collect := func(codes []string) error {
		for _, c := range codes {
			if strings.TrimSpace(c) == "" {
				continue
			}
			n, err := NormalizeCurrency(c)
			if err != nil {
				return err
			}
			if n != "PLN" && !seen[n] {
				discoveredSet[n] = true
			}
		}
		return nil
	}
	lists := []func() ([]string, error){
		func() ([]string, error) { return q.ListAccountCurrencies(ctx) },
		func() ([]string, error) { return q.ListInstrumentCurrencies(ctx) },
		func() ([]string, error) { return q.ListTransactionCurrencies(ctx) },
		func() ([]string, error) { return q.ListCashBalanceCurrencies(ctx) },
		func() ([]string, error) { return q.ListManualPriceCurrencies(ctx) },
	}
	for _, fn := range lists {
		codes, err := fn()
		if err != nil {
			if sqlutil.IsNoSuchTable(err) {
				continue
			}
			return nil, err
		}
		if err := collect(codes); err != nil {
			return nil, err
		}
	}
	enabledKeys, err := pdb.LoadEnabledBenchmarks(ctx, q)
	if err != nil {
		return nil, err
	}
	benchmarkCurrencies := make([]string, 0, len(enabledKeys))
	for _, cfg := range enabledKeys {
		benchmarkCurrencies = append(benchmarkCurrencies, cfg.Currency)
	}
	if err := collect(benchmarkCurrencies); err != nil {
		return nil, err
	}
	priceCurrencies, err := q.ListBenchmarkCurrencies(ctx)
	if err != nil {
		if !sqlutil.IsNoSuchTable(err) {
			return nil, err
		}
		priceCurrencies = nil
	}
	if err := collect(priceCurrencies); err != nil {
		return nil, err
	}
	discovered := make([]string, 0, len(discoveredSet))
	for c := range discoveredSet {
		discovered = append(discovered, c)
	}
	sort.Strings(discovered)
	ordered = append(ordered, discovered...)
	return ordered, nil
}

func resolveCurrencyStartDate(ctx context.Context, q *sqlcdb.Queries, currency, explicitStart, fallbackStart string) (string, error) {
	maxDate, err := q.GetMaxFxRateDate(ctx, currency)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if maxDate != "" {
		d, err := parseDate(maxDate)
		if err != nil {
			return "", err
		}
		next := formatDate(d.AddDate(0, 0, 1))
		if explicitStart != "" {
			exp, _ := parseDate(explicitStart)
			nextT, _ := parseDate(next)
			if exp.After(nextT) {
				return explicitStart, nil
			}
			return next, nil
		}
		return next, nil
	}
	if explicitStart != "" {
		return explicitStart, nil
	}
	return fallbackStart, nil
}

type NBPSyncOptions struct {
	StartDate  string
	EndDate    string
	Fetcher    Fetcher
	BaseURL    string
	OnProgress func(currency string, totalRows int64)
	Now        time.Time
}

func SyncNBPFXRates(ctx context.Context, q *sqlcdb.Queries, currencies []string, opts NBPSyncOptions) (NbpSyncSummary, error) {
	effectiveEnd := opts.EndDate
	if effectiveEnd == "" {
		if !opts.Now.IsZero() {
			n := opts.Now
			effectiveEnd = formatDate(timeutil.Date(n.Year(), n.Month(), n.Day()))
		} else {
			effectiveEnd = formatDate(TodayDate())
		}
	}
	seen := map[string]bool{}
	targets := []string{}
	for _, raw := range currencies {
		code, err := NormalizeCurrency(raw)
		if err != nil {
			return NbpSyncSummary{}, err
		}
		if code == "PLN" || seen[code] {
			continue
		}
		seen[code] = true
		targets = append(targets, code)
	}
	summary := NbpSyncSummary{
		PerCurrency: map[string]int64{},
		Errors:      map[string]string{},
		Details:     map[string]NbpCurrencyResult{},
		Status:      "succeeded",
	}
	if len(targets) == 0 {
		return summary, nil
	}
	fallback := opts.StartDate
	if fallback == "" {
		d, err := ResolveDefaultStartDate(ctx, q)
		if err != nil {
			return summary, err
		}
		fallback = d
	}
	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = NewNBPHTTPFetcher()
	}
	var total int64
	for _, code := range targets {
		currencyStart, err := resolveCurrencyStartDate(ctx, q, code, opts.StartDate, fallback)
		if err != nil {
			return summary, err
		}
		chunks, err := ChunkDateRange(currencyStart, effectiveEnd, NBPMaxRangeDays)
		if err != nil {
			return summary, err
		}
		var currencyRows int64
		chunksRequested := 0
		var currencyErr error
		for _, ch := range chunks {
			chunksRequested++
			records, ferr := FetchNBPTableAChunk(ctx, fetcher, opts.BaseURL, code, ch[0], ch[1])
			if ferr != nil {
				currencyErr = ferr
				break
			}
			written, uerr := UpsertFXRates(ctx, q, records, "")
			if uerr != nil {
				currencyErr = uerr
				break
			}
			currencyRows += written
			total += written
			if opts.OnProgress != nil {
				opts.OnProgress(code, total)
			}
		}
		if currencyErr != nil {
			var fe *FetchError
			if !errors.As(currencyErr, &fe) {
				return summary, currencyErr
			}
			msg := currencyErr.Error()
			summary.Errors[code] = msg
			summary.PerCurrency[code] = currencyRows
			summary.Details[code] = NbpCurrencyResult{
				Currency: code, StartDate: &currencyStart, EndDate: effectiveEnd,
				ChunksRequested: chunksRequested, RowsWritten: currencyRows, Error: &msg,
			}
			continue
		}
		summary.PerCurrency[code] = currencyRows
		var startPtr *string
		if len(chunks) > 0 {
			startPtr = &currencyStart
		}
		summary.Details[code] = NbpCurrencyResult{
			Currency: code, StartDate: startPtr, EndDate: effectiveEnd,
			ChunksRequested: chunksRequested, RowsWritten: currencyRows,
		}
	}
	summary.RowsWritten = total
	if len(summary.Errors) == 0 {
		summary.Status = "succeeded"
	} else if len(summary.Errors) < len(targets) {
		summary.Status = "partial"
	} else {
		summary.Status = "failed"
	}
	return summary, nil
}
