package etl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Fetcher abstracts the HTTP layer so tests run offline against injected
// fakes / httptest.Server. Returning (nil, nil) signals HTTP 404 (no data
// published for the range), mirroring the Python HttpFetcher protocol.
type Fetcher interface {
	Fetch(ctx context.Context, url string) ([]byte, error)
}

// FetcherFunc adapts a plain function to Fetcher.
type FetcherFunc func(ctx context.Context, url string) ([]byte, error)

// Fetch implements Fetcher.
func (f FetcherFunc) Fetch(ctx context.Context, url string) ([]byte, error) {
	return f(ctx, url)
}

// FetchError is a source HTTP/network failure carrying the status code when
// known (Python NbpFetchError / GusCpiFetchError).
type FetchError struct {
	Source     string // "NBP" or "GUS DBW"
	URL        string
	StatusCode int // 0 when not an HTTP status failure
	Err        error
}

func (e *FetchError) Error() string { return e.Err.Error() }
func (e *FetchError) Unwrap() error { return e.Err }

// StatusCodeOf returns the HTTP status carried by err, or 0.
func StatusCodeOf(err error) int {
	var fe *FetchError
	if errors.As(err, &fe) {
		return fe.StatusCode
	}
	return 0
}

// HTTPFetcher is the production Fetcher: bounded timeout, Python-identical
// headers, 404 -> (nil, nil), and optional retries on transient failures
// (GUS DBW: 429/5xx + network errors; NBP: no retries).
type HTTPFetcher struct {
	Source     string
	Client     *http.Client
	MaxRetries int
	Backoff    time.Duration
	Sleep      func(time.Duration)
}

const (
	defaultHTTPTimeout  = 15 * time.Second
	defaultRetryBackoff = time.Second
)

// NewNBPHTTPFetcher returns the NBP fetcher (no retries, like Python).
func NewNBPHTTPFetcher() *HTTPFetcher {
	return &HTTPFetcher{Source: "NBP", Client: &http.Client{Timeout: defaultHTTPTimeout}}
}

// NewGUSHTTPFetcher returns the GUS DBW fetcher (2 retries, like Python).
func NewGUSHTTPFetcher() *HTTPFetcher {
	return &HTTPFetcher{
		Source:     "GUS DBW",
		Client:     &http.Client{Timeout: defaultHTTPTimeout},
		MaxRetries: DefaultGUSMaxRetries,
		Backoff:    DefaultGUSRetryBackoff,
		Sleep:      time.Sleep,
	}
}

func (f *HTTPFetcher) sleep(d time.Duration) {
	if f.Sleep != nil {
		f.Sleep(d)
		return
	}
	time.Sleep(d)
}

func isRetryableStatus(code int) bool {
	switch code {
	case 429, 500, 502, 503, 504:
		return true
	}
	return false
}

func retryDelay(attempt int, base time.Duration, retryAfter string) time.Duration {
	if retryAfter != "" {
		if secs, err := strconv.ParseFloat(strings.TrimSpace(retryAfter), 64); err == nil && secs > 0 {
			d := time.Duration(secs * float64(time.Second))
			if d > 60*time.Second {
				return 60 * time.Second
			}
			return d
		}
	}
	return base << attempt // base * 2^attempt
}

// Fetch GETs url. HTTP 404 yields (nil, nil).
func (f *HTTPFetcher) Fetch(ctx context.Context, url string) ([]byte, error) {
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	backoff := f.Backoff
	if backoff == 0 {
		backoff = defaultRetryBackoff
	}
	source := f.Source
	if source == "" {
		source = "HTTP"
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, &FetchError{Source: source, URL: url, Err: err}
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "PingFin/0.1")
		resp, err := client.Do(req)
		if err != nil {
			if attempt < f.MaxRetries {
				f.sleep(retryDelay(attempt, backoff, ""))
				continue
			}
			return nil, &FetchError{
				Source: source, URL: url,
				Err: fmt.Errorf("%s network error for %s: %w", source, url, err),
			}
		}
		body, readErr := io.ReadAll(resp.Body)
		retryAfter := resp.Header.Get("Retry-After")
		status := resp.Status
		_ = resp.Body.Close()
		if readErr != nil {
			if attempt < f.MaxRetries {
				f.sleep(retryDelay(attempt, backoff, ""))
				continue
			}
			return nil, &FetchError{
				Source: source, URL: url,
				Err: fmt.Errorf("%s network error for %s: %w", source, url, readErr),
			}
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return body, nil
		}
		if isRetryableStatus(resp.StatusCode) && attempt < f.MaxRetries {
			f.sleep(retryDelay(attempt, backoff, retryAfter))
			continue
		}
		return nil, &FetchError{
			Source: source, URL: url, StatusCode: resp.StatusCode,
			Err: fmt.Errorf("%s HTTP error %d for %s: %s", source, resp.StatusCode, url, status),
		}
	}
}
