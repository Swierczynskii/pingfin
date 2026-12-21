package etl

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"time"

	"pingfin/internal/timeutil"
)

func resolveYFinanceCmd(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	return YFinanceCmdFromEnv()
}

func formatFetchedAt(t time.Time) string {
	return t.UTC().Format(timeutil.TimestampUTCLayout)
}

func is429(err error) bool {
	return err != nil && (StatusCodeOfAny(err) == http.StatusTooManyRequests || strings.Contains(err.Error(), "429"))
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	if StatusCodeOfAny(err) == http.StatusTooManyRequests {
		return true
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "429") || strings.Contains(lower, "too many requests") || strings.Contains(lower, "rate limit") {
		return true
	}
	for _, marker := range stooqRateLimitMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func retryWithBackoff[T any](
	ctx context.Context,
	maxRetries int,
	backoff time.Duration,
	sleep func(context.Context, time.Duration) error,
	shouldRetry func(error) bool,
	onErr func(error),
	fn func() (T, error),
) (T, error) {
	if backoff <= 0 {
		backoff = time.Second
	}
	if sleep == nil {
		sleep = timeutil.SleepContext
	}
	var zero T
	var lastErr error
	for attempt := 0; ; attempt++ {
		val, err := fn()
		if err == nil {
			return val, nil
		}
		lastErr = err
		if onErr != nil {
			onErr(err)
		}
		if shouldRetry(err) && attempt < maxRetries {
			if serr := sleep(ctx, backoff<<attempt); serr != nil {
				return zero, serr
			}
			continue
		}
		return zero, lastErr
	}
}

func parseStooqCSVRecords(csvText, parseErrPrefix string) ([][]string, error) {
	stripped := strings.TrimSpace(csvText)
	if stripped == "" {
		return nil, nil
	}
	lowerBody := strings.ToLower(stripped)
	if stooqEmptyMarkers[lowerBody] {
		return nil, nil
	}
	firstLine := stripped
	if idx := strings.Index(firstLine, "\n"); idx >= 0 {
		firstLine = firstLine[:idx]
	}
	if stooqEmptyMarkers[strings.ToLower(strings.TrimSpace(firstLine))] {
		return nil, nil
	}
	for _, marker := range stooqRateLimitMarkers {
		if strings.Contains(lowerBody, marker) {
			msg := strings.TrimSpace(firstLine)
			if len(msg) > 120 {
				msg = msg[:120]
			}
			return nil, &StooqFetchError{Msg: fmt.Sprintf("Stooq rate limit or access error: %s", msg)}
		}
	}
	reader := csv.NewReader(strings.NewReader(stripped))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, &StooqFetchError{Msg: fmt.Sprintf("%s: %v", parseErrPrefix, err)}
	}
	if len(records) == 0 {
		return nil, nil
	}
	return records, nil
}
