package etl

import (
	"context"
	"log/slog"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/timeutil"
)

type LiveQuotesOverrides struct {
	Enabled         *bool
	IntervalMinutes *int
	MarketHoursOnly *bool
}

type LiveQuotesLoopOptions struct {
	Manager              *db.DBManager
	Overrides            LiveQuotesOverrides
	Now                  func() time.Time
	Sleep                func(ctx context.Context, d time.Duration) error
	Log                  func(msg string, args ...any)
	SyncOptions          LiveQuotesSyncOptions
	DisabledPollInterval time.Duration
}

type LiveQuotesLoop struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func StartLiveQuotesLoop(parent context.Context, opts LiveQuotesLoopOptions) *LiveQuotesLoop {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	loop := &LiveQuotesLoop{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(loop.done)
		runLiveQuotesLoop(ctx, opts)
	}()
	return loop
}

func (l *LiveQuotesLoop) Stop() {
	if l == nil {
		return
	}
	l.cancel()
	<-l.done
}

func (l *LiveQuotesLoop) Done() <-chan struct{} {
	if l == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return l.done
}

func runLiveQuotesLoop(ctx context.Context, opts LiveQuotesLoopOptions) {
	if opts.Manager == nil {
		return
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = timeutil.SleepContext
	}
	logf := opts.Log
	if logf == nil {
		logf = func(msg string, args ...any) {
			slog.Info(msg, args...)
		}
	}
	disabledInterval := opts.DisabledPollInterval
	if disabledInterval <= 0 {
		disabledInterval = 30 * time.Second
	}
	for {
		enabled, interval, marketHoursOnly, err := resolveLiveQuotesLoopSettings(ctx, opts.Manager, opts.Overrides)
		if err != nil {
			logf("live quotes settings load failed", "error", err.Error())
		}
		wait := disabledInterval
		if enabled {
			syncOpts := opts.SyncOptions
			syncOpts.MarketHoursOnly = marketHoursOnly
			syncOpts.Now = opts.Now
			if syncOpts.MinRequestInterval == 0 && syncOpts.StooqFetcher == nil && syncOpts.YFinanceFetcher == nil && syncOpts.YFinanceQuoteFetcher == nil {
				syncOpts.MinRequestInterval = DefaultLiveQuoteRequestInterval
			}
			if syncOpts.Sleep == nil {
				syncOpts.Sleep = sleep
			}
			summary, runErr := SyncLiveQuotes(ctx, opts.Manager, syncOpts)
			if ctx.Err() != nil {
				return
			}
			if runErr != nil {
				logf("live quotes run failed", "error", runErr.Error())
			} else {
				logLiveQuotesSummary(logf, summary)
			}
			wait = interval
		}
		if err := sleep(ctx, wait); err != nil {
			return
		}
	}
}

func resolveLiveQuotesLoopSettings(ctx context.Context, mgr *db.DBManager, overrides LiveQuotesOverrides) (bool, time.Duration, bool, error) {
	settings := db.DefaultMarketDataSettings()
	var loadErr error
	err := mgr.WithReadQueries(func(q *sqlcdb.Queries) error {
		var qerr error
		settings, qerr = db.LoadMarketDataSettings(ctx, q)
		return qerr
	})
	if err != nil {
		loadErr = err
		settings = db.DefaultMarketDataSettings()
	}
	enabled := settings.LiveQuotesEnabled
	if overrides.Enabled != nil {
		enabled = *overrides.Enabled
	}
	intervalMinutes := settings.LiveQuotesIntervalMinutes
	if overrides.IntervalMinutes != nil {
		intervalMinutes = *overrides.IntervalMinutes
	}
	if intervalMinutes < 1 {
		intervalMinutes = DefaultLiveQuotesInterval
	}
	marketHoursOnly := settings.MarketHoursOnly
	if overrides.MarketHoursOnly != nil {
		marketHoursOnly = *overrides.MarketHoursOnly
	}
	return enabled, time.Duration(intervalMinutes) * time.Minute, marketHoursOnly, loadErr
}

func logLiveQuotesSummary(logf func(msg string, args ...any), summary LiveQuotesSyncSummary) {
	logf("live quotes run complete",
		"instruments", summary.InstrumentsTotal,
		"fetched", summary.InstrumentsFetched,
		"rows_written", summary.RowsWritten,
		"stooq", summary.QuotesStooq,
		"yfinance", summary.QuotesYFinance,
		"skipped_market_closed", summary.SkippedMarketClosed,
		"skipped_no_data", summary.SkippedNoData,
		"market_closed", summary.MarketClosed,
		"errors", len(summary.Errors),
		"skipped_locked", summary.SkippedLocked,
	)
}
