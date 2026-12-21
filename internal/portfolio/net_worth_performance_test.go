package portfolio

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// decW is the white-box decimal shorthand (dec is taken by the
// black-box test files in this package's other test package).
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
	// Deposit 10000, gain to 12000, deposit 6000 (total 18000),
	// withdraw 4000 (total 14000), gain to 16800 over exactly 2 years.
	// Only the two gains (20% each) are return: TWR = 1.2*1.2-1 = 44%.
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
	// 731 days (2024 is a leap year): CAGR = 1.44^(365/731)-1 ≈ 0.1996.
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
	// All-zero values: no active period, zero denominator.
	history := []NetWorthHistoryPoint{histW("2025-01-01", "0"), histW("2026-01-01", "0")}
	flows := map[time.Time]decimal.Decimal{mustDateW("2025-01-01"): decW("1000")}
	if twr, cagr := wholePortfolioPerformanceFromFlows(history, flows); twr != nil || cagr != nil {
		t.Fatalf("zero history: twr=%s cagr=%s, want nil/nil", twrStr(t, twr), twrStr(t, cagr))
	}
}

func TestWholePortfolioPerformanceShortHistory(t *testing.T) {
	// Single point: TWR chains the initial deployment (0% gain) but
	// there is no horizon to annualize, so CAGR stays nil ("—").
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
	// pin-m5j4 regression guard at whole-portfolio level: a standalone
	// outflow while the portfolio is worth zero must not zero the
	// cumulative TWR; the later 1000 -> 1200 gain is exactly +20%.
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
	// Bug 3 (pin-p4ea review): CAGR must annualize from the first
	// active date (2024-06-01, initial deployment), not history[0]
	// (2024-05-03, zero-value prefix). 2024-06-01 -> 2025-06-01 is
	// exactly 365 days, so CAGR == TWR. Off the old history[0] span
	// (394 days) it would be deflated to ~0.184.
	if got := twrStr(t, cagr); got != "0.200000" {
		t.Fatalf("cagr = %s, want 0.200000 (365d from first active date)", got)
	}
}

func TestWholePortfolioPerformanceCAGRFromFirstObservedValue(t *testing.T) {
	// Capital already exists at history[0] with no recorded flow:
	// the first chained period runs off that prior value, so the
	// CAGR horizon starts at history[0].Date (when the value was
	// observed), not at the first chained period's date.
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
	// Bond bought for 1000 (external inflow into the bonds pillar),
	// redeemed for 1050 (external outflow): the 50 gain on the 10000
	// total capital base is +0.5% TWR, not a -loss/+gain swing.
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
	// Period factors: 1.0 * (10000-1000)/9000 * (9000+1050)/10000 = 1.005.
	if got := twrStr(t, twr); got != "0.005000" {
		t.Fatalf("twr = %s, want 0.005000", got)
	}
}

func TestWholePortfolioPerformanceTotalLoss(t *testing.T) {
	// Total wipeout: TWR = -100%, CAGR undefined (non-positive base).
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
