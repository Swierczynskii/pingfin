package etl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

func UpsertCpiRecords(ctx context.Context, q *sqlcdb.Queries, records []GusCpiRecord, updatedAt string) (int64, error) {
	if len(records) == 0 {
		return 0, nil
	}
	if updatedAt == "" {
		updatedAt = UtcNowISO()
	}
	var total int64
	for _, r := range records {
		res, err := q.UpsertGusCpiMonthly(ctx, sqlcdb.UpsertGusCpiMonthlyParams{
			YearMonth: r.YearMonth, YoyBps: r.YoyBps, Notes: r.Notes,
			CreatedAt: updatedAt, UpdatedAt: updatedAt,
		})
		if err != nil {
			return total, fmt.Errorf("upsert cpi %s: %w", r.YearMonth, err)
		}
		n, _ := res.RowsAffected()
		if n < 0 {
			n = 1
		}
		total += n
	}
	return total, nil
}

func minMonthOf(vals []string) (YearMonth, bool) {
	var best *YearMonth
	for _, v := range vals {
		if v == "" {
			continue
		}
		d, err := parseDate(v)
		if err != nil {
			continue
		}
		ym := YearMonth{Year: d.Year(), Month: int(d.Month())}
		if best == nil || ym.Less(*best) {
			cp := ym
			best = &cp
		}
	}
	if best == nil {
		return YearMonth{}, false
	}
	return *best, true
}

func ResolveDefaultCPIStartMonth(ctx context.Context, q *sqlcdb.Queries) (YearMonth, error) {
	var dates []string
	if txDate, err := q.GetMinTransactionTradeDate(ctx); err == nil {
		dates = append(dates, txDate)
	} else if !errors.Is(err, sql.ErrNoRows) && !sqlutil.IsNoSuchTable(err) {
		return YearMonth{}, err
	}
	if bondDate, err := q.GetMinBondPurchaseDate(ctx); err == nil {
		dates = append(dates, bondDate)
	} else if !errors.Is(err, sql.ErrNoRows) && !sqlutil.IsNoSuchTable(err) {
		return YearMonth{}, err
	}
	if ym, ok := minMonthOf(dates); ok {
		return ym, nil
	}
	return YearMonth{Year: DefaultCPIStartYear, Month: 1}, nil
}

func selectMonthsToFetch(ctx context.Context, q *sqlcdb.Queries, historyStart, effectiveEnd YearMonth, explicitStart bool, lookbackMonths int) ([]YearMonth, error) {
	allTarget := IterYearMonths(historyStart, effectiveEnd)
	if len(allTarget) == 0 || explicitStart {
		return allTarget, nil
	}
	existingStrs, err := q.ListCpiYearMonths(ctx)
	if err != nil {
		if sqlutil.IsNoSuchTable(err) {
			return allTarget, nil
		}
		return nil, err
	}
	if len(existingStrs) == 0 {
		return allTarget, nil
	}
	existing := map[string]bool{}
	var parsed []YearMonth
	for _, s := range existingStrs {
		existing[s] = true
		if ym, err := ParseYearMonth(s); err == nil {
			parsed = append(parsed, ym)
		}
	}
	missing := []YearMonth{}
	for _, ym := range allTarget {
		if !existing[ym.String()] {
			missing = append(missing, ym)
		}
	}
	latest := parsed[0]
	for _, ym := range parsed[1:] {
		if latest.Less(ym) {
			latest = ym
		}
	}
	lookback := lookbackMonths
	if lookback < 0 {
		lookback = 0
	}
	lookbackStart := ShiftYearMonth(latest, -lookback)
	if lookbackStart.Less(historyStart) {
		lookbackStart = historyStart
	}
	set := map[YearMonth]bool{}
	for _, ym := range missing {
		set[ym] = true
	}
	for _, ym := range IterYearMonths(lookbackStart, effectiveEnd) {
		set[ym] = true
	}
	out := make([]YearMonth, 0, len(set))
	for ym := range set {
		out = append(out, ym)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Less(out[j]) })
	return out, nil
}

type CPISyncOptions struct {
	StartDate          string
	EndDate            string
	StartMonth         string
	EndMonth           string
	LookbackMonths     *int
	Fetcher            Fetcher
	BaseURL            string
	OnProgress         func(yearMonth string, totalRows int64)
	MinRequestInterval *time.Duration
	Sleep              func(time.Duration)
	Now                time.Time
}

func resolveBoundMonth(explicitMonth, explicitDate string) (YearMonth, bool, error) {
	if explicitMonth != "" {
		ym, err := ParseYearMonth(explicitMonth)
		return ym, err == nil, err
	}
	if explicitDate != "" {
		d, err := parseDate(explicitDate)
		if err != nil {
			return YearMonth{}, false, err
		}
		return YearMonth{Year: d.Year(), Month: int(d.Month())}, true, nil
	}
	return YearMonth{}, false, nil
}

func SyncGUSCPI(ctx context.Context, q *sqlcdb.Queries, opts CPISyncOptions) (GusCpiSyncSummary, error) {
	effectiveEnd, ok, err := resolveBoundMonth(opts.EndMonth, opts.EndDate)
	if err != nil {
		return GusCpiSyncSummary{}, err
	}
	if !ok {
		var now time.Time
		if !opts.Now.IsZero() {
			now = opts.Now
		} else {
			now = time.Now()
		}
		effectiveEnd = YearMonth{Year: now.Year(), Month: int(now.Month())}
	}
	resolvedStart, explicitStart, err := resolveBoundMonth(opts.StartMonth, opts.StartDate)
	if err != nil {
		return GusCpiSyncSummary{}, err
	}
	historyStart := resolvedStart
	if !explicitStart {
		hs, err := ResolveDefaultCPIStartMonth(ctx, q)
		if err != nil {
			return GusCpiSyncSummary{}, err
		}
		historyStart = hs
	}
	endStr := effectiveEnd.String()
	startStr := historyStart.String()
	empty := GusCpiSyncSummary{StartMonth: &startStr, EndMonth: endStr, Errors: map[string]string{}, Status: "succeeded"}
	if !historyStart.Less(effectiveEnd) && historyStart != effectiveEnd {
		return empty, nil
	}
	lookback := DefaultCPILookbackMonths
	if opts.LookbackMonths != nil {
		lookback = *opts.LookbackMonths
	}
	monthsToFetch, err := selectMonthsToFetch(ctx, q, historyStart, effectiveEnd, explicitStart, lookback)
	if err != nil {
		return GusCpiSyncSummary{}, err
	}
	if len(monthsToFetch) == 0 {
		return empty, nil
	}
	var interval time.Duration
	if opts.MinRequestInterval != nil {
		interval = *opts.MinRequestInterval
	} else if opts.Fetcher == nil {
		interval = DefaultGUSMinInterval
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = NewGUSHTTPFetcher()
	}
	var total int64
	monthsRequested := 0
	skipped := 0
	errs := map[string]string{}
	for idx, ym := range monthsToFetch {
		if idx > 0 && interval > 0 {
			sleep(interval)
		}
		ymStr := ym.String()
		monthsRequested++
		record, ferr := FetchGUSCpiMonth(ctx, fetcher, opts.BaseURL, ym.Year, ym.Month)
		if ferr != nil {
			errs[ymStr] = ferr.Error()
			if StatusCodeOf(ferr) == 429 {
				break
			}
			continue
		}
		if record == nil {
			skipped++
		} else {
			written, uerr := UpsertCpiRecords(ctx, q, []GusCpiRecord{*record}, "")
			if uerr != nil {
				return GusCpiSyncSummary{}, uerr
			}
			total += written
		}
		if opts.OnProgress != nil {
			opts.OnProgress(ymStr, total)
		}
	}
	status := "succeeded"
	if len(errs) > 0 {
		if len(errs) < monthsRequested {
			status = "partial"
		} else {
			status = "failed"
		}
	}
	first := monthsToFetch[0].String()
	return GusCpiSyncSummary{
		StartMonth: &first, EndMonth: endStr,
		MonthsRequested: monthsRequested, RowsWritten: total,
		MonthsSkippedUnpublished: skipped, Errors: errs, Status: status,
	}, nil
}
