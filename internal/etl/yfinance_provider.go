package etl

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

//go:embed yfinance_fetch.py
var embeddedYFinanceScript []byte

// DefaultYFinanceTimeout bounds one subprocess invocation.
const DefaultYFinanceTimeout = 60 * time.Second

// YFinanceCmdEnv names the env var holding the subprocess command.
const YFinanceCmdEnv = "PINGFIN_YFINANCE_CMD"

var exchangeMICWhoSuffixes = map[string]string{
	"XWAR": ".WA",
	"XLON": ".L",
	"XETR": ".DE",
	"XNAS": "",
	"XNYS": "",
	"ARCX": "",
	"BATS": "",
	"XAMS": ".AS",
	"XPAR": ".PA",
	"XSWX": ".SW",
	"XMIL": ".MI",
}

var subunitCurrencyDivisors = map[string]struct {
	currency string
	divisor  decimal.Decimal
}{
	"GBp": {"GBP", decimal.NewFromInt(100)},
	"GBX": {"GBP", decimal.NewFromInt(100)},
}

var europeanETFFallbackSuffixes = []string{".L", ".DE", ".AS", ".MI", ".PA", ".SW"}

// YFinanceFetchError is a yfinance fetch failure (YFinanceFetchError).
type YFinanceFetchError struct {
	Msg        string
	StatusCode int
}

func (e *YFinanceFetchError) Error() string { return e.Msg }

// YFinanceCmdFromEnv returns PINGFIN_YFINANCE_CMD ("" when unset).
func YFinanceCmdFromEnv() string {
	val, ok := os.LookupEnv(YFinanceCmdEnv)
	if ok {
		return strings.TrimSpace(val)
	}
	return defaultYFinanceCmd()
}

func defaultYFinanceCmd() string {
	uvPath := findUVBinary()
	if uvPath == "" {
		return ""
	}
	scriptPath, err := ensureYFinanceScript()
	if err != nil || scriptPath == "" {
		return ""
	}
	return fmt.Sprintf("%q run --quiet %q", uvPath, scriptPath)
}

func findUVBinary() string {
	if p, err := osexec.LookPath("uv"); err == nil && p != "" {
		return p
	}
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "uv"),
			filepath.Join(home, ".cargo", "bin", "uv"),
		)
	}
	candidates = append(candidates, "/usr/local/bin/uv")
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return cand
		}
	}
	return ""
}

func ensureYFinanceScript() (string, error) {
	if abs, err := filepath.Abs(filepath.Join("scripts", "yfinance_fetch.py")); err == nil {
		if info, statErr := os.Stat(abs); statErr == nil && !info.IsDir() {
			return abs, nil
		}
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), "scripts", "yfinance_fetch.py")
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
			return cand, nil
		}
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheRoot) == "" {
		cacheRoot = os.TempDir()
	}
	dir := filepath.Join(cacheRoot, "pingfin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, "yfinance_fetch.py")
	if existing, err := os.ReadFile(target); err == nil && bytes.Equal(existing, embeddedYFinanceScript) {
		return target, nil
	}
	if err := os.WriteFile(target, embeddedYFinanceScript, 0o644); err != nil {
		return "", err
	}
	return target, nil
}

// ResolveYFinanceSymbol resolves the Yahoo symbol for an instrument.
func ResolveYFinanceSymbol(instrument MarketInstrument) string {
	if strings.TrimSpace(instrument.YfinanceSymbol) != "" {
		return strings.TrimSpace(instrument.YfinanceSymbol)
	}
	ticker := strings.TrimSpace(instrument.Ticker)
	mic := strings.ToUpper(strings.TrimSpace(instrument.ExchangeMIC))
	suffix := exchangeMICWhoSuffixes[mic]
	if suffix != "" && !strings.HasSuffix(strings.ToUpper(ticker), strings.ToUpper(suffix)) {
		return ticker + suffix
	}
	return ticker
}

// CandidateYFinanceSymbols returns ordered candidates (EU ETF fallbacks).
func CandidateYFinanceSymbols(instrument MarketInstrument) []string {
	primary := ResolveYFinanceSymbol(instrument)
	if strings.TrimSpace(instrument.YfinanceSymbol) != "" {
		return []string{primary}
	}
	isin := strings.TrimSpace(instrument.ISIN)
	prefix := ""
	if len(isin) >= 2 {
		prefix = strings.ToUpper(isin[:2])
	}
	asset := strings.ToUpper(strings.TrimSpace(instrument.AssetClass))
	isEUETF := prefix == "IE" || prefix == "LU" || asset == "ETF" || asset == "BOND_ETF"
	mic := strings.ToUpper(strings.TrimSpace(instrument.ExchangeMIC))
	if !isEUETF && mic != "XXXX" {
		return []string{primary}
	}
	baseTicker := strings.TrimSpace(instrument.Ticker)
	if idx := strings.Index(baseTicker, "."); idx >= 0 {
		baseTicker = baseTicker[:idx]
	}
	candidates := []string{primary}
	for _, suffix := range europeanETFFallbackSuffixes {
		cand := baseTicker + suffix
		found := false
		for _, c := range candidates {
			if c == cand {
				found = true
				break
			}
		}
		if !found {
			candidates = append(candidates, cand)
		}
	}
	return candidates
}

func normalizeCurrencyAndDivisor(rawCurrency, fallback string) (string, decimal.Decimal) {
	if strings.TrimSpace(rawCurrency) != "" {
		cleaned := strings.TrimSpace(rawCurrency)
		if entry, ok := subunitCurrencyDivisors[cleaned]; ok {
			return entry.currency, entry.divisor
		}
		upper := strings.ToUpper(cleaned)
		if len(upper) == 3 {
			alpha := true
			for _, r := range upper {
				if r < 'A' || r > 'Z' {
					alpha = false
					break
				}
			}
			if alpha {
				return upper, decimal.NewFromInt(1)
			}
		}
	}
	return strings.ToUpper(strings.TrimSpace(fallback)), decimal.NewFromInt(1)
}

// RawPriceRow is one raw OHLCV object in the subprocess JSON contract.
type RawPriceRow struct {
	Date   string `json:"date"`
	Open   any    `json:"open,omitempty"`
	High   any    `json:"high,omitempty"`
	Low    any    `json:"low,omitempty"`
	Close  any    `json:"close,omitempty"`
	Volume any    `json:"volume,omitempty"`
}

// RawDividendRow is one raw dividend object in the JSON contract.
type RawDividendRow struct {
	Date   string `json:"date"`
	Amount any    `json:"amount"`
}

// RawSplitRow is one raw split object in the JSON contract.
type RawSplitRow struct {
	Date  string `json:"date"`
	Ratio any    `json:"ratio"`
}

// RawYFinanceHistory is the intermediate payload from a YFinanceFetcher.
type RawYFinanceHistory struct {
	Prices    []RawPriceRow    `json:"prices"`
	Dividends []RawDividendRow `json:"dividends"`
	Splits    []RawSplitRow    `json:"splits"`
	Currency  string           `json:"currency,omitempty"`
}

// IsEmptyRaw reports whether raw history carries no data.
func (r RawYFinanceHistory) IsEmptyRaw() bool {
	return len(r.Prices) == 0 && len(r.Dividends) == 0 && len(r.Splits) == 0
}

type RawYFinanceQuote struct {
	Symbol        string `json:"symbol"`
	Price         any    `json:"price"`
	PreviousClose any    `json:"previous_close"`
	Currency      string `json:"currency"`
	QuotedAt      string `json:"quoted_at"`
}

type YFinanceQuoteFetcher interface {
	FetchQuote(ctx context.Context, symbol string) (RawYFinanceQuote, error)
}

type YFinanceQuoteFetcherFunc func(ctx context.Context, symbol string) (RawYFinanceQuote, error)

func (f YFinanceQuoteFetcherFunc) FetchQuote(ctx context.Context, symbol string) (RawYFinanceQuote, error) {
	return f(ctx, symbol)
}

// YFinanceFetcher abstracts raw Yahoo history fetching.
type YFinanceFetcher interface {
	FetchHistory(ctx context.Context, symbol, startDate, endDate string) (RawYFinanceHistory, error)
}

// YFinanceFetcherFunc adapts a function to YFinanceFetcher.
type YFinanceFetcherFunc func(ctx context.Context, symbol, startDate, endDate string) (RawYFinanceHistory, error)

// FetchHistory implements YFinanceFetcher.
func (f YFinanceFetcherFunc) FetchHistory(ctx context.Context, symbol, startDate, endDate string) (RawYFinanceHistory, error) {
	return f(ctx, symbol, startDate, endDate)
}

// SplitCommand splits a command string honoring single/double quotes and
// backslash escapes (no shell expansion). Returns nil for empty input.
func SplitCommand(command string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	has := false
	for _, r := range command {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			has = true
			continue
		}
		if r == '\\' && !inSingle {
			escaped = true
			has = true
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
			has = true
			continue
		}
		if inDouble {
			if r == '"' {
				inDouble = false
			} else {
				cur.WriteRune(r)
			}
			has = true
			continue
		}
		switch r {
		case '\'':
			inSingle = true
			has = true
		case '"':
			inDouble = true
			has = true
		case ' ', '\t':
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if escaped {
		cur.WriteRune('\\')
	}
	if inSingle || inDouble {
		return nil, fmt.Errorf("unterminated quote in command %q", command)
	}
	if has {
		out = append(out, cur.String())
	}
	return out, nil
}

// SubprocessYFinanceFetcher invokes PINGFIN_YFINANCE_CMD as an isolated
// subprocess with a clean JSON stdout contract:
//
//	<cmd...> <symbol> [--start YYYY-MM-DD] [--end YYYY-MM-DD]
//
// stdout must be a single JSON RawYFinanceHistory object; stderr is only
// surfaced (truncated) on failure.
type SubprocessYFinanceFetcher struct {
	Command string
	Timeout time.Duration
	Log     func(msg string, args ...any)
}

func (f *SubprocessYFinanceFetcher) resolveCommandParts() ([]string, error) {
	if f == nil || strings.TrimSpace(f.Command) == "" {
		return nil, &YFinanceFetchError{
			Msg: "yfinance subprocess not configured (set PINGFIN_YFINANCE_CMD to enable yfinance)",
		}
	}
	parts, err := SplitCommand(f.Command)
	if err != nil || len(parts) == 0 {
		return nil, &YFinanceFetchError{Msg: fmt.Sprintf("invalid yfinance command %q: %v", f.Command, err)}
	}
	return parts, nil
}

func (f *SubprocessYFinanceFetcher) Available() bool {
	parts, err := f.resolveCommandParts()
	if err != nil {
		return false
	}
	_, err = osexec.LookPath(parts[0])
	return err == nil
}

func YFinanceAvailable(cmd string) bool {
	return (&SubprocessYFinanceFetcher{Command: cmd}).Available()
}

func (f *SubprocessYFinanceFetcher) runSubprocess(ctx context.Context, extraArgs []string, timeoutPrefix, failPrefix string) ([]byte, string, error) {
	parts, err := f.resolveCommandParts()
	if err != nil {
		return nil, "", err
	}
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = DefaultYFinanceTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := make([]string, 0, len(parts)-1+len(extraArgs))
	args = append(args, parts[1:]...)
	args = append(args, extraArgs...)
	cmd := osexec.CommandContext(runCtx, parts[0], args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[:500]
		}
		if runCtx.Err() != nil {
			return nil, "", &YFinanceFetchError{
				Msg: fmt.Sprintf("%s: %v (%s)", timeoutPrefix, runCtx.Err(), msg),
			}
		}
		detail := msg
		if detail == "" {
			detail = err.Error()
		}
		return nil, "", &YFinanceFetchError{Msg: fmt.Sprintf("%s: %s", failPrefix, detail)}
	}
	return stdout.Bytes(), stderr.String(), nil
}

func (f *SubprocessYFinanceFetcher) FetchQuote(ctx context.Context, symbol string) (RawYFinanceQuote, error) {
	cleaned := strings.TrimSpace(symbol)
	extraArgs := []string{"--mode", "quote", cleaned}
	stdout, _, err := f.runSubprocess(
		ctx,
		extraArgs,
		fmt.Sprintf("yfinance quote subprocess timed out for %s", cleaned),
		fmt.Sprintf("yfinance quote request failed for %s", cleaned),
	)
	if err != nil {
		return RawYFinanceQuote{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(stdout))
	dec.UseNumber()
	var raw RawYFinanceQuote
	if err := dec.Decode(&raw); err != nil {
		return RawYFinanceQuote{}, &YFinanceFetchError{
			Msg: fmt.Sprintf("invalid quote JSON from yfinance subprocess for %s: %v", cleaned, err),
		}
	}
	return raw, nil
}

func (f *SubprocessYFinanceFetcher) FetchHistory(ctx context.Context, symbol, startDate, endDate string) (RawYFinanceHistory, error) {
	extraArgs := []string{symbol}
	if strings.TrimSpace(startDate) != "" {
		extraArgs = append(extraArgs, "--start", strings.TrimSpace(startDate))
	}
	if strings.TrimSpace(endDate) != "" {
		extraArgs = append(extraArgs, "--end", strings.TrimSpace(endDate))
	}
	stdout, _, err := f.runSubprocess(
		ctx,
		extraArgs,
		fmt.Sprintf("yfinance subprocess timed out for %s", symbol),
		fmt.Sprintf("yfinance request failed for %s", symbol),
	)
	if err != nil {
		return RawYFinanceHistory{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(stdout))
	dec.UseNumber()
	var raw RawYFinanceHistory
	if err := dec.Decode(&raw); err != nil {
		return RawYFinanceHistory{}, &YFinanceFetchError{
			Msg: fmt.Sprintf("invalid JSON from yfinance subprocess for %s: %v", symbol, err),
		}
	}
	if raw.Prices == nil {
		raw.Prices = []RawPriceRow{}
	}
	if raw.Dividends == nil {
		raw.Dividends = []RawDividendRow{}
	}
	if raw.Splits == nil {
		raw.Splits = []RawSplitRow{}
	}
	return raw, nil
}

func scaleOptionalPrice(value any, divisor decimal.Decimal) *int64 {
	dec, ok := ParseDecimalValue(value)
	if !ok {
		return nil
	}
	adjusted := dec.Div(divisor)
	if adjusted.Sign() < 0 {
		return nil
	}
	scaled, ok := ScaleDecimalToMicros(adjusted, true)
	if !ok {
		return nil
	}
	return &scaled
}

// YFinanceProvider normalizes raw history into provider results, keeping
// symbol resolution and GBp/GBX normalization in Go.
type YFinanceProvider struct {
	Fetcher YFinanceFetcher
}

// Fetch implements MarketProvider.
func (p *YFinanceProvider) Fetch(ctx context.Context, instrument MarketInstrument, startDate, endDate string) (ProviderFetchResult, error) {
	if p.Fetcher == nil {
		return ProviderFetchResult{}, &YFinanceFetchError{Msg: "yfinance fetcher not configured"}
	}
	candidates := CandidateYFinanceSymbols(instrument)
	primary := candidates[0]
	var lastErr error
	chosen := primary
	var raw *RawYFinanceHistory
	for idx, symbol := range candidates {
		attempt, err := p.Fetcher.FetchHistory(ctx, symbol, startDate, endDate)
		if err != nil {
			if idx == 0 && len(candidates) == 1 {
				return ProviderFetchResult{}, err
			}
			lastErr = err
			continue
		}
		if !attempt.IsEmptyRaw() {
			a := attempt
			raw = &a
			chosen = symbol
			break
		}
		if raw == nil {
			a := attempt
			raw = &a
		}
	}
	if raw == nil {
		if lastErr != nil {
			return ProviderFetchResult{}, lastErr
		}
		return ProviderFetchResult{ResolvedSymbol: &primary}, nil
	}
	currency, divisor := normalizeCurrencyAndDivisor(raw.Currency, instrument.Currency)

	pricesByDate := map[string]PriceBar{}
	for _, row := range raw.Prices {
		isoDate, ok := extractISODate(row.Date)
		if !ok || !dateInRange(isoDate, startDate, endDate) {
			continue
		}
		closeDec, ok := ParseDecimalValue(row.Close)
		if !ok || closeDec.Sign() <= 0 {
			continue
		}
		closeMicros, ok := ScaleDecimalToMicros(closeDec.Div(divisor), false)
		if !ok {
			continue
		}
		pricesByDate[isoDate] = PriceBar{
			PriceDate:   isoDate,
			OpenMicros:  scaleOptionalPrice(row.Open, divisor),
			HighMicros:  scaleOptionalPrice(row.High, divisor),
			LowMicros:   scaleOptionalPrice(row.Low, divisor),
			CloseMicros: closeMicros,
			Volume:      ParseOptionalVolume(row.Volume),
			Currency:    currency,
			Source:      SourceYFinance,
		}
	}
	dividendsByDate := map[string]DividendEvent{}
	for _, d := range raw.Dividends {
		isoDate, ok := extractISODate(d.Date)
		if !ok || !dateInRange(isoDate, startDate, endDate) {
			continue
		}
		amountDec, ok := ParseDecimalValue(d.Amount)
		if !ok || amountDec.Sign() <= 0 {
			continue
		}
		amountMicros, ok := ScaleDecimalToMicros(amountDec.Div(divisor), false)
		if !ok {
			continue
		}
		dividendsByDate[isoDate] = DividendEvent{
			ExDate: isoDate, AmountMicros: amountMicros, Currency: currency, Source: SourceYFinance,
		}
	}
	splitsByDate := map[string]SplitEvent{}
	for _, s := range raw.Splits {
		isoDate, ok := extractISODate(s.Date)
		if !ok || !dateInRange(isoDate, startDate, endDate) {
			continue
		}
		ratioDec, ok := ParseDecimalValue(s.Ratio)
		if !ok || ratioDec.Sign() <= 0 {
			continue
		}
		ratioE6, ok := DecimalToScaledInt(ratioDec, RatioE6Scale, false)
		if !ok {
			continue
		}
		splitsByDate[isoDate] = SplitEvent{SplitDate: isoDate, RatioE6: ratioE6, Source: SourceYFinance}
	}
	prices := sortedByKey(pricesByDate)
	dividends := sortedByKey(dividendsByDate)
	splits := sortedByKey(splitsByDate)
	resolved := chosen
	return ProviderFetchResult{
		Prices: prices, Dividends: dividends, Splits: splits, ResolvedSymbol: &resolved,
	}, nil
}

func sortedByKey[V any](m map[string]V) []V {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]V, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}
