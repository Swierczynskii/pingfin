package etl

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
)

var commandToJobType = map[string]string{
	"sync":   JobAll,
	"fx":     JobNBP,
	"cpi":    JobCPI,
	"prices": JobPrices,
	"quotes": JobQuotes,
}

var jobTypeSources = map[string][]string{
	JobAll:    {"NBP", "CPI", "PRICES", "FUNDAMENTALS"},
	JobNBP:    {"NBP"},
	JobCPI:    {"CPI"},
	JobPrices: {"PRICES", "FUNDAMENTALS"},
	JobQuotes: {"QUOTES"},
}

var triggerSourceMap = map[string]string{
	"cli":       TriggerCLI,
	"ui":        TriggerUI,
	"scheduled": TriggerScheduled,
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
	logLevel           string
	logFormat          string
	logFile            string
	command            string
	currencies         currencyList
	startDate          dateValue
	endDate            dateValue
	startMonth         yearMonthValue
	endMonth           yearMonthValue
	force              bool
	includeHistorical  bool
	marketHoursOnly    bool
	marketHoursOnlySet bool
}

const etlUsage = `Usage: pingfin etl [--db PATH] [--trigger-source cli|ui|scheduled] [--log-level LEVEL] [--log-format FORMAT] [--log-file PATH] <sync|fx|cpi|prices|quotes> [options]

Run market-data ETL jobs (FX rates, GUS CPI, and instrument prices)

Commands:
  sync     Run all market-data ETL sources (FX rates, GUS CPI, instrument prices, and fundamentals)
  fx       Fetch end-of-day NBP exchange rates
  cpi      Fetch monthly Polish YoY CPI readings from GUS DBW
  prices   Fetch end-of-day instrument prices, dividends, and splits (with fundamentals)
  quotes   Fetch intraday quotes for open positions only (yfinance)

Options:
  --db PATH                 Path to the SQLite database file (defaults to PINGFIN_DB_PATH or pingfin.db)
  --trigger-source SOURCE   Trigger origin recorded in etl_runs: cli, ui, or scheduled (default: cli)
  --log-level LEVEL         Log level: debug, info, warn, error (defaults to PINGFIN_LOG_LEVEL or info)
  --log-format FORMAT       Log format: text, json (defaults to PINGFIN_LOG_FORMAT or text)
  --log-file PATH           Optional log file path (defaults to PINGFIN_LOG_FILE or stderr)
  --currency CODE           NBP Table A currency code (repeatable; defaults to DB + USD/EUR/GBP/CHF) [fx, sync]
  --start-date DATE         Optional backfill start date (YYYY-MM-DD) [fx, sync, cpi]
  --end-date DATE           Optional backfill end date (YYYY-MM-DD, defaults to today) [fx, sync, cpi]
  --start-month YYYY-MM     Optional CPI backfill start month (YYYY-MM) [cpi]
  --end-month YYYY-MM       Optional CPI backfill end month (YYYY-MM, defaults to current month) [cpi]
  --force                   Bypass the 24h fundamentals staleness gate [prices, sync]
  --include-historical      Include closed, archived, and untraded instruments in EOD price sync [prices, sync]
  --market-hours-only       Skip polling outside exchange hours (default: from settings) [quotes]
`

func parseETLArgs(args []string, stderr io.Writer) (etlArgs, int) {
	var out etlArgs
	root := flag.NewFlagSet("etl", flag.ContinueOnError)
	root.SetOutput(stderr)
	root.Usage = func() { _, _ = fmt.Fprint(stderr, etlUsage) }
	rootDB := root.String("db", "", "")
	rootTrigger := &triggerValue{val: TriggerCLI}
	root.Var(rootTrigger, "trigger-source", "")
	rootLogLevel := root.String("log-level", "", "")
	rootLogFormat := root.String("log-format", "", "")
	rootLogFile := root.String("log-file", "", "")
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
	out.logLevel = *rootLogLevel
	out.logFormat = *rootLogFormat
	out.logFile = *rootLogFile

	sub := flag.NewFlagSet("etl "+command, flag.ContinueOnError)
	sub.SetOutput(stderr)
	sub.Usage = func() { _, _ = fmt.Fprint(stderr, etlUsage) }
	subDB := sub.String("db", "", "")
	subTrigger := &triggerValue{val: ""}
	sub.Var(subTrigger, "trigger-source", "")
	subLogLevel := sub.String("log-level", "", "")
	subLogFormat := sub.String("log-format", "", "")
	subLogFile := sub.String("log-file", "", "")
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
		sub.BoolVar(&out.includeHistorical, "include-historical", false, "")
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
	set := map[string]bool{}
	sub.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["db"] {
		out.dbPath = *subDB
	}
	if set["trigger-source"] {
		out.triggerSource = subTrigger.val
	}
	if set["log-level"] {
		out.logLevel = *subLogLevel
	}
	if set["log-format"] {
		out.logFormat = *subLogFormat
	}
	if set["log-file"] {
		out.logFile = *subLogFile
	}
	if command == "quotes" {
		out.marketHoursOnlySet = set["market-hours-only"]
	}
	return out, -1
}
