package etl

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db/sqlcdb"
)

func writeFundamentalsMock(t *testing.T, payload string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args.txt")
	scriptPath := filepath.Join(dir, "fake_yfinance.sh")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsPath + "'\ncat <<'JSON'\n" + payload + "\nJSON\n"
	if err := os.WriteFile(scriptPath, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return scriptPath, argsPath
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func containsLine(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

func TestSyncFundamentalsScalesAndHandlesPartialPayloads(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	pknID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	seedOpenPositions(t, mgr, aaplID, pknID)
	payload := `[
{"symbol":"AAPL","pe_trailing":28.5,"pe_forward":25.1234,"pb_ratio":45.25,"dividend_yield":0.0245,"market_cap":3000000000000,"market_cap_currency":"usd","week52_low":150.25,"week52_high":250.5,"beta":1.28,"expense_ratio":0.0009,"sector":"Technology","industry":"Consumer Electronics","category":null,"next_earnings_date":"2027-01-28"},
{"symbol":"PKN.WA","sector":"Energy"}
]`
	script, argsPath := writeFundamentalsMock(t, payload)
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var warnings []string
	summary, err := SyncFundamentals(ctx, q, FundamentalsSyncOptions{
		YfinanceCmd: script,
		Now:         func() time.Time { return fixedNow },
		Log: func(msg string, args ...any) {
			warnings = append(warnings, msg)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsTotal != 2 || summary.InstrumentsSynced != 2 || summary.InstrumentsSkipped != 0 ||
		summary.InstrumentsFailed != 0 || summary.RowsWritten != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	args := readLines(t, argsPath)
	for _, want := range []string{"--mode", "fundamentals", "AAPL", "PKN.WA"} {
		if !containsLine(args, want) {
			t.Errorf("args = %v missing %q", args, want)
		}
	}
	if containsLine(args, "--force") {
		t.Errorf("unexpected --force in args %v", args)
	}
	aapl, err := q.GetInstrumentFundamentals(ctx, aaplID)
	if err != nil {
		t.Fatal(err)
	}
	if aapl.PeTrailingE4 != (sql.NullInt64{Int64: 285000, Valid: true}) ||
		aapl.PeForwardE4 != (sql.NullInt64{Int64: 251234, Valid: true}) ||
		aapl.PbRatioE4 != (sql.NullInt64{Int64: 452500, Valid: true}) ||
		aapl.DividendYieldBps != (sql.NullInt64{Int64: 245, Valid: true}) ||
		aapl.MarketCapMinor != (sql.NullInt64{Int64: 300000000000000, Valid: true}) ||
		aapl.Week52LowMicros != (sql.NullInt64{Int64: 150250000, Valid: true}) ||
		aapl.Week52HighMicros != (sql.NullInt64{Int64: 250500000, Valid: true}) ||
		aapl.BetaE4 != (sql.NullInt64{Int64: 12800, Valid: true}) ||
		aapl.ExpenseRatioBps != (sql.NullInt64{Int64: 9, Valid: true}) {
		t.Errorf("aapl scaled = %+v", aapl)
	}
	if aapl.Category.Valid {
		t.Errorf("aapl null fields = %+v", aapl)
	}
	if aapl.MarketCapCurrency != (sql.NullString{String: "USD", Valid: true}) ||
		aapl.Sector != (sql.NullString{String: "Technology", Valid: true}) ||
		aapl.Industry != (sql.NullString{String: "Consumer Electronics", Valid: true}) ||
		aapl.NextEarningsDate != (sql.NullString{String: "2027-01-28", Valid: true}) {
		t.Errorf("aapl text = %+v", aapl)
	}
	if aapl.Source != "YFINANCE" || aapl.FetchedAt != "2026-12-19T12:00:00Z" {
		t.Errorf("aapl metadata = %+v", aapl)
	}
	pkn, err := q.GetInstrumentFundamentals(ctx, pknID)
	if err != nil {
		t.Fatal(err)
	}
	if pkn.Sector != (sql.NullString{String: "Energy", Valid: true}) {
		t.Errorf("pkn sector = %+v", pkn.Sector)
	}
	if pkn.PeTrailingE4.Valid || pkn.PeForwardE4.Valid || pkn.PbRatioE4.Valid ||
		pkn.DividendYieldBps.Valid || pkn.MarketCapMinor.Valid || pkn.MarketCapCurrency.Valid ||
		pkn.Week52LowMicros.Valid || pkn.Week52HighMicros.Valid || pkn.BetaE4.Valid ||
		pkn.ExpenseRatioBps.Valid || pkn.Industry.Valid || pkn.Category.Valid ||
		pkn.NextEarningsDate.Valid {
		t.Errorf("pkn partial fields = %+v", pkn)
	}
	if pkn.Source != "YFINANCE" || pkn.FetchedAt != "2026-12-19T12:00:00Z" {
		t.Errorf("pkn metadata = %+v", pkn)
	}
	if len(warnings) < 2 {
		t.Errorf("expected missing-field warnings, got %v", warnings)
	}
}

func TestSyncFundamentalsTwentyFourHourGateAndForce(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	pknID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	seedOpenPositions(t, mgr, aaplID, pknID)
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	if _, err := q.UpsertInstrumentFundamentals(ctx, sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: aaplID,
		Sector:       sql.NullString{String: "Old Sector", Valid: true},
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-19T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: pknID,
		Sector:       sql.NullString{String: "Old Energy", Valid: true},
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-18T11:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	payload := `[
{"symbol":"AAPL","pe_trailing":30,"sector":"Technology"},
{"symbol":"PKN.WA","pe_trailing":8.5,"sector":"Energy"}
]`
	script, argsPath := writeFundamentalsMock(t, payload)
	summary, err := SyncFundamentals(ctx, q, FundamentalsSyncOptions{
		YfinanceCmd: script,
		Now:         func() time.Time { return fixedNow },
		Log:         func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsTotal != 2 || summary.InstrumentsSynced != 1 || summary.InstrumentsSkipped != 1 ||
		summary.InstrumentsFailed != 0 || summary.RowsWritten != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	args := readLines(t, argsPath)
	if containsLine(args, "AAPL") || !containsLine(args, "PKN.WA") {
		t.Errorf("gated args = %v", args)
	}
	aapl, err := q.GetInstrumentFundamentals(ctx, aaplID)
	if err != nil {
		t.Fatal(err)
	}
	if aapl.Sector.String != "Old Sector" || aapl.FetchedAt != "2026-12-19T10:00:00Z" || aapl.PeTrailingE4.Valid {
		t.Errorf("fresh aapl overwritten: %+v", aapl)
	}
	pkn, err := q.GetInstrumentFundamentals(ctx, pknID)
	if err != nil {
		t.Fatal(err)
	}
	if pkn.Sector.String != "Energy" || pkn.PeTrailingE4 != (sql.NullInt64{Int64: 85000, Valid: true}) ||
		pkn.FetchedAt != "2026-12-19T12:00:00Z" {
		t.Errorf("stale pkn not refreshed: %+v", pkn)
	}

	forcedSummary, err := SyncFundamentals(ctx, q, FundamentalsSyncOptions{
		YfinanceCmd: script,
		Force:       true,
		Now:         func() time.Time { return fixedNow },
		Log:         func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if forcedSummary.InstrumentsSynced != 2 || forcedSummary.InstrumentsSkipped != 0 || forcedSummary.RowsWritten != 2 {
		t.Fatalf("forced summary = %+v", forcedSummary)
	}
	forcedArgs := readLines(t, argsPath)
	if !containsLine(forcedArgs, "--force") || !containsLine(forcedArgs, "AAPL") || !containsLine(forcedArgs, "PKN.WA") {
		t.Errorf("forced args = %v", forcedArgs)
	}
	aapl, err = q.GetInstrumentFundamentals(ctx, aaplID)
	if err != nil {
		t.Fatal(err)
	}
	if aapl.Sector.String != "Technology" || aapl.PeTrailingE4 != (sql.NullInt64{Int64: 300000, Valid: true}) ||
		aapl.FetchedAt != "2026-12-19T12:00:00Z" {
		t.Errorf("forced aapl = %+v", aapl)
	}
}

func TestCLIFundamentalsStepIsWiredAndNonFatal(t *testing.T) {
	mgr, path := newTestManager(t)
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	seedOpenPositions(t, mgr, aaplID)
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	okScript := filepath.Join(dir, "ok.sh")
	okBody := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"  *\" --mode fundamentals \"*)\n" +
		"    echo '[{\"symbol\":\"AAPL\",\"pe_trailing\":28.5,\"sector\":\"Technology\"}]'\n" +
		"    ;;\n" +
		"  *)\n" +
		"    case \" $* \" in\n" +
		"      *\" AAPL \"*)\n" +
		"        echo '{\"prices\":[{\"date\":\"2026-12-19\",\"open\":100,\"high\":101,\"low\":99,\"close\":100.5,\"volume\":1000}],\"dividends\":[],\"splits\":[],\"currency\":\"USD\"}'\n" +
		"        ;;\n" +
		"      *)\n" +
		"        echo '{\"prices\":[],\"dividends\":[],\"splits\":[],\"currency\":\"USD\"}'\n" +
		"        ;;\n" +
		"    esac\n" +
		"    ;;\n" +
		"esac\n"
	if err := os.WriteFile(okScript, []byte(okBody), 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI(t, []string{"prices", "--db", path, "--force"}, CLIOptions{
		YfinanceCmd: okScript,
		Now:         func() time.Time { return fixedNow },
	})
	if code != 0 {
		t.Fatalf("exit = %d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "status=succeeded") || !strings.Contains(stdout, "rows_written=2") {
		t.Fatalf("stdout = %q stderr = %q", stdout, stderr)
	}
	var id int64
	if err := mgr.DB().QueryRow("SELECT id FROM instruments WHERE ticker = 'AAPL'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	got, err := mgr.Queries().GetInstrumentFundamentals(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.PeTrailingE4 != (sql.NullInt64{Int64: 285000, Valid: true}) ||
		got.Sector != (sql.NullString{String: "Technology", Valid: true}) ||
		got.FetchedAt != "2026-12-19T12:00:00Z" {
		t.Errorf("fundamentals = %+v", got)
	}
	status, err := GetLatestStatusForPath(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if status.LatestRun == nil || status.LatestRun.Status != RunSucceeded || status.LatestRun.RowsWritten != 2 {
		t.Fatalf("latest = %+v", status.LatestRun)
	}
	summary := ParseSummary(*status.LatestRun)
	fundamentals, _ := summary["FUNDAMENTALS"].(map[string]any)
	if fundamentals == nil || fundamentals["instruments_synced"] != float64(1) ||
		fundamentals["rows_written"] != float64(1) {
		t.Errorf("summary FUNDAMENTALS = %v", summary["FUNDAMENTALS"])
	}

	mgr2, path2 := newTestManager(t)
	aaplID2 := insertInstrument(t, mgr2, "XNAS", "AAPL", "Apple Inc.", "USD")
	seedOpenPositions(t, mgr2, aaplID2)
	failScript := filepath.Join(dir, "fail.sh")
	failBody := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"  *\" --mode fundamentals \"*)\n" +
		"    echo fundamentals-boom >&2\n" +
		"    exit 3\n" +
		"    ;;\n" +
		"  *)\n" +
		"    if [ \"$1\" = \"AAPL\" ]; then\n" +
		"      echo '{\"prices\":[{\"date\":\"2026-12-19\",\"open\":100,\"high\":101,\"low\":99,\"close\":100.5,\"volume\":1000}],\"dividends\":[],\"splits\":[],\"currency\":\"USD\"}'\n" +
		"    else\n" +
		"      echo '{\"prices\":[],\"dividends\":[],\"splits\":[],\"currency\":\"USD\"}'\n" +
		"    fi\n" +
		"    ;;\n" +
		"esac\n"
	if err := os.WriteFile(failScript, []byte(failBody), 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runCLI(t, []string{"prices", "--db", path2}, CLIOptions{
		YfinanceCmd: failScript,
		Now:         func() time.Time { return fixedNow },
	})
	if code != 0 {
		t.Fatalf("non-fatal exit = %d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "fundamentals sync") || !strings.Contains(stderr, "fundamentals-boom") {
		t.Errorf("stderr missing warning: %q", stderr)
	}
	var count int
	if err := mgr2.DB().QueryRow("SELECT COUNT(*) FROM instrument_fundamentals").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("fundamentals rows after failed fetch = %d", count)
	}
	status2, err := GetLatestStatusForPath(context.Background(), path2)
	if err != nil {
		t.Fatal(err)
	}
	if status2.LatestRun == nil || status2.LatestRun.Status != RunSucceeded {
		t.Fatalf("latest after non-fatal failure = %+v", status2.LatestRun)
	}
	summary2 := ParseSummary(*status2.LatestRun)
	fundamentals2, _ := summary2["FUNDAMENTALS"].(map[string]any)
	if fundamentals2 == nil || fundamentals2["status"] != "failed" {
		t.Errorf("summary FUNDAMENTALS after failure = %v", summary2["FUNDAMENTALS"])
	}
}

func TestSyncFundamentalsSubprocessErrorAndInvalidJSON(t *testing.T) {
	mgr, _ := newTestManager(t)
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	seedOpenPositions(t, mgr, aaplID)
	dir := t.TempDir()
	badJSON := filepath.Join(dir, "bad.sh")
	if err := os.WriteFile(badJSON, []byte("#!/bin/sh\necho not-json\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := SyncFundamentals(context.Background(), mgr.Queries(), FundamentalsSyncOptions{
		YfinanceCmd: badJSON,
		Log:         func(string, ...any) {},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid fundamentals JSON") {
		t.Fatalf("bad json err = %v", err)
	}
	failing := filepath.Join(dir, "fail.sh")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\necho up-down >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = SyncFundamentals(context.Background(), mgr.Queries(), FundamentalsSyncOptions{
		YfinanceCmd: failing,
		Log:         func(string, ...any) {},
	})
	if err == nil || !strings.Contains(err.Error(), "up-down") {
		t.Fatalf("failing script err = %v", err)
	}
}

func TestSyncFundamentalsPerSymbolFailurePreservesCacheAndRetries(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	badID := insertInstrument(t, mgr, "XNAS", "BAD", "Bad Corp", "USD")
	seedOpenPositions(t, mgr, aaplID, badID)
	if _, err := q.UpsertInstrumentFundamentals(ctx, sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: badID,
		PeTrailingE4: sql.NullInt64{Int64: 123400, Valid: true},
		Sector:       sql.NullString{String: "Old Bad", Valid: true},
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-17T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	args1 := filepath.Join(dir, "args1.txt")
	script1 := filepath.Join(dir, "partial.sh")
	body1 := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args1 + "'\n" +
		"echo 'yfinance_fetch: fundamentals BAD: transient timeout' >&2\n" +
		"echo '[{\"symbol\":\"AAPL\",\"pe_trailing\":30,\"sector\":\"Technology\"}]'\n"
	if err := os.WriteFile(script1, []byte(body1), 0o755); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	summary, err := SyncFundamentals(ctx, q, FundamentalsSyncOptions{
		YfinanceCmd: script1,
		Now:         func() time.Time { return fixedNow },
		Log: func(msg string, args ...any) {
			warnings = append(warnings, fmt.Sprint(append([]any{msg}, args...)...))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsTotal != 2 || summary.InstrumentsSynced != 1 || summary.InstrumentsSkipped != 0 ||
		summary.InstrumentsFailed != 1 || summary.RowsWritten != 1 {
		t.Fatalf("partial summary = %+v", summary)
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "yfinance_fetch: fundamentals BAD: transient timeout") {
		t.Errorf("stderr warning not forwarded: %q", joined)
	}
	if !strings.Contains(joined, "missing from response") {
		t.Errorf("missing response warning absent: %q", joined)
	}
	args := readLines(t, args1)
	if !containsLine(args, "AAPL") || !containsLine(args, "BAD") {
		t.Errorf("partial args = %v", args)
	}
	bad, err := q.GetInstrumentFundamentals(ctx, badID)
	if err != nil {
		t.Fatal(err)
	}
	if bad.PeTrailingE4 != (sql.NullInt64{Int64: 123400, Valid: true}) ||
		bad.Sector != (sql.NullString{String: "Old Bad", Valid: true}) ||
		bad.FetchedAt != "2026-12-17T12:00:00Z" {
		t.Errorf("failed symbol overwrote cache: %+v", bad)
	}
	aapl, err := q.GetInstrumentFundamentals(ctx, aaplID)
	if err != nil {
		t.Fatal(err)
	}
	if aapl.PeTrailingE4 != (sql.NullInt64{Int64: 300000, Valid: true}) ||
		aapl.FetchedAt != "2026-12-19T12:00:00Z" {
		t.Errorf("successful symbol not saved: %+v", aapl)
	}

	args2 := filepath.Join(dir, "args2.txt")
	script2 := filepath.Join(dir, "recover.sh")
	body2 := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args2 + "'\n" +
		"echo '[{\"symbol\":\"AAPL\",\"pe_trailing\":30,\"sector\":\"Technology\"},{\"symbol\":\"BAD\",\"pe_trailing\":4.5,\"sector\":\"Energy\"}]'\n"
	if err := os.WriteFile(script2, []byte(body2), 0o755); err != nil {
		t.Fatal(err)
	}
	recovered, err := SyncFundamentals(ctx, q, FundamentalsSyncOptions{
		YfinanceCmd: script2,
		Now:         func() time.Time { return fixedNow },
		Log:         func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if recovered.InstrumentsTotal != 2 || recovered.InstrumentsSynced != 1 || recovered.InstrumentsSkipped != 1 ||
		recovered.InstrumentsFailed != 0 || recovered.RowsWritten != 1 {
		t.Fatalf("recovery summary = %+v", recovered)
	}
	recoveredArgs := readLines(t, args2)
	if containsLine(recoveredArgs, "AAPL") || !containsLine(recoveredArgs, "BAD") {
		t.Errorf("stale failed symbol not retried: %v", recoveredArgs)
	}
	bad, err = q.GetInstrumentFundamentals(ctx, badID)
	if err != nil {
		t.Fatal(err)
	}
	if bad.PeTrailingE4 != (sql.NullInt64{Int64: 45000, Valid: true}) ||
		bad.Sector != (sql.NullString{String: "Energy", Valid: true}) ||
		bad.FetchedAt != "2026-12-19T12:00:00Z" {
		t.Errorf("retried symbol not refreshed: %+v", bad)
	}
}

func TestSyncFundamentalsAllNullPayloadPreservesCache(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	seedOpenPositions(t, mgr, aaplID)
	if _, err := q.UpsertInstrumentFundamentals(ctx, sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: aaplID,
		PeTrailingE4: sql.NullInt64{Int64: 123400, Valid: true},
		Sector:       sql.NullString{String: "Old Sector", Valid: true},
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-17T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	script, _ := writeFundamentalsMock(t, `[{"symbol":"AAPL"}]`)
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var warnings []string
	summary, err := SyncFundamentals(ctx, q, FundamentalsSyncOptions{
		YfinanceCmd: script,
		Now:         func() time.Time { return fixedNow },
		Log: func(msg string, args ...any) {
			warnings = append(warnings, fmt.Sprint(append([]any{msg}, args...)...))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsTotal != 1 || summary.InstrumentsSynced != 0 || summary.InstrumentsFailed != 1 ||
		summary.RowsWritten != 0 {
		t.Fatalf("all-null summary = %+v", summary)
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "no usable fields") {
		t.Errorf("expected no-usable-fields warning, got %v", warnings)
	}
	got, err := q.GetInstrumentFundamentals(ctx, aaplID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PeTrailingE4 != (sql.NullInt64{Int64: 123400, Valid: true}) ||
		got.Sector != (sql.NullString{String: "Old Sector", Valid: true}) ||
		got.FetchedAt != "2026-12-17T12:00:00Z" {
		t.Errorf("all-null payload overwrote cache: %+v", got)
	}
}

func TestCLIFundamentalsPartialUpsertFailureCountsRows(t *testing.T) {
	mgr, path := newTestManager(t)
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	badID := insertInstrument(t, mgr, "XNAS", "BAD", "Bad Corp", "USD")
	seedOpenPositions(t, mgr, aaplID, badID)
	if _, err := mgr.DB().ExecContext(context.Background(),
		fmt.Sprintf("CREATE TRIGGER fail_bad_fundamentals BEFORE INSERT ON instrument_fundamentals "+
			"WHEN NEW.instrument_id = %d BEGIN SELECT RAISE(ABORT, 'upsert boom'); END", badID)); err != nil {
		t.Fatal(err)
	}
	script, _ := writeFundamentalsMock(t, `[
{"symbol":"AAPL","pe_trailing":30,"sector":"Technology"},
{"symbol":"BAD","pe_trailing":4.5,"sector":"Energy"}
]`)
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	code, stdout, stderr := runCLI(t, []string{"prices", "--db", path}, CLIOptions{
		YfinanceCmd: script,
		Now:         func() time.Time { return fixedNow },
		PricesSync: func(context.Context, *sql.DB, *sqlcdb.Queries, *ActiveRun, int64) (map[string]any, int64, error) {
			return map[string]any{"rows_written": int64(0)}, 0, nil
		},
	})
	if code != 0 {
		t.Fatalf("exit = %d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "rows_written=1") {
		t.Fatalf("stdout = %q stderr = %q", stdout, stderr)
	}
	if !strings.Contains(stderr, "upsert boom") {
		t.Errorf("stderr missing partial failure: %q", stderr)
	}
	status, err := GetLatestStatusForPath(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if status.LatestRun == nil || status.LatestRun.RowsWritten != 1 {
		t.Fatalf("latest run = %+v", status.LatestRun)
	}
	summary := ParseSummary(*status.LatestRun)
	fundamentals, _ := summary["FUNDAMENTALS"].(map[string]any)
	if fundamentals == nil || fundamentals["status"] != "failed" ||
		fundamentals["rows_written"] != float64(1) ||
		fundamentals["instruments_synced"] != float64(1) ||
		fundamentals["instruments_failed"] != float64(1) {
		t.Errorf("summary FUNDAMENTALS = %v", summary["FUNDAMENTALS"])
	}
	aapl, err := mgr.Queries().GetInstrumentFundamentals(context.Background(), aaplID)
	if err != nil {
		t.Fatal(err)
	}
	if aapl.PeTrailingE4 != (sql.NullInt64{Int64: 300000, Valid: true}) {
		t.Errorf("aapl partial write missing: %+v", aapl)
	}
	var badCount int
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM instrument_fundamentals WHERE instrument_id = ?", badID).Scan(&badCount); err != nil {
		t.Fatal(err)
	}
	if badCount != 0 {
		t.Errorf("bad fundamentals rows = %d", badCount)
	}
}

func TestCLIFundamentalsPartialFetchWarnsAndPreservesCache(t *testing.T) {
	mgr, path := newTestManager(t)
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	badID := insertInstrument(t, mgr, "XNAS", "BAD", "Bad Corp", "USD")
	seedOpenPositions(t, mgr, aaplID, badID)
	if _, err := mgr.Queries().UpsertInstrumentFundamentals(context.Background(), sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: badID,
		PeTrailingE4: sql.NullInt64{Int64: 123400, Valid: true},
		Sector:       sql.NullString{String: "Old Bad", Valid: true},
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-17T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "partial_cli.sh")
	body := "#!/bin/sh\n" +
		"echo 'yfinance_fetch: fundamentals BAD: transient timeout' >&2\n" +
		"echo '[{\"symbol\":\"AAPL\",\"pe_trailing\":30,\"sector\":\"Technology\"}]'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	code, stdout, stderr := runCLI(t, []string{"prices", "--db", path}, CLIOptions{
		YfinanceCmd: script,
		Now:         func() time.Time { return fixedNow },
		PricesSync: func(context.Context, *sql.DB, *sqlcdb.Queries, *ActiveRun, int64) (map[string]any, int64, error) {
			return map[string]any{"rows_written": int64(0)}, 0, nil
		},
	})
	if code != 0 {
		t.Fatalf("exit = %d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "yfinance_fetch: fundamentals BAD: transient timeout") ||
		!strings.Contains(stderr, "missing from response") {
		t.Errorf("stderr warnings not preserved: %q", stderr)
	}
	if !strings.Contains(stdout, "rows_written=1") {
		t.Fatalf("stdout = %q stderr = %q", stdout, stderr)
	}
	aapl, err := mgr.Queries().GetInstrumentFundamentals(context.Background(), aaplID)
	if err != nil {
		t.Fatal(err)
	}
	if aapl.PeTrailingE4 != (sql.NullInt64{Int64: 300000, Valid: true}) {
		t.Errorf("aapl not synced: %+v", aapl)
	}
	bad, err := mgr.Queries().GetInstrumentFundamentals(context.Background(), badID)
	if err != nil {
		t.Fatal(err)
	}
	if bad.PeTrailingE4 != (sql.NullInt64{Int64: 123400, Valid: true}) ||
		bad.Sector != (sql.NullString{String: "Old Bad", Valid: true}) ||
		bad.FetchedAt != "2026-12-17T12:00:00Z" {
		t.Errorf("failed symbol cache changed: %+v", bad)
	}
}
