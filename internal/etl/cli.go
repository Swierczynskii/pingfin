package etl

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"pingfin/internal/config"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

// Command -> job_type mapping (cli.py).
var commandToJobType = map[string]string{
	"sync":   JobAll,
	"fx":     JobNBP,
	"cpi":    JobCPI,
	"prices": JobPrices,
	"quotes": JobStooq,
}

var jobTypeSources = map[string][]string{
	JobAll:    {"NBP", "CPI", "PRICES", "FUNDAMENTALS"},
	JobNBP:    {"NBP"},
	JobCPI:    {"CPI"},
	JobPrices: {"PRICES", "FUNDAMENTALS"},
	JobStooq:  {"STOOQ_QUOTES"},
}

var triggerSourceMap = map[string]string{
	"cli":       TriggerCLI,
	"ui":        TriggerUI,
	"scheduled": TriggerScheduled,
}

// PricesSyncFunc is the hook for the PRICES source (market_sync).
type PricesSyncFunc func(ctx context.Context, dbh *sql.DB, q *sqlcdb.Queries, active *ActiveRun, baseRows int64) (summary map[string]any, rowsWritten int64, err error)

type FundamentalsSyncFunc func(ctx context.Context, q *sqlcdb.Queries, opts FundamentalsSyncOptions) (FundamentalsSyncSummary, error)

// CLIOptions carries injectable dependencies for RunCLI (tests).
type CLIOptions struct {
	Stdout               io.Writer
	Stderr               io.Writer
	NBPFetcher           Fetcher
	NBPBaseURL           string
	CPIFetcher           Fetcher
	GUSBaseURL           string
	StooqFetcher         TextFetcher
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

func summaryToMap(v any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		return map[string]any{"status": "succeeded"}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{"status": "succeeded"}
	}
	return m
}

func (o *CLIOptions) resolve() {
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.PricesSync == nil {
		stooqFetcher := o.StooqFetcher
		yfFetcher := o.YFinanceFetcher
		yfCmd := o.YfinanceCmd
		nowFn := o.Now
		o.PricesSync = func(ctx context.Context, dbh *sql.DB, q *sqlcdb.Queries, active *ActiveRun, baseRows int64) (map[string]any, int64, error) {
			cmd := yfCmd
			if strings.TrimSpace(cmd) == "" {
				cmd = YFinanceCmdFromEnv()
			}
			opts := MarketSyncOptions{
				ActiveRun:          active,
				BaseRowsWritten:    baseRows,
				StooqFetcher:       stooqFetcher,
				YFinanceFetcher:    yfFetcher,
				YfinanceCmd:        cmd,
				MinRequestInterval: DefaultMarketRequestInterval,
				Max429Retries:      DefaultMarket429Retries,
				Backoff429:         DefaultMarket429Backoff,
			}
			// Injected fetchers (tests) keep runs fast: no polite spacing.
			if yfFetcher != nil || stooqFetcher != nil {
				opts.MinRequestInterval = 0
			}
			if nowFn != nil {
				opts.Now = nowFn
			}
			summary, err := SyncMarketData(ctx, dbh, q, opts)
			if err != nil {
				return nil, 0, err
			}
			return summaryToMap(summary), summary.RowsWritten, nil
		}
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
			if opts.Fetcher == nil && strings.TrimSpace(opts.YfinanceCmd) == "" && YFinanceCmdFromEnv() == "" {
				return FundamentalsSyncSummary{}, nil
			}
			return SyncFundamentals(ctx, q, opts)
		}
	}
}

func writeWarnLine(w io.Writer, msg string, args ...any) {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, msg)
	for i := 0; i+1 < len(args); i += 2 {
		parts = append(parts, fmt.Sprintf("%v=%v", args[i], args[i+1]))
	}
	if len(args)%2 == 1 {
		parts = append(parts, fmt.Sprintf("%v", args[len(args)-1]))
	}
	_, _ = fmt.Fprintf(w, "warning: %s\n", strings.Join(parts, " "))
}

type currencyList []string

func (c *currencyList) String() string { return strings.Join(*c, ",") }
func (c *currencyList) Set(v string) error {
	code, err := NormalizeCurrency(v)
	if err != nil {
		return err
	}
	*c = append(*c, code)
	return nil
}

type triggerValue struct{ val string }

func (t *triggerValue) String() string { return t.val }
func (t *triggerValue) Set(v string) error {
	normalized := strings.ToLower(strings.TrimSpace(v))
	mapped, ok := triggerSourceMap[normalized]
	if !ok {
		choices := make([]string, 0, len(triggerSourceMap))
		for k := range triggerSourceMap {
			choices = append(choices, k)
		}
		sort.Strings(choices)
		return fmt.Errorf("invalid trigger source '%s' (choose from: %s)", v, strings.Join(choices, ", "))
	}
	t.val = mapped
	return nil
}

type dateValue struct{ val string }

func (d *dateValue) String() string { return d.val }
func (d *dateValue) Set(v string) error {
	trimmed := strings.TrimSpace(v)
	if _, err := parseDate(trimmed); err != nil {
		return fmt.Errorf("invalid ISO date '%s' (expected YYYY-MM-DD)", v)
	}
	d.val = trimmed
	return nil
}

type yearMonthValue struct{ val string }

func (y *yearMonthValue) String() string { return y.val }
func (y *yearMonthValue) Set(v string) error {
	ym, err := ParseYearMonth(v)
	if err != nil {
		return err
	}
	y.val = ym.String()
	return nil
}

type etlArgs struct {
	dbPath             string
	triggerSource      string
	command            string
	currencies         currencyList
	startDate          dateValue
	endDate            dateValue
	startMonth         yearMonthValue
	endMonth           yearMonthValue
	force              bool
	marketHoursOnly    bool
	marketHoursOnlySet bool
}

const etlUsage = `Usage: pingfin etl [--db PATH] [--trigger-source cli|ui|scheduled] <sync|fx|cpi|prices|quotes> [options]

Run market-data ETL jobs (FX rates, GUS CPI, and instrument prices)

Commands:
  sync     Run all market-data ETL sources (FX rates, GUS CPI, instrument prices, and fundamentals)
  fx       Fetch end-of-day NBP exchange rates
  cpi      Fetch monthly Polish YoY CPI readings from GUS DBW
  prices   Fetch end-of-day instrument prices, dividends, and splits (with fundamentals)
  quotes   Fetch intraday quotes for open positions only (STOOQ / yfinance)

Options:
  --db PATH                 Path to the SQLite database file (defaults to PINGFIN_DB_PATH or pingfin.db)
  --trigger-source SOURCE   Trigger origin recorded in etl_runs: cli, ui, or scheduled (default: cli)
  --currency CODE           NBP Table A currency code (repeatable; defaults to DB + USD/EUR/GBP/CHF) [fx, sync]
  --start-date DATE         Optional backfill start date (YYYY-MM-DD) [fx, sync, cpi]
  --end-date DATE           Optional backfill end date (YYYY-MM-DD, defaults to today) [fx, sync, cpi]
  --start-month YYYY-MM     Optional CPI backfill start month (YYYY-MM) [cpi]
  --end-month YYYY-MM       Optional CPI backfill end month (YYYY-MM, defaults to current month) [cpi]
  --force                   Bypass the 24h fundamentals staleness gate [prices, sync]
  --market-hours-only       Skip polling outside exchange hours (default: from settings) [quotes]
`

// parseETLArgs mirrors the Python argparse layout: shared --db /
// --trigger-source options are accepted both before and after the
// subcommand (subcommand values win).
func parseETLArgs(args []string, stderr io.Writer) (etlArgs, int) {
	var out etlArgs
	root := flag.NewFlagSet("etl", flag.ContinueOnError)
	root.SetOutput(stderr)
	root.Usage = func() { _, _ = fmt.Fprint(stderr, etlUsage) }
	rootDB := root.String("db", "", "")
	rootTrigger := &triggerValue{val: TriggerCLI}
	root.Var(rootTrigger, "trigger-source", "")
	if err := root.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return out, 0
		}
		return out, 2
	}
	rest := root.Args()
	if len(rest) == 0 {
		_, _ = fmt.Fprint(stderr, etlUsage)
		return out, 2
	}
	command := rest[0]
	if _, ok := commandToJobType[command]; !ok {
		_, _ = fmt.Fprintf(stderr, "pingfin etl: unknown command %q\n", command)
		_, _ = fmt.Fprint(stderr, etlUsage)
		return out, 2
	}
	out.command = command
	out.dbPath = *rootDB
	out.triggerSource = rootTrigger.val

	sub := flag.NewFlagSet("etl "+command, flag.ContinueOnError)
	sub.SetOutput(stderr)
	sub.Usage = func() { _, _ = fmt.Fprint(stderr, etlUsage) }
	subDB := sub.String("db", "", "")
	subTrigger := &triggerValue{val: ""}
	sub.Var(subTrigger, "trigger-source", "")
	if command == "sync" || command == "fx" {
		sub.Var(&out.currencies, "currency", "")
		sub.Var(&out.startDate, "start-date", "")
		sub.Var(&out.endDate, "end-date", "")
	}
	if command == "cpi" {
		sub.Var(&out.startMonth, "start-month", "")
		sub.Var(&out.endMonth, "end-month", "")
		sub.Var(&out.startDate, "start-date", "")
		sub.Var(&out.endDate, "end-date", "")
	}
	if command == "prices" || command == "sync" {
		sub.BoolVar(&out.force, "force", false, "")
	}
	if command == "quotes" {
		sub.BoolVar(&out.marketHoursOnly, "market-hours-only", true, "")
	}
	if err := sub.Parse(rest[1:]); err != nil {
		if err == flag.ErrHelp {
			return out, 0
		}
		return out, 2
	}
	if len(sub.Args()) > 0 {
		_, _ = fmt.Fprintf(stderr, "pingfin etl %s: unexpected argument %q\n", command, sub.Arg(0))
		return out, 2
	}
	// Subcommand-level flags override root-level ones when explicitly set.
	set := map[string]bool{}
	sub.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["db"] {
		out.dbPath = *subDB
	}
	if set["trigger-source"] {
		out.triggerSource = subTrigger.val
	}
	if command == "quotes" {
		out.marketHoursOnlySet = set["market-hours-only"]
	}
	return out, -1
}

// ensureETLSchema applies the embedded schema when etl_runs is missing or
// lacks the 'CPI' check (Python _ensure_etl_schema).
func ensureETLSchema(ctx context.Context, mgr *db.DBManager) error {
	var ddl sql.NullString
	err := mgr.DB().QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'etl_runs'").Scan(&ddl)
	if err == nil && ddl.Valid && ddl.String != "" && db.EtlRunsHasCPICheck(ddl.String) {
		var liveQuotesCount int
		if qerr := mgr.DB().QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'live_quotes'").Scan(&liveQuotesCount); qerr == nil && liveQuotesCount > 0 {
			return nil
		}
	}
	_, err = db.ApplySchemaWithOptions(ctx, mgr.DB(), db.EmbeddedSchema(), db.ApplySchemaOptions{Backup: false})
	return err
}

// RunCLI executes `pingfin etl ...` and returns the process exit code
// (0 success, 1 lock busy or source errors, 2 usage errors).
func RunCLI(args []string, opts CLIOptions) int {
	opts.resolve()
	parsed, code := parseETLArgs(args, opts.Stderr)
	if code >= 0 {
		return code
	}
	return runETLCommand(parsed, opts)
}

// RunETLArgs is RunCLI without injected fetchers (production entry).
func RunETLArgs(args []string) int {
	return RunCLI(args, CLIOptions{})
}

func runETLCommand(a etlArgs, opts CLIOptions) int {
	ctx := context.Background()
	cfg, cfgErr := config.FromEnv()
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
			_ = active.UpdateProgress(ctx, strPtr("nbp_fx"), &totalRows)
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
					_ = active.UpdateProgress(ctx, strPtr("nbp_fx"), &rows)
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
		case "CPI":
			_ = active.UpdateProgress(ctx, strPtr("gus_cpi"), &totalRows)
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
					_ = active.UpdateProgress(ctx, strPtr("gus_cpi"), &rows)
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
			_ = active.UpdateProgress(ctx, strPtr(source), &totalRows)
			priceSummary, written, perr := opts.PricesSync(ctx, mgr.DB(), q, active, totalRows)
			if perr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "pingfin etl %s: %v\n", a.command, perr)
				return 1
			}
			totalRows += written
			summary[source] = priceSummary
		case "FUNDAMENTALS":
			_ = active.UpdateProgress(ctx, strPtr(source), &totalRows)
			fundSummary, ferr := opts.FundamentalsSync(ctx, q, FundamentalsSyncOptions{
				Force:           a.force,
				Now:             opts.Now,
				ActiveRun:       active,
				BaseRowsWritten: totalRows,
			})
			totalRows += fundSummary.RowsWritten
			_ = active.UpdateProgress(ctx, strPtr(source), &totalRows)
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
	active, err := coordinator.StartQuoteRun(ctx, JobStooq, a.triggerSource)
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
		StooqFetcher:         opts.StooqFetcher,
		YFinanceFetcher:      opts.YFinanceFetcher,
		YFinanceQuoteFetcher: opts.YFinanceQuoteFetcher,
		YfinanceCmd:          opts.YfinanceCmd,
		Now:                  opts.Now,
		MarketHoursOnly:      marketHoursOnly,
		MinRequestInterval:   DefaultLiveQuoteRequestInterval,
		Sleep:                opts.Sleep,
		ActiveRun:            active,
	}
	if opts.StooqFetcher != nil || opts.YFinanceFetcher != nil || opts.YFinanceQuoteFetcher != nil {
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

func strPtr(s string) *string { return &s }

func formatErrMap(errs map[string]string) string {
	keys := make([]string, 0, len(errs))
	for k := range errs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %s", k, errs[k]))
	}
	return strings.Join(parts, "; ")
}
