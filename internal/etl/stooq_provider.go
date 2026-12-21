package etl

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultStooqBaseURL mirrors DEFAULT_STOOQ_BASE_URL (app_settings.py).
const DefaultStooqBaseURL = "https://stooq.com/q/d/l/?s={symbol}&i=d"

// DefaultStooqTimeout is the per-request Stooq timeout (Python default 15s).
const DefaultStooqTimeout = 15 * time.Second

// DefaultStooq429Retries bounds HTTP 429 retries in StooqProvider.
const DefaultStooq429Retries = 2

var stooqMICwhoSuffixes = map[string]string{
	"XWAR": "",
	"XNAS": ".us",
	"XNYS": ".us",
	"ARCX": ".us",
	"BATS": ".us",
	"XLON": ".uk",
	"XETR": ".de",
}

var stooqEmptyMarkers = map[string]bool{"no data": true, "brak danych": true}

var stooqRateLimitMarkers = []string{
	"exceeded the daily hits limit",
	"przekroczono dzienny limit",
	"too many requests",
}

var stooqColumnAliases = map[string][]string{
	"date":   {"date", "data"},
	"open":   {"open", "otwarcie"},
	"high":   {"high", "najwyzszy"},
	"low":    {"low", "najnizszy"},
	"close":  {"close", "zamkniecie"},
	"volume": {"volume", "wolumen"},
}

// StooqFetchError is a Stooq fetch/parse failure (StooqFetchError).
type StooqFetchError struct {
	Msg        string
	StatusCode int // 0 when not an HTTP status failure
}

func (e *StooqFetchError) Error() string { return e.Msg }

// StatusCodeOfAny extracts an HTTP status from known error types.
func StatusCodeOfAny(err error) int {
	var se *StooqFetchError
	if errors.As(err, &se) && se.StatusCode != 0 {
		return se.StatusCode
	}
	var ye *YFinanceFetchError
	if errors.As(err, &ye) && ye.StatusCode != 0 {
		return ye.StatusCode
	}
	return StatusCodeOf(err)
}

// StooqConfig is sourced from SQLite app_settings.
type StooqConfig struct {
	Enabled bool
	BaseURL string
	APIKey  string
	Timeout time.Duration
}

// TextFetcher abstracts Stooq HTTP text fetching for offline tests
// (StooqHttpFetcher protocol in Python).
type TextFetcher interface {
	FetchText(ctx context.Context, url string) (string, error)
}

// TextFetcherFunc adapts a function to TextFetcher.
type TextFetcherFunc func(ctx context.Context, url string) (string, error)

// FetchText implements TextFetcher.
func (f TextFetcherFunc) FetchText(ctx context.Context, url string) (string, error) {
	return f(ctx, url)
}

// HTTPTextFetcher is the production Stooq fetcher (stdlib HTTP).
type HTTPTextFetcher struct {
	Client  *http.Client
	Timeout time.Duration
}

// FetchText GETs url with Stooq headers; non-2xx yields *StooqFetchError.
func (f *HTTPTextFetcher) FetchText(ctx context.Context, rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", &StooqFetchError{Msg: fmt.Sprintf("invalid Stooq URL: %v", err)}
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", &StooqFetchError{Msg: fmt.Sprintf("Unsupported Stooq URL scheme: %q", parsed.Scheme)}
	}
	client := f.Client
	if client == nil {
		timeout := f.Timeout
		if timeout <= 0 {
			timeout = DefaultStooqTimeout
		}
		client = &http.Client{Timeout: timeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", &StooqFetchError{Msg: err.Error()}
	}
	req.Header.Set("User-Agent", "PingFin/0.1 (+https://github.com/pingfin)")
	req.Header.Set("Accept", "text/csv,text/plain;q=0.9,*/*;q=0.1")
	resp, err := client.Do(req)
	if err != nil {
		return "", &StooqFetchError{Msg: fmt.Sprintf("Stooq network error for %s%s: %v", parsed.Host, parsed.Path, err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", &StooqFetchError{Msg: fmt.Sprintf("Stooq network error for %s%s: %v", parsed.Host, parsed.Path, err)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &StooqFetchError{
			Msg:        fmt.Sprintf("Stooq HTTP error %d for %s%s", resp.StatusCode, parsed.Host, parsed.Path),
			StatusCode: resp.StatusCode,
		}
	}
	return string(body), nil
}

func quoteKeep(s string, keep string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '.' || r == '_' || r == '~' || strings.ContainsRune(keep, r) {
			b.WriteRune(r)
		} else {
			fmt.Fprintf(&b, "%%%02X", r)
		}
	}
	return b.String()
}

// ResolveStooqSymbol resolves the Stooq symbol for an instrument.
func ResolveStooqSymbol(instrument MarketInstrument) string {
	if strings.TrimSpace(instrument.StooqSymbol) != "" {
		return strings.ToLower(strings.TrimSpace(instrument.StooqSymbol))
	}
	ticker := strings.ToLower(strings.TrimSpace(instrument.Ticker))
	mic := strings.ToUpper(strings.TrimSpace(instrument.ExchangeMIC))
	suffix := stooqMICwhoSuffixes[mic]
	if suffix != "" && !strings.HasSuffix(ticker, suffix) {
		return ticker + suffix
	}
	return ticker
}

func dateToken(iso string) string {
	if iso == "" {
		return ""
	}
	if t, err := parseDate(iso); err == nil {
		return t.Format("20060102")
	}
	return strings.ReplaceAll(strings.TrimSpace(iso), "-", "")
}

// BuildStooqURL builds the Stooq download URL mirroring build_stooq_url.
func BuildStooqURL(config StooqConfig, symbol, startDate, endDate string) (string, error) {
	template := strings.TrimSpace(config.BaseURL)
	if template == "" {
		template = DefaultStooqBaseURL
	}
	startToken := dateToken(startDate)
	endToken := dateToken(endDate)
	apiKey := strings.TrimSpace(config.APIKey)
	hasStart := strings.Contains(template, "{start_date}")
	hasEnd := strings.Contains(template, "{end_date}")
	hasKey := strings.Contains(template, "{api_key}")

	replaced := strings.ReplaceAll(template, "{symbol}", quoteKeep(symbol, ".-"))
	replaced = strings.ReplaceAll(replaced, "{start_date}", startToken)
	replaced = strings.ReplaceAll(replaced, "{end_date}", endToken)
	replaced = strings.ReplaceAll(replaced, "{api_key}", quoteKeep(apiKey, ""))

	parsed, err := url.Parse(replaced)
	if err != nil {
		return "", &StooqFetchError{Msg: fmt.Sprintf("invalid Stooq base URL: %v", err)}
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", &StooqFetchError{Msg: fmt.Sprintf("Stooq base URL must use http or https (got %q)", parsed.Scheme)}
	}
	// Collect existing query keys (case-insensitive), preserving order.
	var pairs [][2]string
	existing := map[string]bool{}
	if parsed.RawQuery != "" {
		for _, part := range strings.Split(parsed.RawQuery, "&") {
			if part == "" {
				continue
			}
			k, v, _ := strings.Cut(part, "=")
			dk, _ := url.QueryUnescape(k)
			dv, _ := url.QueryUnescape(v)
			pairs = append(pairs, [2]string{dk, dv})
			existing[strings.ToLower(dk)] = true
		}
	}
	if startDate != "" && !hasStart && !existing["d1"] {
		pairs = append(pairs, [2]string{"d1", startToken})
	}
	if endDate != "" && !hasEnd && !existing["d2"] {
		pairs = append(pairs, [2]string{"d2", endToken})
	}
	if apiKey != "" && !hasKey && !existing["apikey"] {
		pairs = append(pairs, [2]string{"apikey", apiKey})
	}
	var qs []string
	for _, p := range pairs {
		qs = append(qs, url.QueryEscape(p[0])+"="+url.QueryEscape(p[1]))
	}
	parsed.RawQuery = strings.Join(qs, "&")
	return parsed.String(), nil
}

func resolveHeaderMap(fieldnames []string) map[string]string {
	normalized := map[string]string{}
	for _, name := range fieldnames {
		trimmed := strings.TrimSpace(strings.TrimPrefix(name, "\ufeff"))
		if trimmed != "" {
			normalized[strings.ToLower(trimmed)] = name
		}
	}
	resolved := map[string]string{}
	for canonical, aliases := range stooqColumnAliases {
		for _, alias := range aliases {
			if orig, ok := normalized[alias]; ok {
				resolved[canonical] = orig
				break
			}
		}
	}
	return resolved
}

func scaleOptionalOHLC(raw string) *int64 {
	dec, ok := ParseDecimalValue(raw)
	if !ok || dec.Sign() < 0 {
		return nil
	}
	scaled, ok := ScaleDecimalToMicros(dec, true)
	if !ok {
		return nil
	}
	return &scaled
}

// ParseStooqCSV parses Stooq CSV text into sorted PriceBars.
func ParseStooqCSV(csvText, currency, startDate, endDate string) ([]PriceBar, error) {
	stripped := strings.TrimSpace(csvText)
	if stripped == "" {
		return []PriceBar{}, nil
	}
	lowerBody := strings.ToLower(stripped)
	if stooqEmptyMarkers[lowerBody] {
		return []PriceBar{}, nil
	}
	for _, marker := range stooqRateLimitMarkers {
		if strings.Contains(lowerBody, marker) {
			first := stripped
			if idx := strings.Index(first, "\n"); idx >= 0 {
				first = first[:idx]
			}
			if len(first) > 120 {
				first = first[:120]
			}
			return nil, &StooqFetchError{Msg: fmt.Sprintf("Stooq rate limit or access error: %s", first)}
		}
	}
	reader := csv.NewReader(strings.NewReader(stripped))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, &StooqFetchError{Msg: fmt.Sprintf("parse Stooq CSV: %v", err)}
	}
	if len(records) == 0 {
		return []PriceBar{}, nil
	}
	fieldnames := records[0]
	headerMap := resolveHeaderMap(fieldnames)
	if _, hasDate := headerMap["date"]; !hasDate || headerMap["close"] == "" {
		if stooqEmptyMarkers[strings.ToLower(strings.TrimSpace(fieldnames[0]))] {
			return []PriceBar{}, nil
		}
		return nil, &StooqFetchError{Msg: fmt.Sprintf("Unexpected Stooq CSV header: %v", fieldnames)}
	}
	idxOf := func(name string) int {
		want, ok := headerMap[name]
		if !ok {
			return -1
		}
		for i, f := range fieldnames {
			if f == want {
				return i
			}
		}
		return -1
	}
	dateIdx := idxOf("date")
	closeIdx := idxOf("close")
	openIdx := idxOf("open")
	highIdx := idxOf("high")
	lowIdx := idxOf("low")
	volIdx := idxOf("volume")
	cell := func(rec []string, i int) string {
		if i < 0 || i >= len(rec) {
			return ""
		}
		return rec[i]
	}
	isoCurrency := strings.ToUpper(strings.TrimSpace(currency))
	barsByDate := map[string]PriceBar{}
	for _, rec := range records[1:] {
		rawDate := strings.TrimSpace(cell(rec, dateIdx))
		if rawDate == "" {
			continue
		}
		if len(rawDate) > 10 {
			rawDate = rawDate[:10]
		}
		parsedDate, err := parseDate(rawDate)
		if err != nil {
			continue
		}
		if startDate != "" {
			if s, err2 := parseDate(startDate); err2 == nil && parsedDate.Before(s) {
				continue
			}
		}
		if endDate != "" {
			if e, err2 := parseDate(endDate); err2 == nil && parsedDate.After(e) {
				continue
			}
		}
		closeDec, ok := ParseDecimalValue(cell(rec, closeIdx))
		if !ok || closeDec.Sign() <= 0 {
			continue
		}
		closeMicros, ok := ScaleDecimalToMicros(closeDec, false)
		if !ok {
			continue
		}
		isoDate := formatDate(parsedDate)
		barsByDate[isoDate] = PriceBar{
			PriceDate:   isoDate,
			OpenMicros:  scaleOptionalOHLC(cell(rec, openIdx)),
			HighMicros:  scaleOptionalOHLC(cell(rec, highIdx)),
			LowMicros:   scaleOptionalOHLC(cell(rec, lowIdx)),
			CloseMicros: closeMicros,
			Volume:      ParseOptionalVolume(cell(rec, volIdx)),
			Currency:    isoCurrency,
			Source:      SourceStooq,
		}
	}
	return sortedByKey(barsByDate), nil
}

// StooqProvider fetches normalized EOD prices from Stooq CSV downloads.
type StooqProvider struct {
	Config     StooqConfig
	Fetcher    TextFetcher
	MaxRetries int           // bounded retries on HTTP 429 (0 = default via NewStooqProvider)
	Backoff    time.Duration // base backoff between 429 retries
	Sleep      func(ctx context.Context, d time.Duration) error
	retriesSet bool
}

// NewStooqProvider builds a StooqProvider with bounded 429 retries.
func NewStooqProvider(config StooqConfig, fetcher TextFetcher) *StooqProvider {
	if config.BaseURL == "" {
		config.BaseURL = DefaultStooqBaseURL
	}
	if fetcher == nil {
		fetcher = &HTTPTextFetcher{Timeout: config.Timeout}
	}
	return &StooqProvider{
		Config:     config,
		Fetcher:    fetcher,
		MaxRetries: DefaultStooq429Retries,
		Backoff:    time.Second,
		Sleep:      sleepContext,
		retriesSet: true,
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p *StooqProvider) fetchTextWithRetries(ctx context.Context, urlStr string) (string, error) {
	fetcher := p.Fetcher
	if fetcher == nil {
		fetcher = &HTTPTextFetcher{Timeout: p.Config.Timeout}
	}
	maxRetries := p.MaxRetries
	if !p.retriesSet && maxRetries == 0 {
		maxRetries = DefaultStooq429Retries
	}
	backoff := p.Backoff
	if backoff <= 0 {
		backoff = time.Second
	}
	sleep := p.Sleep
	if sleep == nil {
		sleep = sleepContext
	}
	var csvText string
	var err error
	for attempt := 0; ; attempt++ {
		csvText, err = fetcher.FetchText(ctx, urlStr)
		if err == nil {
			return csvText, nil
		}
		if StatusCodeOfAny(err) == http.StatusTooManyRequests && attempt < maxRetries {
			if serr := sleep(ctx, backoff<<attempt); serr != nil {
				return "", serr
			}
			continue
		}
		return "", err
	}
}

// Fetch implements MarketProvider.
func (p *StooqProvider) Fetch(ctx context.Context, instrument MarketInstrument, startDate, endDate string) (ProviderFetchResult, error) {
	if !p.Config.Enabled {
		return ProviderFetchResult{}, &StooqFetchError{Msg: "Stooq provider is disabled in app_settings"}
	}
	symbol := ResolveStooqSymbol(instrument)
	urlStr, err := BuildStooqURL(p.Config, symbol, startDate, endDate)
	if err != nil {
		return ProviderFetchResult{}, err
	}
	csvText, err := p.fetchTextWithRetries(ctx, urlStr)
	if err != nil {
		return ProviderFetchResult{}, err
	}
	prices, err := ParseStooqCSV(csvText, instrument.Currency, startDate, endDate)
	if err != nil {
		return ProviderFetchResult{}, err
	}
	return ProviderFetchResult{Prices: prices}, nil
}
