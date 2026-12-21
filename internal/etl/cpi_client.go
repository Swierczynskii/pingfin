package etl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/timeutil"
)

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

const (
	DefaultGUSMinInterval  = 250 * time.Millisecond
	DefaultGUSMaxRetries   = 2
	DefaultGUSRetryBackoff = time.Second
)

type GusCpiRecord struct {
	YearMonth string `json:"year_month"`
	YoyBps    int64  `json:"yoy_bps"`
	Notes     string `json:"notes"`
}

type GusCpiSyncSummary struct {
	StartMonth               *string           `json:"start_month"`
	EndMonth                 string            `json:"end_month"`
	MonthsRequested          int               `json:"months_requested"`
	RowsWritten              int64             `json:"rows_written"`
	MonthsSkippedUnpublished int               `json:"months_skipped_unpublished"`
	Errors                   map[string]string `json:"errors"`
	Status                   string            `json:"status"`
}

type YearMonth = timeutil.YearMonth

func ParseYearMonth(value string) (YearMonth, error) {
	ym, err := timeutil.ParseYearMonth(value)
	if err != nil {
		msg := err.Error()
		if len(msg) > 0 {
			msg = strings.ToUpper(msg[:1]) + msg[1:]
		}
		return YearMonth{}, fmt.Errorf("%s", msg)
	}
	return ym, nil
}

func FormatYearMonth(year, month int) string {
	return timeutil.FormatYearMonth(year, month)
}

func ShiftYearMonth(ym YearMonth, delta int) YearMonth {
	return timeutil.ShiftYearMonth(ym, delta)
}

func IterYearMonths(start, end YearMonth) []YearMonth {
	return timeutil.IterYearMonths(start, end)
}

func CpiIndexToYoyBps(index decimal.Decimal) (int64, error) {
	if index.Sign() <= 0 {
		return 0, fmt.Errorf("CPI index must be finite and > 0 (got %s)", index.String())
	}
	bps := index.Sub(decimal.NewFromInt(100)).Mul(decimal.NewFromInt(100)).Round(0)
	return bps.IntPart(), nil
}

func ResolveGUSCpiSectionAndGoodsPos(year int) (int, int, error) {
	if year < 1900 {
		return 0, 0, fmt.Errorf("Invalid year for GUS CPI query: %d", year) //nolint:staticcheck
	}
	if year >= GUSCpiCOICOP2018StartYear {
		return GUSCPISectionCOICOP2018, GUSCPIPosGoodsAllCOICOP2018, nil
	}
	return GUSCPISectionCOICOP1999, GUSCPIPosGoodsAllCOICOP1999, nil
}

func BuildGUSCpiURL(baseURL string, year, month, pageNumber int) (string, error) {
	if year < 1900 || month < 1 || month > 12 {
		return "", fmt.Errorf("Invalid year/month for GUS CPI query: (%d, %d)", year, month) //nolint:staticcheck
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
		return nil, 0, fmt.Errorf("Empty JSON response from GUS DBW for %s", ym) //nolint:staticcheck
	}
	parsed, err := decodeJSON(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("Invalid JSON in GUS DBW response for %s: %w", ym, err) //nolint:staticcheck
	}
	rawData, ok := parsed["data"].([]any)
	if !ok {
		return nil, 0, fmt.Errorf("Expected 'data' list in GUS DBW response for %s", ym) //nolint:staticcheck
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
			return nil, 0, fmt.Errorf("Invalid data entry in GUS DBW response for %s: %v", ym, entry) //nolint:staticcheck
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
			return nil, 0, fmt.Errorf("Invalid CPI value in GUS DBW response for %s: %w", ym, err) //nolint:staticcheck
		}
		bps, err := CpiIndexToYoyBps(idx)
		if err != nil {
			return nil, 0, fmt.Errorf("Invalid CPI value in GUS DBW response for %s: %w", ym, err) //nolint:staticcheck
		}
		return &GusCpiRecord{YearMonth: ym, YoyBps: bps, Notes: GUSCpiSourceNote}, pageCount, nil
	}
	return nil, pageCount, nil
}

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
