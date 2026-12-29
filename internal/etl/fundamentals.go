package etl

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

const (
	fundamentalsRatioScale = int64(10_000)
	fundamentalsFieldCount = 14
)

type RawFundamentals struct {
	Symbol            string `json:"symbol"`
	PeTrailing        any    `json:"pe_trailing"`
	PeForward         any    `json:"pe_forward"`
	PbRatio           any    `json:"pb_ratio"`
	DividendYield     any    `json:"dividend_yield"`
	MarketCap         any    `json:"market_cap"`
	MarketCapCurrency any    `json:"market_cap_currency"`
	Week52Low         any    `json:"week52_low"`
	Week52High        any    `json:"week52_high"`
	Beta              any    `json:"beta"`
	ExpenseRatio      any    `json:"expense_ratio"`
	Sector            any    `json:"sector"`
	Industry          any    `json:"industry"`
	Category          any    `json:"category"`
	NextEarningsDate  any    `json:"next_earnings_date"`
}

type FundamentalsFetcher interface {
	FetchFundamentals(ctx context.Context, symbols []string, force bool) ([]RawFundamentals, error)
}

type FundamentalsFetcherFunc func(ctx context.Context, symbols []string, force bool) ([]RawFundamentals, error)

func (f FundamentalsFetcherFunc) FetchFundamentals(ctx context.Context, symbols []string, force bool) ([]RawFundamentals, error) {
	return f(ctx, symbols, force)
}

func (f *SubprocessYFinanceFetcher) FetchFundamentals(ctx context.Context, symbols []string, force bool) ([]RawFundamentals, error) {
	cleaned := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if trimmed := strings.TrimSpace(symbol); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		if _, err := f.resolveCommandParts(); err != nil {
			return nil, err
		}
		return []RawFundamentals{}, nil
	}
	extraArgs := []string{"--mode", "fundamentals"}
	if force {
		extraArgs = append(extraArgs, "--force")
	}
	extraArgs = append(extraArgs, cleaned...)
	stdout, stderr, err := f.runSubprocess(
		ctx,
		extraArgs,
		"yfinance fundamentals subprocess timed out",
		"yfinance fundamentals request failed",
	)
	if err != nil {
		return nil, err
	}
	logStderrLines(f.Log, stderr)
	dec := json.NewDecoder(bytes.NewReader(stdout))
	dec.UseNumber()
	var raw []RawFundamentals
	if err := dec.Decode(&raw); err != nil {
		return nil, &YFinanceFetchError{
			Msg: fmt.Sprintf("invalid fundamentals JSON from yfinance subprocess: %v", err),
		}
	}
	if raw == nil {
		raw = []RawFundamentals{}
	}
	return raw, nil
}

func logStderrLines(logFn func(msg string, args ...any), raw string) {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if logFn != nil {
			logFn(trimmed)
			continue
		}
		slog.Warn(trimmed)
	}
}

type FundamentalsSyncOptions struct {
	YfinanceCmd     string
	Fetcher         FundamentalsFetcher
	Force           bool
	Now             func() time.Time
	Log             func(msg string, args ...any)
	ActiveRun       *ActiveRun
	BaseRowsWritten int64
}

type FundamentalsSyncSummary struct {
	InstrumentsTotal   int   `json:"instruments_total"`
	InstrumentsSynced  int   `json:"instruments_synced"`
	InstrumentsSkipped int   `json:"instruments_skipped"`
	InstrumentsFailed  int   `json:"instruments_failed"`
	RowsWritten        int64 `json:"rows_written"`
}

func (o *FundamentalsSyncOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *FundamentalsSyncOptions) logWarn(msg string, args ...any) {
	if o.Log != nil {
		o.Log(msg, args...)
		return
	}
	slog.Warn(msg, args...)
}

func optionalTextValue(value any) string {
	if value == nil {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func scaledNullableInt(value any, scale int64) sql.NullInt64 {
	dec, ok := ParseDecimalValue(value)
	if !ok {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: money.DecimalToScaledInt(dec, scale), Valid: true}
}

func nullableText(value any) sql.NullString {
	return sqlutil.NullStringValue(optionalTextValue(value))
}

func nullableCurrency(value any) sql.NullString {
	return sqlutil.NullStringValue(strings.ToUpper(optionalTextValue(value)))
}

func missingFundamentalsFields(payload RawFundamentals) []string {
	missing := make([]string, 0, fundamentalsFieldCount)
	if _, ok := ParseDecimalValue(payload.PeTrailing); !ok {
		missing = append(missing, "pe_trailing")
	}
	if _, ok := ParseDecimalValue(payload.PeForward); !ok {
		missing = append(missing, "pe_forward")
	}
	if _, ok := ParseDecimalValue(payload.PbRatio); !ok {
		missing = append(missing, "pb_ratio")
	}
	if _, ok := ParseDecimalValue(payload.DividendYield); !ok {
		missing = append(missing, "dividend_yield")
	}
	if _, ok := ParseDecimalValue(payload.MarketCap); !ok {
		missing = append(missing, "market_cap")
	}
	if optionalTextValue(payload.MarketCapCurrency) == "" {
		missing = append(missing, "market_cap_currency")
	}
	if _, ok := ParseDecimalValue(payload.Week52Low); !ok {
		missing = append(missing, "week52_low")
	}
	if _, ok := ParseDecimalValue(payload.Week52High); !ok {
		missing = append(missing, "week52_high")
	}
	if _, ok := ParseDecimalValue(payload.Beta); !ok {
		missing = append(missing, "beta")
	}
	if _, ok := ParseDecimalValue(payload.ExpenseRatio); !ok {
		missing = append(missing, "expense_ratio")
	}
	if optionalTextValue(payload.Sector) == "" {
		missing = append(missing, "sector")
	}
	if optionalTextValue(payload.Industry) == "" {
		missing = append(missing, "industry")
	}
	if optionalTextValue(payload.Category) == "" {
		missing = append(missing, "category")
	}
	if optionalTextValue(payload.NextEarningsDate) == "" {
		missing = append(missing, "next_earnings_date")
	}
	return missing
}

type fundamentalsTarget struct {
	instrument MarketInstrument
	symbol     string
}

func SyncFundamentals(ctx context.Context, q *sqlcdb.Queries, opts FundamentalsSyncOptions) (FundamentalsSyncSummary, error) {
	instrumentRows, err := listActiveInstruments(ctx, q)
	if err != nil {
		return FundamentalsSyncSummary{}, err
	}
	existingFetched := map[int64]string{}
	fundamentalRows, err := q.ListInstrumentFundamentals(ctx)
	if err != nil {
		if !sqlutil.IsNoSuchTable(err) {
			return FundamentalsSyncSummary{}, err
		}
	} else {
		for _, row := range fundamentalRows {
			existingFetched[row.InstrumentID] = row.FetchedAt
		}
	}
	now := opts.now()
	summary := FundamentalsSyncSummary{InstrumentsTotal: len(instrumentRows)}
	targets := make([]fundamentalsTarget, 0, len(instrumentRows))
	symbols := make([]string, 0, len(instrumentRows))
	requestedSymbols := map[string]bool{}
	for _, row := range instrumentRows {
		instrument := MarketInstrumentFromRow(row)
		if instrument.PreferredProvider == PreferredManual {
			summary.InstrumentsSkipped++
			continue
		}
		if unit := strings.ToUpper(strings.TrimSpace(instrument.QuantityUnit)); unit != "" && unit != "UNIT" {
			summary.InstrumentsSkipped++
			continue
		}
		symbol := strings.TrimSpace(ResolveYFinanceSymbol(instrument))
		if symbol == "" {
			summary.InstrumentsFailed++
			opts.logWarn("fundamentals skipped: missing symbol", "instrument", row.Ticker)
			continue
		}
		if !opts.Force {
			if fetchedAt, ok := existingFetched[row.ID]; ok {
				if fetched, err := time.Parse(time.RFC3339, strings.TrimSpace(fetchedAt)); err == nil &&
					now.Sub(fetched) < 24*time.Hour {
					summary.InstrumentsSkipped++
					continue
				}
			}
		}
		targets = append(targets, fundamentalsTarget{instrument: instrument, symbol: symbol})
		if !requestedSymbols[symbol] {
			requestedSymbols[symbol] = true
			symbols = append(symbols, symbol)
		}
	}
	if len(targets) == 0 {
		return summary, nil
	}
	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = &SubprocessYFinanceFetcher{Command: resolveYFinanceCmd(opts.YfinanceCmd), Log: opts.logWarn}
	}
	if sub, ok := fetcher.(*SubprocessYFinanceFetcher); ok && sub != nil && sub.Log == nil {
		cloned := *sub
		cloned.Log = opts.logWarn
		fetcher = &cloned
	}
	payloads, err := fetcher.FetchFundamentals(ctx, symbols, opts.Force)
	if err != nil {
		summary.InstrumentsFailed += len(targets)
		return summary, err
	}
	payloadBySymbol := make(map[string]RawFundamentals, len(payloads))
	for _, payload := range payloads {
		symbol := strings.TrimSpace(payload.Symbol)
		if symbol == "" {
			opts.logWarn("fundamentals response missing symbol")
			continue
		}
		if !requestedSymbols[symbol] {
			opts.logWarn("fundamentals response for unrequested symbol", "symbol", symbol)
			continue
		}
		payloadBySymbol[symbol] = payload
	}
	fetchedAt := formatFetchedAt(now)
	for _, target := range targets {
		payload, ok := payloadBySymbol[target.symbol]
		if !ok {
			summary.InstrumentsFailed++
			opts.logWarn("fundamentals missing from response", "symbol", target.symbol)
			continue
		}
		missing := missingFundamentalsFields(payload)
		if len(missing) == fundamentalsFieldCount {
			summary.InstrumentsFailed++
			opts.logWarn("fundamentals response had no usable fields", "symbol", target.symbol)
			continue
		}
		if len(missing) > 0 {
			opts.logWarn("fundamentals missing fields", "symbol", target.symbol, "fields", strings.Join(missing, ","))
		}
		params := sqlcdb.UpsertInstrumentFundamentalsParams{
			InstrumentID:      target.instrument.ID,
			PeTrailingE4:      scaledNullableInt(payload.PeTrailing, fundamentalsRatioScale),
			PeForwardE4:       scaledNullableInt(payload.PeForward, fundamentalsRatioScale),
			PbRatioE4:         scaledNullableInt(payload.PbRatio, fundamentalsRatioScale),
			DividendYieldBps:  scaledNullableInt(payload.DividendYield, money.ScaleBps),
			MarketCapMinor:    scaledNullableInt(payload.MarketCap, money.ScaleMinor),
			MarketCapCurrency: nullableCurrency(payload.MarketCapCurrency),
			Week52LowMicros:   scaledNullableInt(payload.Week52Low, money.ScaleMicros),
			Week52HighMicros:  scaledNullableInt(payload.Week52High, money.ScaleMicros),
			BetaE4:            scaledNullableInt(payload.Beta, fundamentalsRatioScale),
			ExpenseRatioBps:   scaledNullableInt(payload.ExpenseRatio, money.ScaleBps),
			Sector:            nullableText(payload.Sector),
			Industry:          nullableText(payload.Industry),
			Category:          nullableText(payload.Category),
			NextEarningsDate:  nullableText(payload.NextEarningsDate),
			Source:            "YFINANCE",
			FetchedAt:         fetchedAt,
		}
		if _, err := q.UpsertInstrumentFundamentals(ctx, params); err != nil {
			summary.InstrumentsFailed++
			return summary, err
		}
		summary.InstrumentsSynced++
		summary.RowsWritten++
		if opts.ActiveRun != nil {
			rowsNow := opts.BaseRowsWritten + summary.RowsWritten
			_ = opts.ActiveRun.UpdateProgress(ctx, nil, &rowsNow)
		}
	}
	return summary, nil
}
