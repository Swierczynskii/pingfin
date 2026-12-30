package etl

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"pingfin/internal/config"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/logging"
	"pingfin/internal/sqlutil"
)

type PricesSyncFunc func(ctx context.Context, dbh *sql.DB, q *sqlcdb.Queries, active *ActiveRun, baseRows int64) (summary map[string]any, rowsWritten int64, err error)

type FundamentalsSyncFunc func(ctx context.Context, q *sqlcdb.Queries, opts FundamentalsSyncOptions) (FundamentalsSyncSummary, error)

type CLIOptions struct {
	Stdout               io.Writer
	Stderr               io.Writer
	NBPFetcher           Fetcher
	NBPBaseURL           string
	CPIFetcher           Fetcher
	GUSBaseURL           string
	YFinanceFetcher      YFinanceFetcher
	YFinanceQuoteFetcher YFinanceQuoteFetcher
	FundamentalsFetcher  FundamentalsFetcher
	YfinanceCmd          string
	PricesSync           PricesSyncFunc
	FundamentalsSync     FundamentalsSyncFunc
	Now                  func() time.Time
	Sleep                func(ctx context.Context, d time.Duration) error
	LiveQuotesSync       func(ctx context.Context, mgr *db.DBManager, opts LiveQuotesSyncOptions) (LiveQuotesSyncSummary, error)
}

func (o *CLIOptions) resolve() {
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.FundamentalsSync == nil {
		yfCmd := o.YfinanceCmd
		yfFetcher := o.FundamentalsFetcher
		nowFn := o.Now
		stderr := o.Stderr
		o.FundamentalsSync = func(ctx context.Context, q *sqlcdb.Queries, opts FundamentalsSyncOptions) (FundamentalsSyncSummary, error) {
			if opts.Fetcher == nil {
				opts.Fetcher = yfFetcher
			}
			if strings.TrimSpace(opts.YfinanceCmd) == "" {
				opts.YfinanceCmd = yfCmd
			}
			if opts.Now == nil {
				opts.Now = nowFn
			}
			if opts.Log == nil && stderr != nil {
				opts.Log = func(msg string, args ...any) {
					writeWarnLine(stderr, msg, args...)
				}
			}
			if opts.Fetcher == nil && resolveYFinanceCmd(opts.YfinanceCmd) == "" {
				return FundamentalsSyncSummary{}, nil
			}
			return SyncFundamentals(ctx, q, opts)
		}
	}
}

func ensureETLSchema(ctx context.Context, mgr *db.DBManager) error {
	var ddl sql.NullString
	err := mgr.DB().QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'etl_runs'").Scan(&ddl)
	if err == nil && ddl.Valid && ddl.String != "" && db.EtlRunsHasCPICheck(ddl.String) {
		var schemaObjects int
		if qerr := mgr.DB().QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE (type = 'table' AND name IN ('live_quotes', 'benchmark_prices')) OR (type = 'index' AND name = 'idx_benchmark_prices_date')").Scan(&schemaObjects); qerr == nil && schemaObjects == 3 {
			var version int
			if verr := mgr.DB().QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); verr == nil && version == db.SchemaUserVersion {
				return nil
			}
		}
	}
	_, err = db.ApplySchemaWithOptions(ctx, mgr.DB(), db.EmbeddedSchema(), db.ApplySchemaOptions{Backup: false, Force: true})
	return err
}

func RunCLI(args []string, opts CLIOptions) int {
	opts.resolve()
	parsed, code := parseETLArgs(args, opts.Stderr)
	if code >= 0 {
		return code
	}
	return runETLCommand(parsed, opts)
}

func RunETLArgs(args []string) int {
	return RunCLI(args, CLIOptions{})
}

func runETLCommand(a etlArgs, opts CLIOptions) int {
	ctx := context.Background()
	cfg, cfgErr := config.FromEnv()
	logLevel := a.logLevel
	if logLevel == "" {
		logLevel = strings.TrimSpace(os.Getenv("PINGFIN_LOG_LEVEL"))
	}
	logFormat := a.logFormat
	if logFormat == "" {
		logFormat = strings.TrimSpace(os.Getenv("PINGFIN_LOG_FORMAT"))
	}
	logFile := a.logFile
	if logFile == "" {
		logFile = strings.TrimSpace(os.Getenv("PINGFIN_LOG_FILE"))
	}
	logOpts := logging.Options{
		Level:    logLevel,
		Format:   logFormat,
		FilePath: logFile,
	}
	if logFile == "" && opts.Stderr != nil {
		logOpts.Output = opts.Stderr
	}
	if opts.Stderr == nil || opts.Stderr == os.Stderr || logFile != "" {
		_, closeLog, err := logging.SetupDefault(logOpts)
		if err != nil {
			_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
			return 2
		}
		defer func() { _ = closeLog() }()
	} else {
		_, closeLog, err := logging.New(logOpts)
		if err != nil {
			_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
			return 2
		}
		defer func() { _ = closeLog() }()
	}
	dbPath := a.dbPath
	if dbPath == "" {
		if cfgErr == nil {
			dbPath = cfg.DBPath
		} else {
			dbPath = config.DefaultDBPath
		}
	}
	jobType := commandToJobType[a.command]

	mgr, err := db.Open(dbPath)
	if err != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
		return 1
	}
	defer func() { _ = mgr.Close() }()
	if err := ensureETLSchema(ctx, mgr); err != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
		return 1
	}
	coordinator := NewCoordinator(dbPath, mgr.Queries())
	q := mgr.Queries()
	now := opts.Now()
	if a.command == "quotes" {
		return runQuotesCommand(ctx, a, opts, cfg, cfgErr, dbPath, mgr, q, now)
	}

	active, err := coordinator.StartRun(ctx, jobType, a.triggerSource)
	if err != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
		return 1
	}
	defer active.Release()

	summary := map[string]any{}
	var totalRows int64
	var sourceErrors []string

	for _, source := range jobTypeSources[jobType] {
		switch source {
		case "NBP":
			if _, berr := SeedNBPBaseline(ctx, q); berr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, berr)
				return 1
			}
			_ = active.UpdateProgress(ctx, sqlutil.StrPtr("nbp_fx"), &totalRows)
			base := totalRows
			currencies := a.currencies
			if len(currencies) == 0 {
				discovered, derr := DiscoverNBPCurrencies(ctx, q)
				if derr != nil {
					_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, derr)
					return 1
				}
				currencies = discovered
			}
			nbpSummary, serr := SyncNBPFXRates(ctx, q, currencies, NBPSyncOptions{
				StartDate: a.startDate.val,
				EndDate:   a.endDate.val,
				Fetcher:   opts.NBPFetcher,
				BaseURL:   opts.NBPBaseURL,
				Now:       now,
				OnProgress: func(_ string, written int64) {
					rows := base + written
					_ = active.UpdateProgress(ctx, sqlutil.StrPtr("nbp_fx"), &rows)
				},
			})
			if serr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, serr)
				return 1
			}
			totalRows += nbpSummary.RowsWritten
			summary["nbp_fx"] = nbpSummary
			if len(nbpSummary.Errors) > 0 {
				sourceErrors = append(sourceErrors, fmt.Sprintf("nbp_fx (%s)", formatErrMap(nbpSummary.Errors)))
			}
			refSummary, rerr := SyncNBPReferenceRates(ctx, q, NBPReferenceSyncOptions{
				Fetcher: opts.NBPFetcher,
				BaseURL: opts.NBPBaseURL,
				Now:     now,
			})
			if rerr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, rerr)
				return 1
			}
			if refSummary.RowsWritten > 0 || refSummary.Error != "" {
				totalRows += refSummary.RowsWritten
				summary["nbp_ref"] = refSummary
				_ = active.UpdateProgress(ctx, sqlutil.StrPtr("nbp_ref"), &totalRows)
			}
			if refSummary.Error != "" {
				sourceErrors = append(sourceErrors, fmt.Sprintf("nbp_ref (%s)", refSummary.Error))
			}
		case "CPI":
			if _, berr := SeedCPIBaseline(ctx, q); berr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, berr)
				return 1
			}
			_ = active.UpdateProgress(ctx, sqlutil.StrPtr("gus_cpi"), &totalRows)
			base := totalRows
			cpiSummary, serr := SyncGUSCPI(ctx, q, CPISyncOptions{
				StartDate:  a.startDate.val,
				EndDate:    a.endDate.val,
				StartMonth: a.startMonth.val,
				EndMonth:   a.endMonth.val,
				Fetcher:    opts.CPIFetcher,
				BaseURL:    opts.GUSBaseURL,
				Now:        now,
				OnProgress: func(_ string, written int64) {
					rows := base + written
					_ = active.UpdateProgress(ctx, sqlutil.StrPtr("gus_cpi"), &rows)
				},
			})
			if serr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, serr)
				return 1
			}
			totalRows += cpiSummary.RowsWritten
			summary["gus_cpi"] = cpiSummary
			if len(cpiSummary.Errors) > 0 {
				sourceErrors = append(sourceErrors, fmt.Sprintf("gus_cpi (%s)", formatErrMap(cpiSummary.Errors)))
			}
		case "PRICES":
			_ = active.UpdateProgress(ctx, sqlutil.StrPtr(source), &totalRows)
			var priceSummary map[string]any
			var written int64
			var perr error
			if opts.PricesSync != nil {
				priceSummary, written, perr = opts.PricesSync(ctx, mgr.DB(), q, active, totalRows)
			} else {
				marketOpts := MarketSyncOptions{
					ActiveRun:          active,
					BaseRowsWritten:    totalRows,
					IncludeHistorical:  a.includeHistorical,
					YFinanceFetcher:    opts.YFinanceFetcher,
					YfinanceCmd:        resolveYFinanceCmd(opts.YfinanceCmd),
					NBPFetcher:         opts.NBPFetcher,
					NBPBaseURL:         opts.NBPBaseURL,
					SyncBenchmarkFX:    true,
					MinRequestInterval: DefaultMarketRequestInterval,
					Max429Retries:      DefaultMarket429Retries,
					Backoff429:         DefaultMarket429Backoff,
					Now:                opts.Now,
				}
				if opts.YFinanceFetcher != nil {
					marketOpts.MinRequestInterval = 0
				}
				var mSummary MarketSyncSummary
				mSummary, perr = SyncMarketData(ctx, mgr.DB(), q, marketOpts)
				if perr == nil {
					priceSummary = summaryToMap(mSummary)
					written = mSummary.RowsWritten
				}
			}
			if perr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, perr)
				return 1
			}
			totalRows += written
			summary[source] = priceSummary
		case "FUNDAMENTALS":
			_ = active.UpdateProgress(ctx, sqlutil.StrPtr(source), &totalRows)
			fundSummary, ferr := opts.FundamentalsSync(ctx, q, FundamentalsSyncOptions{
				Force:           a.force,
				Now:             opts.Now,
				ActiveRun:       active,
				BaseRowsWritten: totalRows,
			})
			totalRows += fundSummary.RowsWritten
			_ = active.UpdateProgress(ctx, sqlutil.StrPtr(source), &totalRows)
			if ferr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: warning: fundamentals sync: %v\n", a.command, ferr)
				failedSummary := summaryToMap(fundSummary)
				failedSummary["status"] = "failed"
				failedSummary["error"] = ferr.Error()
				summary[source] = failedSummary
				continue
			}
			summary[source] = fundSummary
		}
	}

	finalStatus := RunSucceeded
	var errorMessage *string
	if len(sourceErrors) > 0 {
		finalStatus = RunFailed
		msg := strings.Join(sourceErrors, "; ")
		errorMessage = &msg
	}
	if err := active.Finish(ctx, finalStatus, FinishOptions{
		RowsWritten:  &totalRows,
		Summary:      summary,
		ErrorMessage: errorMessage,
	}); err != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
		return 1
	}
	runID := active.Run.ID
	if errorMessage != nil {
		_, _ = fmt.Fprintf(opts.Stderr,
			"pingfin etl %s: database=%s run_id=%d status=failed rows_written=%d error=%s\n",
			a.command, dbPath, runID, totalRows, *errorMessage)
		return 1
	}
	_, _ = fmt.Fprintf(opts.Stdout,
		"pingfin etl %s: database=%s run_id=%d status=succeeded rows_written=%d\n",
		a.command, dbPath, runID, totalRows)
	return 0
}

func runQuotesCommand(ctx context.Context, a etlArgs, opts CLIOptions, cfg config.Config, cfgErr error, dbPath string, mgr *db.DBManager, q *sqlcdb.Queries, now time.Time) int {
	if opts.Now == nil {
		opts.Now = func() time.Time { return now }
	}
	settings, err := db.LoadMarketDataSettings(ctx, q)
	if err != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
		return 1
	}
	marketHoursOnly := settings.MarketHoursOnly
	if cfgErr == nil && cfg.MarketHoursOnly != nil {
		marketHoursOnly = *cfg.MarketHoursOnly
	}
	if a.marketHoursOnlySet {
		marketHoursOnly = a.marketHoursOnly
	}
	coordinator := NewCoordinator(dbPath, q)
	active, err := coordinator.StartQuoteRun(ctx, JobQuotes, a.triggerSource)
	if err != nil {
		if IsAlreadyRunning(err) {
			_, _ = fmt.Fprintf(opts.Stdout, "pingfin etl quotes: database=%s status=skipped reason=quote_lock_busy\n", dbPath)
			return 0
		}
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
		return 1
	}
	defer active.Release()

	syncOpts := LiveQuotesSyncOptions{
		YFinanceFetcher:      opts.YFinanceFetcher,
		YFinanceQuoteFetcher: opts.YFinanceQuoteFetcher,
		YfinanceCmd:          opts.YfinanceCmd,
		Now:                  opts.Now,
		MarketHoursOnly:      marketHoursOnly,
		MinRequestInterval:   DefaultLiveQuoteRequestInterval,
		Sleep:                opts.Sleep,
		ActiveRun:            active,
	}
	if opts.YFinanceFetcher != nil || opts.YFinanceQuoteFetcher != nil {
		syncOpts.MinRequestInterval = 0
	}
	syncFn := opts.LiveQuotesSync
	if syncFn == nil {
		syncFn = SyncLiveQuotesLocked
	}
	summary, qerr := syncFn(ctx, mgr, syncOpts)
	if qerr != nil {
		msg := qerr.Error()
		_ = active.Finish(ctx, RunFailed, FinishOptions{
			RowsWritten:  &summary.RowsWritten,
			Summary:      summaryToMap(summary),
			ErrorMessage: &msg,
		})
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, qerr)
		return 1
	}
	rows := summary.RowsWritten
	if err := active.Finish(ctx, RunSucceeded, FinishOptions{
		RowsWritten: &rows,
		Summary:     summaryToMap(summary),
	}); err != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, err)
		return 1
	}
	for ticker, msg := range summary.Errors {
		writeWarnLine(opts.Stderr, "live quote fetch failed", "ticker", ticker, "error", msg)
	}
	_, _ = fmt.Fprintf(opts.Stdout,
		"pingfin etl quotes: database=%s run_id=%d status=succeeded rows_written=%d instruments=%d fetched=%d skipped_market_closed=%d market_closed=%t errors=%d\n",
		dbPath, active.Run.ID, summary.RowsWritten, summary.InstrumentsTotal, summary.InstrumentsFetched,
		summary.SkippedMarketClosed, summary.MarketClosed, len(summary.Errors))
	return 0
}
