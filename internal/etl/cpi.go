package etl

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

// GUS DBW CPI constants (cpi.py).
const (
	DefaultGUSBaseURL           = "https://api-dbw.stat.gov.pl/api/1.1.0/variable/variable-data-section"
	GUSCPIVariableID            = 305
	GUSCPISectionCOICOP1999     = 736
	GUSCPISectionCOICOP2018     = 1698
	GUSCpiCOICOP2018StartYear   = 2026
	GUSCPIPosPoland             = 33617
	GUSCPIPosGoodsAllCOICOP1999 = 6656078
	GUSCPIPosGoodsAllCOICOP2018 = 14916914
	GUSCPIPosHouseholdAll       = 6902025
	GUSCpiMeasureYoY            = 5
	GUSPeriodJanOffset          = 246
	GUSPageSize                 = 5000
	GUSCpiSourceNote            = "GUS DBW"
	DefaultCPIStartYear         = 2020
	DefaultCPILookbackMonths    = 2
)

// GUS retry / pacing defaults.
const (
	DefaultGUSMinInterval  = 250 * time.Millisecond
	DefaultGUSMaxRetries   = 2
	DefaultGUSRetryBackoff = time.Second
)

// GusCpiRecord is a normalized monthly YoY CPI record (GusCpiRecord).
type GusCpiRecord struct {
	YearMonth string `json:"year_month"`
	YoyBps    int64  `json:"yoy_bps"`
	Notes     string `json:"notes"`
}

// GusCpiSyncSummary aggregates a CPI sync (GusCpiSyncSummary).
type GusCpiSyncSummary struct {
	StartMonth               *string           `json:"start_month"`
	EndMonth                 string            `json:"end_month"`
	MonthsRequested          int               `json:"months_requested"`
	RowsWritten              int64             `json:"rows_written"`
	MonthsSkippedUnpublished int               `json:"months_skipped_unpublished"`
	Errors                   map[string]string `json:"errors"`
	Status                   string            `json:"status"`
}

// YearMonth is a (year, month) pair.
type YearMonth struct {
	Year  int
	Month int
}

func (ym YearMonth) String() string { return FormatYearMonth(ym.Year, ym.Month) }
func (ym YearMonth) less(o YearMonth) bool {
	return ym.Year < o.Year || (ym.Year == o.Year && ym.Month < o.Month)
}

// ParseYearMonth parses YYYY-MM strictly (year >= 1900).
func ParseYearMonth(value string) (YearMonth, error) {
	cleaned := strings.TrimSpace(value)
	if len(cleaned) != 7 || cleaned[4] != '-' ||
		!isASCIIDigits(cleaned[:4]) || !isASCIIDigits(cleaned[5:]) {
		return YearMonth{}, fmt.Errorf("Invalid year-month %q (expected YYYY-MM)", value) //nolint:staticcheck // verbatim Python message parity
	}
	year, _ := strconv.Atoi(cleaned[:4])
	month, _ := strconv.Atoi(cleaned[5:])
	if year < 1900 || month < 1 || month > 12 {
		return YearMonth{}, fmt.Errorf("Invalid year-month %q (expected YYYY-MM with month 01..12)", value) //nolint:staticcheck // verbatim Python message parity
	}
	return YearMonth{Year: year, Month: month}, nil
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// FormatYearMonth formats (year, month) as YYYY-MM.
func FormatYearMonth(year, month int) string {
	return fmt.Sprintf("%04d-%02d", year, month)
}

// ShiftYearMonth shifts by delta calendar months.
func ShiftYearMonth(ym YearMonth, delta int) YearMonth {
	total := ym.Year*12 + (ym.Month - 1) + delta
	y, m := total/12, total%12
	if m < 0 {
		m += 12
		y--
	}
	return YearMonth{Year: y, Month: m + 1}
}

// IterYearMonths returns the inclusive chronological list start..end.
func IterYearMonths(start, end YearMonth) []YearMonth {
	if !start.less(end) && start != end {
		return nil
	}
	var out []YearMonth
	for cur := start; ; cur = ShiftYearMonth(cur, 1) {
		out = append(out, cur)
		if cur == end {
			break
		}
	}
	return out
}

// CpiIndexToYoyBps converts a GUS YoY index (prev year = 100) to bps.
func CpiIndexToYoyBps(index decimal.Decimal) (int64, error) {
	if index.Sign() <= 0 {
		return 0, fmt.Errorf("CPI index must be finite and > 0 (got %s)", index.String()) //nolint:staticcheck // verbatim Python message parity
	}
	bps := index.Sub(decimal.NewFromInt(100)).Mul(decimal.NewFromInt(100)).Round(0)
	return bps.IntPart(), nil
}

// ResolveGUSCpiSectionAndGoodsPos returns (id-przekroj, id-pozycja-2):
// COICOP 2018 (1698) from 2026, COICOP 1999 (736) before.
func ResolveGUSCpiSectionAndGoodsPos(year int) (int, int, error) {
	if year < 1900 {
		return 0, 0, fmt.Errorf("Invalid year for GUS CPI query: %d", year) //nolint:staticcheck // verbatim Python message parity
	}
	if year >= GUSCpiCOICOP2018StartYear {
		return GUSCPISectionCOICOP2018, GUSCPIPosGoodsAllCOICOP2018, nil
	}
	return GUSCPISectionCOICOP1999, GUSCPIPosGoodsAllCOICOP1999, nil
}

// BuildGUSCpiURL builds the GUS DBW variable-data-section URL.
func BuildGUSCpiURL(baseURL string, year, month, pageNumber int) (string, error) {
	if year < 1900 || month < 1 || month > 12 {
		return "", fmt.Errorf("Invalid year/month for GUS CPI query: (%d, %d)", year, month) //nolint:staticcheck // verbatim Python message parity
	}
	if pageNumber < 0 {
		return "", fmt.Errorf("page_number must be >= 0 (got %d)", pageNumber)
	}
	sectionID, _, _ := ResolveGUSCpiSectionAndGoodsPos(year)
	params := url.Values{}
	params.Set("id-zmienna", strconv.Itoa(GUSCPIVariableID))
	params.Set("id-przekroj", strconv.Itoa(sectionID))
	params.Set("id-rok", strconv.Itoa(year))
	params.Set("id-okres", strconv.Itoa(GUSPeriodJanOffset+month))
	params.Set("ile-na-stronie", strconv.Itoa(GUSPageSize))
	params.Set("numer-strony", strconv.Itoa(pageNumber))
	params.Set("lang", "pl")
	if baseURL == "" {
		baseURL = DefaultGUSBaseURL
	}
	return fmt.Sprintf("%s?%s", baseURL, params.Encode()), nil
}

func exactInt(v any, expected int64) bool {
	switch t := v.(type) {
	case int:
		return int64(t) == expected
	case int64:
		return t == expected
	case float64:
		return t == float64(expected)
	case json.Number:
		n, err := t.Int64()
		return err == nil && n == expected
	default:
		return false
	}
}

func parseGUSCpiPage(payload []byte, year, month int) (*GusCpiRecord, int, error) {
	ym := FormatYearMonth(year, month)
	if len(strings.TrimSpace(string(payload))) == 0 {
		return nil, 0, fmt.Errorf("Empty JSON response from GUS DBW for %s", ym) //nolint:staticcheck // verbatim Python message parity
	}
	parsed, err := decodeJSON(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("Invalid JSON in GUS DBW response for %s: %w", ym, err) //nolint:staticcheck // verbatim Python message parity
	}
	rawData, ok := parsed["data"].([]any)
	if !ok {
		return nil, 0, fmt.Errorf("Expected 'data' list in GUS DBW response for %s", ym) //nolint:staticcheck // verbatim Python message parity
	}
	pageCount := 0
	if raw, ok := parsed["page-count"]; ok && raw != nil {
		if n, err := decimalFromJSON(raw); err == nil && n.Sign() >= 0 {
			pageCount = int(n.IntPart())
		}
	}
	_, expectedGoodsPos, _ := ResolveGUSCpiSectionAndGoodsPos(year)
	for _, entry := range rawData {
		m, ok := entry.(map[string]any)
		if !ok {
			return nil, 0, fmt.Errorf("Invalid data entry in GUS DBW response for %s: %v", ym, entry) //nolint:staticcheck // verbatim Python message parity
		}
		if !exactInt(m["id-pozycja-1"], GUSCPIPosPoland) ||
			!exactInt(m["id-pozycja-2"], int64(expectedGoodsPos)) ||
			!exactInt(m["id-pozycja-3"], GUSCPIPosHouseholdAll) ||
			!exactInt(m["id-sposob-prezentacji-miara"], GUSCpiMeasureYoY) {
			continue
		}
		rawValue, ok := m["wartosc"]
		if !ok || rawValue == nil {
			continue
		}
		idx, err := decimalFromJSON(rawValue)
		if err != nil {
			return nil, 0, fmt.Errorf("Invalid CPI value in GUS DBW response for %s: %w", ym, err) //nolint:staticcheck // verbatim Python message parity
		}
		bps, err := CpiIndexToYoyBps(idx)
		if err != nil {
			return nil, 0, fmt.Errorf("Invalid CPI value in GUS DBW response for %s: %w", ym, err) //nolint:staticcheck // verbatim Python message parity
		}
		return &GusCpiRecord{YearMonth: ym, YoyBps: bps, Notes: GUSCpiSourceNote}, pageCount, nil
	}
	return nil, pageCount, nil
}

// FetchGUSCpiMonth fetches official YoY CPI for (year, month), paging
// through data until the matching row is found.
func FetchGUSCpiMonth(ctx context.Context, fetcher Fetcher, baseURL string, year, month int) (*GusCpiRecord, error) {
	if fetcher == nil {
		fetcher = NewGUSHTTPFetcher()
	}
	for page := 0; ; page++ {
		u, err := BuildGUSCpiURL(baseURL, year, month, page)
		if err != nil {
			return nil, err
		}
		body, err := fetcher.Fetch(ctx, u)
		if err != nil {
			if isNotFoundFetch(err) {
				return nil, nil
			}
			return nil, err
		}
		if body == nil {
			return nil, nil
		}
		record, pageCount, err := parseGUSCpiPage(body, year, month)
		if err != nil {
			return nil, &FetchError{Source: "GUS DBW", URL: u, Err: err}
		}
		if record != nil {
			return record, nil
		}
		if page >= pageCount {
			return nil, nil
		}
	}
}

// UpsertCpiRecords writes GUS records, preserving manual overrides (rows
// whose notes are non-empty and do not start with GUS).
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
		if best == nil || ym.less(*best) {
			cp := ym
			best = &cp
		}
	}
	if best == nil {
		return YearMonth{}, false
	}
	return *best, true
}

// ResolveDefaultCPIStartMonth is the earliest transaction/bond month or 2020-01.
func ResolveDefaultCPIStartMonth(ctx context.Context, q *sqlcdb.Queries) (YearMonth, error) {
	var dates []string
	if txDate, err := q.GetMinTransactionTradeDate(ctx); err == nil {
		dates = append(dates, txDate)
	} else if !errors.Is(err, sql.ErrNoRows) && !isNoSuchTable(err) {
		return YearMonth{}, err
	}
	if bondDate, err := q.GetMinBondPurchaseDate(ctx); err == nil {
		dates = append(dates, bondDate)
	} else if !errors.Is(err, sql.ErrNoRows) && !isNoSuchTable(err) {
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
		if isNoSuchTable(err) {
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
		if latest.less(ym) {
			latest = ym
		}
	}
	lookback := lookbackMonths
	if lookback < 0 {
		lookback = 0
	}
	lookbackStart := ShiftYearMonth(latest, -lookback)
	if lookbackStart.less(historyStart) {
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
	sort.Slice(out, func(i, j int) bool { return out[i].less(out[j]) })
	return out, nil
}

// CPISyncOptions controls SyncGUSCPI.
type CPISyncOptions struct {
	StartDate      string // YYYY-MM-DD, "" = unset
	EndDate        string // YYYY-MM-DD, "" = unset
	StartMonth     string // YYYY-MM, "" = unset (wins over StartDate)
	EndMonth       string // YYYY-MM, "" = unset (wins over EndDate)
	LookbackMonths *int   // nil = default 2
	Fetcher        Fetcher
	BaseURL        string
	OnProgress     func(yearMonth string, totalRows int64)
	// MinRequestInterval: nil = default (250ms when injecting no fetcher,
	// 0 when a custom fetcher is supplied), matching Python.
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

// SyncGUSCPI incrementally syncs GUS DBW CPI into cpi_monthly.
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
	if !historyStart.less(effectiveEnd) && historyStart != effectiveEnd {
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
