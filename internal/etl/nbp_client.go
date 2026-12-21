package etl

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

const (
	DefaultNBPBaseURL   = "https://api.nbp.pl"
	NBPMaxRangeDays     = 93
	DefaultNBPStartDate = "2018-01-01"
)

var DefaultNBPCurrencies = []string{"USD", "EUR", "GBP", "CHF"}

type RateRecord struct {
	RateDate string `json:"rate_date"`
	Currency string `json:"currency"`
	RateE6   int64  `json:"rate_e6"`
	TableNo  string `json:"table_no,omitempty"`
	Source   string `json:"source"`
}

type NbpCurrencyResult struct {
	Currency        string  `json:"currency"`
	StartDate       *string `json:"start_date"`
	EndDate         string  `json:"end_date"`
	ChunksRequested int     `json:"chunks_requested"`
	RowsWritten     int64   `json:"rows_written"`
	Error           *string `json:"error"`
}

type NbpSyncSummary struct {
	RowsWritten int64                        `json:"rows_written"`
	PerCurrency map[string]int64             `json:"per_currency"`
	Errors      map[string]string            `json:"errors"`
	Details     map[string]NbpCurrencyResult `json:"details"`
	Status      string                       `json:"status"`
}

func NormalizeCurrency(currency string) (string, error) {
	code, err := money.NormalizeCurrency(currency)
	if err != nil {
		return "", fmt.Errorf("Invalid ISO-4217 currency code: %q", currency) //nolint:staticcheck
	}
	return code, nil
}

func parseDate(s string) (time.Time, error) {
	return timeutil.ParseISODate(strings.TrimSpace(s))
}

func formatDate(t time.Time) string {
	return timeutil.FormatISODate(t)
}

func TodayDate() time.Time {
	now := time.Now()
	return timeutil.Date(now.Year(), now.Month(), now.Day())
}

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

func ScaleFXRate(mid decimal.Decimal) (int64, error) {
	if mid.Sign() <= 0 {
		return 0, fmt.Errorf("FX rate must be finite and > 0 (got %s)", mid.String())
	}
	scaled := money.DecimalToScaledInt(mid, money.ScaleE6)
	if scaled <= 0 {
		return 0, fmt.Errorf("Scaled FX rate must be > 0 (got %s)", mid.String()) //nolint:staticcheck
	}
	return scaled, nil
}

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

func decimalFromJSON(v any) (decimal.Decimal, error) {
	d, ok := money.ParseDecimalAny(v)
	if !ok {
		return decimal.Zero, fmt.Errorf("cannot convert %T to decimal", v)
	}
	return d, nil
}

func isNotFoundFetch(err error) bool {
	return StatusCodeOf(err) == 404
}

func ParseNBPTableAResponse(payload []byte, expectedCurrency string) ([]RateRecord, error) {
	code, err := NormalizeCurrency(expectedCurrency)
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(payload))) == 0 {
		return nil, fmt.Errorf("Empty JSON response from NBP for %s", code) //nolint:staticcheck
	}
	parsed, err := decodeJSON(payload)
	if err != nil {
		return nil, fmt.Errorf("Invalid JSON in NBP response for %s: %w", code, err) //nolint:staticcheck
	}
	if rawCode, ok := parsed["code"]; ok && rawCode != nil {
		if strings.ToUpper(strings.TrimSpace(fmt.Sprint(rawCode))) != code {
			return nil, fmt.Errorf("NBP response currency mismatch: expected %s, got %v", code, rawCode)
		}
	}
	rawRates, ok := parsed["rates"].([]any)
	if !ok {
		return nil, fmt.Errorf("Expected 'rates' list in NBP response for %s", code) //nolint:staticcheck
	}
	records := make([]RateRecord, 0, len(rawRates))
	for _, entry := range rawRates {
		m, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Invalid rate entry in NBP response for %s: %v", code, entry) //nolint:staticcheck
		}
		rawDate, ok1 := m["effectiveDate"]
		midRaw, ok2 := m["mid"]
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: missing effectiveDate/mid", code) //nolint:staticcheck
		}
		d, err := parseDate(fmt.Sprint(rawDate))
		if err != nil {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: %w", code, err) //nolint:staticcheck
		}
		mid, err := decimalFromJSON(midRaw)
		if err != nil {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: %w", code, err) //nolint:staticcheck
		}
		rateE6, err := ScaleFXRate(mid)
		if err != nil {
			return nil, fmt.Errorf("Invalid rate fields in NBP response for %s: %w", code, err) //nolint:staticcheck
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
	days := timeutil.DaysBetween(start, end) + 1
	if days > NBPMaxRangeDays {
		return nil, fmt.Errorf("NBP Table A chunk exceeds %d days: %s..%s", NBPMaxRangeDays, startDate, endDate)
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
