package etl

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

// NBP Table A constants (nbp.py).
const (
	DefaultNBPBaseURL   = "https://api.nbp.pl"
	NBPMaxRangeDays     = 93
	DefaultNBPStartDate = "2018-01-01"
)

// DefaultNBPCurrencies are always synced when no explicit list is given.
var DefaultNBPCurrencies = []string{"USD", "EUR", "GBP", "CHF"}

// RateRecord is a normalized NBP Table A row matching fx_rates.
type RateRecord struct {
	RateDate string `json:"rate_date"`
	Currency string `json:"currency"`
	RateE6   int64  `json:"rate_e6"`
	TableNo  string `json:"table_no,omitempty"`
	Source   string `json:"source"`
}

// NbpCurrencyResult is the per-currency outcome (NbpCurrencyResult).
type NbpCurrencyResult struct {
	Currency        string  `json:"currency"`
	StartDate       *string `json:"start_date"`
	EndDate         string  `json:"end_date"`
	ChunksRequested int     `json:"chunks_requested"`
	RowsWritten     int64   `json:"rows_written"`
	Error           *string `json:"error"`
}

// NbpSyncSummary aggregates an NBP sync (NbpSyncSummary).
type NbpSyncSummary struct {
	RowsWritten int64                        `json:"rows_written"`
	PerCurrency map[string]int64             `json:"per_currency"`
	Errors      map[string]string            `json:"errors"`
	Details     map[string]NbpCurrencyResult `json:"details"`
	Status      string                       `json:"status"`
}

// NormalizeCurrency validates/uppercases an ISO-4217 code.
func NormalizeCurrency(currency string) (string, error) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	if len(code) != 3 {
		return "", fmt.Errorf("Invalid ISO-4217 currency code: %q", currency) //nolint:staticcheck // verbatim Python message parity
	}
	for _, r := range code {
		if r < 'A' || r > 'Z' {
			return "", fmt.Errorf("Invalid ISO-4217 currency code: %q", currency) //nolint:staticcheck // verbatim Python message parity
		}
	}
	return code, nil
}

func parseDate(s string) (time.Time, error) {
	return time.Parse("2006-01-02", strings.TrimSpace(s))
}

func formatDate(t time.Time) string { return t.Format("2006-01-02") }

// TodayDate returns today's local calendar date at UTC midnight (Python
// date.today()).
func TodayDate() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// ChunkDateRange splits an inclusive range into <=maxDays chunks.
// Dates are YYYY-MM-DD strings.
func ChunkDateRange(startDate, endDate string, maxDays int) ([][2]string, error) {
	if maxDays < 1 {
		return nil, fmt.Errorf("max_days must be >= 1 (got %d)", maxDays)
	}
	start, err := parseDate(startDate)
	if err != nil {
		return nil, fmt.Errorf("invalid start date %q: %w", startDate, err)
	}
	end, err := parseDate(endDate)
	if err != nil {
		return nil, fmt.Errorf("invalid end date %q: %w", endDate, err)
	}
	if start.After(end) {
		return nil, nil
	}
	var chunks [][2]string
	cursor := start
	span := time.Duration(maxDays-1) * 24 * time.Hour
	for !cursor.After(end) {
		chunkEnd := cursor.Add(span)
		if chunkEnd.After(end) {
			chunkEnd = end
		}
		chunks = append(chunks, [2]string{formatDate(cursor), formatDate(chunkEnd)})
		cursor = chunkEnd.AddDate(0, 0, 1)
	}
	return chunks, nil
}

// ScaleFXRate scales an NBP mid rate to rate_e6 (ROUND_HALF_UP).
func ScaleFXRate(mid decimal.Decimal) (int64, error) {
	if mid.Sign() <= 0 {
		return 0, fmt.Errorf("FX rate must be finite and > 0 (got %s)", mid.String()) //nolint:staticcheck // verbatim Python message parity
	}
	scaled := money.DecimalToScaledInt(mid, money.ScaleE6)
	if scaled <= 0 {
		return 0, fmt.Errorf("Scaled FX rate must be > 0 (got %s)", mid.String()) //nolint:staticcheck // verbatim Python message parity
	}
	return scaled, nil
}

// BuildNBPTableAURL builds the range URL for a chunk.
func BuildNBPTableAURL(baseURL, currency, startDate, endDate string) (string, error) {
	code, err := NormalizeCurrency(currency)
	if err != nil {
		return "", err
	}
	start, err := parseDate(startDate)
	if err != nil {
		return "", err
	}
	end, err := parseDate(endDate)
	if err != nil {
		return "", err
	}
	if start.After(end) {
		return "", fmt.Errorf("start_date (%s) must be <= end_date (%s)", startDate, endDate)
	}
	if baseURL == "" {
		baseURL = DefaultNBPBaseURL
	}
	return fmt.Sprintf("%s/api/exchangerates/rates/a/%s/%s/%s/?format=json",
		strings.TrimRight(baseURL, "/"), code, formatDate(start), formatDate(end)), nil
}

func decodeJSON(payload []byte) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(string(payload)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON object")
	}
	return m, nil
}

// decimalFromJSON converts a JSON number/string/int to decimal, rejecting
// bools (Python Decimal(str(v)) semantics with UseNumber for exactness).
func decimalFromJSON(v any) (decimal.Decimal, error) {
	switch t := v.(type) {
	case json.Number:
		return decimal.NewFromString(t.String())
	case string:
		return decimal.NewFromString(t)
	case float64:
		return decimal.NewFromFloat(t), nil
	case int64:
		return decimal.NewFromInt(t), nil
	case float32:
		return decimal.NewFromFloat(float64(t)), nil
	default:
		return decimal.Zero, fmt.Errorf("cannot convert %T to decimal", v)
	}
}

func isNotFoundFetch(err error) bool {
	return StatusCodeOf(err) == 404
}

// ParseNBPTableAResponse parses an NBP Table A payload.
func ParseNBPTableAResponse(payload []byte, expectedCurrency string) ([]RateRecord, error) {
	code, err := NormalizeCurrency(expectedCurrency)
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(payload))) == 0 {
		return nil, fmt.Errorf("Empty JSON response from NBP for %s", code) //nolint:staticcheck // verbatim Python message parity
	}
	parsed, err := decodeJSON(payload)
	if err != nil {
		return nil, fmt.Errorf("Invalid JSON in NBP response for %s: %w", code, err) //nolint:staticcheck // verbatim Python message parity
	}
	if rawCode, ok := parsed["code"]; ok && rawCode != nil {
		if strings.ToUpper(strings.TrimSpace(fmt.Sprint(rawCode))) != code {
			return nil, fmt.Errorf("NBP response currency mismatch: expected %s, got %v", code, rawCode) //nolint:staticcheck // verbatim Python message parity
		}
	}
	rawRates, ok := parsed["rates"].([]any)
	if !ok {
		return nil, fmt.Errorf("Expected 'rates' list in NBP response for %s", code) //nolint:staticcheck // verbatim Python message parity
	}
	records := make([]RateRecord, 0, len(rawRates))
	for _, entry := range rawRates {
		m, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Invalid rate entry in NBP response for %s: %v", code, entry) //nolint:staticcheck // verbatim Python message parity
		}
		rawDate, ok1 := m["effectiveDate"]
		midRaw, ok2 := m["mid"]
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: missing effectiveDate/mid", code) //nolint:staticcheck // verbatim Python message parity
		}
		d, err := parseDate(fmt.Sprint(rawDate))
		if err != nil {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: %w", code, err) //nolint:staticcheck // verbatim Python message parity
		}
		mid, err := decimalFromJSON(midRaw)
		if err != nil {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: %w", code, err) //nolint:staticcheck // verbatim Python message parity
		}
		rateE6, err := ScaleFXRate(mid)
		if err != nil {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: %w", code, err) //nolint:staticcheck // verbatim Python message parity
		}
		tableNo := ""
		if v, ok := m["no"]; ok && v != nil {
			tableNo = strings.TrimSpace(fmt.Sprint(v))
		}
		records = append(records, RateRecord{
			RateDate: formatDate(d), Currency: code, RateE6: rateE6,
			TableNo: tableNo, Source: "NBP",
		})
	}
	return records, nil
}

// FetchNBPTableAChunk fetches one <=93-day chunk; 404 means no rates.
func FetchNBPTableAChunk(ctx context.Context, fetcher Fetcher, baseURL, currency, startDate, endDate string) ([]RateRecord, error) {
	code, err := NormalizeCurrency(currency)
	if err != nil {
		return nil, err
	}
	start, err := parseDate(startDate)
	if err != nil {
		return nil, err
	}
	end, err := parseDate(endDate)
	if err != nil {
		return nil, err
	}
	days := int(end.Sub(start).Hours()/24) + 1
	if days > NBPMaxRangeDays {
		return nil, fmt.Errorf("NBP Table A chunk exceeds %d days: %s..%s", NBPMaxRangeDays, startDate, endDate) //nolint:staticcheck // verbatim Python message parity
	}
	url, err := BuildNBPTableAURL(baseURL, code, startDate, endDate)
	if err != nil {
		return nil, err
	}
	if fetcher == nil {
		fetcher = NewNBPHTTPFetcher()
	}
	body, err := fetcher.Fetch(ctx, url)
	if err != nil {
		if isNotFoundFetch(err) {
			return nil, nil
		}
		return nil, err
	}
	if body == nil {
		return nil, nil
	}
	return ParseNBPTableAResponse(body, code)
}

// UpsertFXRates idempotently writes records into fx_rates.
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

// ResolveDefaultStartDate is the earliest transaction date or 2018-01-01.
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

// DiscoverNBPCurrencies collects defaults plus DB-referenced non-PLN codes
// (defaults first, discovered sorted), mirroring discover_nbp_currencies.
func DiscoverNBPCurrencies(ctx context.Context, q *sqlcdb.Queries) ([]string, error) {
	return DiscoverNBPCurrenciesWithDefaults(ctx, q, DefaultNBPCurrencies)
}

// DiscoverNBPCurrenciesWithDefaults is DiscoverNBPCurrencies with custom defaults.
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
	lists := []struct {
		fn func() ([]string, error)
	}{
		{func() ([]string, error) { return q.ListAccountCurrencies(ctx) }},
		{func() ([]string, error) { return q.ListInstrumentCurrencies(ctx) }},
		{func() ([]string, error) { return q.ListTransactionCurrencies(ctx) }},
		{func() ([]string, error) { return q.ListCashBalanceCurrencies(ctx) }},
		{func() ([]string, error) { return q.ListManualPriceCurrencies(ctx) }},
	}
	for _, l := range lists {
		codes, err := l.fn()
		if err != nil {
			if isNoSuchTable(err) {
				continue
			}
			return nil, err
		}
		if err := collect(codes); err != nil {
			return nil, err
		}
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

// NBPSyncOptions controls SyncNBPFXRates.
type NBPSyncOptions struct {
	StartDate  string // "" = incremental/default
	EndDate    string // "" = today
	Fetcher    Fetcher
	BaseURL    string
	OnProgress func(currency string, totalRows int64)
	Now        time.Time // zero = time.Now (only the date part is used)
}

// SyncNBPFXRates incrementally backfills NBP Table A rates per currency.
func SyncNBPFXRates(ctx context.Context, q *sqlcdb.Queries, currencies []string, opts NBPSyncOptions) (NbpSyncSummary, error) {
	effectiveEnd := opts.EndDate
	if effectiveEnd == "" {
		if !opts.Now.IsZero() {
			n := opts.Now
			effectiveEnd = formatDate(time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC))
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
			// Python only captures NbpFetchError per-currency; Go fetch
			// failures arrive as *FetchError. Other errors (DB) abort.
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
