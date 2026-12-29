package portfolio

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func decW(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

func histW(date, total string) NetWorthHistoryPoint {
	return NetWorthHistoryPoint{Date: dateOnly(mustDateW(date)), Total: decW(total)}
}

func mustDateW(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func twrStr(t *testing.T, v *decimal.Decimal) string {
	t.Helper()
	if v == nil {
		return "<nil>"
	}
	return v.StringFixed(6)
}

func TestWholePortfolioPerformanceInflowsOutflowsNeutral(t *testing.T) {
	history := []NetWorthHistoryPoint{
		histW("2024-01-01", "10000"),
		histW("2024-07-01", "12000"),
		histW("2025-01-01", "18000"),
		histW("2025-07-01", "14000"),
		histW("2026-01-01", "16800"),
	}
	flows := map[time.Time]decimal.Decimal{
		mustDateW("2024-01-01"): decW("10000"),
		mustDateW("2025-01-01"): decW("6000"),
		mustDateW("2025-07-01"): decW("-4000"),
	}
	twr, cagr := wholePortfolioPerformanceFromFlows(history, flows)
	if got := twrStr(t, twr); got != "0.440000" {
		t.Fatalf("twr = %s, want 0.440000", got)
	}
	if cagr == nil || cagr.LessThanOrEqual(decZero) || cagr.GreaterThan(decW("0.21")) {
		t.Fatalf("cagr = %s, want in (0, 0.21]", twrStr(t, cagr))
	}
}

func TestWholePortfolioPerformanceCAGRMatchesTWRAtOneYear(t *testing.T) {
	history := []NetWorthHistoryPoint{
		histW("2025-01-01", "10000"),
		histW("2026-01-01", "11000"),
	}
	flows := map[time.Time]decimal.Decimal{mustDateW("2025-01-01"): decW("10000")}
	twr, cagr := wholePortfolioPerformanceFromFlows(history, flows)
	if got := twrStr(t, twr); got != "0.100000" {
		t.Fatalf("twr = %s, want 0.100000", got)
	}
	if got := twrStr(t, cagr); got != "0.100000" {
		t.Fatalf("cagr = %s, want 0.100000", got)
	}
}

func TestWholePortfolioPerformanceEmptyAndZeroHistory(t *testing.T) {
	if twr, cagr := wholePortfolioPerformanceFromFlows(nil, nil); twr != nil || cagr != nil {
		t.Fatalf("empty history: twr=%s cagr=%s, want nil/nil", twrStr(t, twr), twrStr(t, cagr))
	}
	history := []NetWorthHistoryPoint{histW("2025-01-01", "0"), histW("2026-01-01", "0")}
	flows := map[time.Time]decimal.Decimal{mustDateW("2025-01-01"): decW("1000")}
	if twr, cagr := wholePortfolioPerformanceFromFlows(history, flows); twr != nil || cagr != nil {
		t.Fatalf("zero history: twr=%s cagr=%s, want nil/nil", twrStr(t, twr), twrStr(t, cagr))
	}
}

func TestWholePortfolioPerformanceShortHistory(t *testing.T) {
	history := []NetWorthHistoryPoint{histW("2025-01-01", "10000")}
	flows := map[time.Time]decimal.Decimal{mustDateW("2025-01-01"): decW("10000")}
	twr, cagr := wholePortfolioPerformanceFromFlows(history, flows)
	if got := twrStr(t, twr); got != "0.000000" {
		t.Fatalf("twr = %s, want 0.000000", got)
	}
	if cagr != nil {
		t.Fatalf("cagr = %s, want nil for zero-length horizon", twrStr(t, cagr))
	}
}

func TestWholePortfolioPerformanceZeroHoldingsOutflowIgnored(t *testing.T) {
	history := []NetWorthHistoryPoint{
		histW("2024-05-03", "0"),
		histW("2024-06-01", "1000"),
		histW("2025-06-01", "1200"),
	}
	flows := map[time.Time]decimal.Decimal{
		mustDateW("2024-05-03"): decW("-14.39"),
		mustDateW("2024-06-01"): decW("1000"),
	}
	twr, cagr := wholePortfolioPerformanceFromFlows(history, flows)
	if got := twrStr(t, twr); got != "0.200000" {
		t.Fatalf("twr = %s, want 0.200000", got)
	}
	if got := twrStr(t, cagr); got != "0.200000" {
		t.Fatalf("cagr = %s, want 0.200000 (365d from first active date)", got)
	}
}

func TestWholePortfolioPerformanceCAGRFromFirstObservedValue(t *testing.T) {
	history := []NetWorthHistoryPoint{
		histW("2025-01-01", "5000"),
		histW("2025-07-01", "5500"),
		histW("2026-01-01", "5500"),
	}
	twr, cagr := wholePortfolioPerformanceFromFlows(history, nil)
	if got := twrStr(t, twr); got != "0.100000" {
		t.Fatalf("twr = %s, want 0.100000", got)
	}
	if got := twrStr(t, cagr); got != "0.100000" {
		t.Fatalf("cagr = %s, want 0.100000 (365d from 2025-01-01)", got)
	}
}

func TestWholePortfolioPerformanceBondPurchaseRedemptionFlows(t *testing.T) {
	history := []NetWorthHistoryPoint{
		histW("2025-01-01", "9000"),
		histW("2025-02-01", "10000"),
		histW("2025-08-01", "9000"),
	}
	flows := map[time.Time]decimal.Decimal{
		mustDateW("2025-01-01"): decW("9000"),
		mustDateW("2025-02-01"): decW("1000"),
		mustDateW("2025-08-01"): decW("-1050"),
	}
	twr, _ := wholePortfolioPerformanceFromFlows(history, flows)
	if got := twrStr(t, twr); got != "0.005000" {
		t.Fatalf("twr = %s, want 0.005000", got)
	}
}

func TestWholePortfolioPerformanceTotalLoss(t *testing.T) {
	history := []NetWorthHistoryPoint{
		histW("2025-01-01", "10000"),
		histW("2026-01-01", "0"),
	}
	flows := map[time.Time]decimal.Decimal{mustDateW("2025-01-01"): decW("10000")}
	twr, cagr := wholePortfolioPerformanceFromFlows(history, flows)
	if got := twrStr(t, twr); got != "-1.000000" {
		t.Fatalf("twr = %s, want -1.000000", got)
	}
	if cagr != nil {
		t.Fatalf("cagr = %s, want nil for non-positive growth base", twrStr(t, cagr))
	}
}

func TestSampleDatesForHistoryIncludesMonthEnds(t *testing.T) {
	earliest := mustDateW("2023-01-15")
	asOf := mustDateW("2025-06-15")
	dates := sampleDatesForHistory(earliest, asOf, map[time.Time]bool{earliest: true})
	have := map[string]bool{}
	for _, d := range dates {
		have[d.Format("2006-01-02")] = true
	}
	for _, want := range []string{
		"2023-01-31", "2023-02-28", "2023-12-31",
		"2024-02-29", "2024-06-30", "2024-12-31",
		"2025-01-31", "2025-05-31", "2025-06-15",
	} {
		if !have[want] {
			t.Errorf("sampleDatesForHistory missing expected month-end/asOf %s", want)
		}
	}
	if have["2025-06-30"] {
		t.Errorf("sampleDatesForHistory must not include month-end after asOf (2025-06-30)")
	}
}
