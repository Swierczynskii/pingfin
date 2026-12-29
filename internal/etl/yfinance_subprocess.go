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
	"strings"
	"time"
)

//go:embed yfinance_fetch.py
var embeddedYFinanceScript []byte

const DefaultYFinanceTimeout = 60 * time.Second

const YFinanceCmdEnv = "PINGFIN_YFINANCE_CMD"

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
	extraArgs := []string{"--mode", "quote", "--", cleaned}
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
	extraArgs := []string{}
	if strings.TrimSpace(startDate) != "" {
		extraArgs = append(extraArgs, "--start", strings.TrimSpace(startDate))
	}
	if strings.TrimSpace(endDate) != "" {
		extraArgs = append(extraArgs, "--end", strings.TrimSpace(endDate))
	}
	extraArgs = append(extraArgs, "--", strings.TrimSpace(symbol))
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
