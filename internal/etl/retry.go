package etl

import (
	"context"
	"errors"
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

func StatusCodeOfAny(err error) int {
	var ye *YFinanceFetchError
	if errors.As(err, &ye) && ye.StatusCode != 0 {
		return ye.StatusCode
	}
	return StatusCodeOf(err)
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
	return strings.Contains(lower, "429") || strings.Contains(lower, "too many requests") || strings.Contains(lower, "rate limit")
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
