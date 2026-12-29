package portfolio

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func pt(dateStr, twrPct string) PerformancePoint {
	d, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		panic(err)
	}
	v, err := decimal.NewFromString(twrPct)
	if err != nil {
		panic(err)
	}
	return PerformancePoint{Date: d, TwrPct: v}
}

func assertDecPtrEq(t *testing.T, label string, got *decimal.Decimal, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: got nil, want %s", label, want)
	}
	w := decimal.RequireFromString(want)
	if !got.Equal(w) {
		t.Fatalf("%s: got %s, want %s", label, got.String(), w.String())
	}
}

func assertDecPtrNil(t *testing.T, label string, got *decimal.Decimal) {
	t.Helper()
	if got != nil {
		t.Fatalf("%s: got %s, want nil", label, got.String())
	}
}

func TestComputeMonthlyReturnsEmpty(t *testing.T) {
	rows := ComputeMonthlyReturns(nil)
	if rows == nil {
		t.Fatal("expected non-nil empty slice for nil input")
	}
	if len(rows) != 0 {
		t.Fatalf("expected 0 rows, got %d", len(rows))
	}
	rows = ComputeMonthlyReturns([]PerformancePoint{})
	if len(rows) != 0 {
		t.Fatalf("expected 0 rows, got %d", len(rows))
	}
}

func TestComputeMonthlyReturnsCompoundingAndOrdering(t *testing.T) {
	series := []PerformancePoint{
		pt("2025-02-28", "17.70"),
		pt("2024-11-15", "1.00"),
		pt("2024-11-30", "10.00"),
		pt("2024-12-31", "10.00"),
		pt("2025-01-10", "15.00"),
		pt("2025-01-31", "21.00"),
		pt("2024-10-10", "5.00"),
		pt("2024-10-31", "0.00"),
	}

	rows := ComputeMonthlyReturns(series)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}

	if rows[0].Year != 2025 || rows[1].Year != 2024 {
		t.Fatalf("expected years [2025 2024], got [%d %d]", rows[0].Year, rows[1].Year)
	}

	y2024 := rows[1]
	for m := 0; m < 9; m++ {
		assertDecPtrNil(t, "2024 empty month", y2024.Months[m])
	}
	assertDecPtrEq(t, "2024-10", y2024.Months[9], "0.00")
	assertDecPtrEq(t, "2024-11", y2024.Months[10], "10.00")
	assertDecPtrEq(t, "2024-12", y2024.Months[11], "0.00")
	assertDecPtrEq(t, "2024 YTD", y2024.YTD, "10.00")

	y2025 := rows[0]
	assertDecPtrEq(t, "2025-01", y2025.Months[0], "10.00")
	assertDecPtrEq(t, "2025-02", y2025.Months[1], "-2.73")
	for m := 2; m < 12; m++ {
		assertDecPtrNil(t, "2025 future month", y2025.Months[m])
	}
	assertDecPtrEq(t, "2025 YTD", y2025.YTD, "7.00")

	comp := decimal.NewFromInt(1)
	for _, m := range y2025.Months {
		if m != nil {
			comp = comp.Mul(decimal.NewFromInt(1).Add(m.Div(decimal.NewFromInt(100))))
		}
	}
	compPct := quantizePct(comp.Sub(decimal.NewFromInt(1)).Mul(decimal.NewFromInt(100)))
	if compPct.Sub(*y2025.YTD).Abs().GreaterThan(decimal.RequireFromString("0.02")) {
		t.Fatalf("2025 compounded months %s did not match YTD %s", compPct, *y2025.YTD)
	}
}

func TestComputeMonthlyReturnsGapMonthChainsToYTD(t *testing.T) {
	series := []PerformancePoint{
		pt("2025-01-31", "10.00"),
		pt("2025-03-31", "21.00"),
	}

	rows := ComputeMonthlyReturns(series)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	y := rows[0]
	assertDecPtrEq(t, "2025-01", y.Months[0], "10.00")
	assertDecPtrNil(t, "2025-02 gap", y.Months[1])
	assertDecPtrEq(t, "2025-03", y.Months[2], "10.00")
	assertDecPtrEq(t, "2025 YTD", y.YTD, "21.00")

	comp := decimal.NewFromInt(1)
	for _, m := range y.Months {
		if m != nil {
			comp = comp.Mul(decimal.NewFromInt(1).Add(m.Div(decimal.NewFromInt(100))))
		}
	}
	compPct := quantizePct(comp.Sub(decimal.NewFromInt(1)).Mul(decimal.NewFromInt(100)))
	if !compPct.Equal(*y.YTD) {
		t.Fatalf("compounded %s != YTD %s", compPct, *y.YTD)
	}
}

func TestComputeMonthlyReturnsExactMultiYearProduct(t *testing.T) {
	series := []PerformancePoint{
		pt("2023-12-31", "10.00"),
		pt("2024-03-31", "21.00"),
		pt("2024-06-30", "33.10"),
		pt("2024-12-31", "46.41"),
	}

	rows := ComputeMonthlyReturns(series)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	y2024 := rows[0]
	assertDecPtrEq(t, "2024-03", y2024.Months[2], "10.00")
	assertDecPtrEq(t, "2024-06", y2024.Months[5], "10.00")
	assertDecPtrEq(t, "2024-12", y2024.Months[11], "10.00")
	assertDecPtrEq(t, "2024 YTD", y2024.YTD, "33.10")
}

func TestComputeMonthlyReturnsZeroIndexGuard(t *testing.T) {
	series := []PerformancePoint{
		pt("2025-01-31", "-100.00"),
		pt("2025-02-28", "0.00"),
	}

	rows := ComputeMonthlyReturns(series)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	assertDecPtrEq(t, "2025-01", rows[0].Months[0], "-100.00")
	assertDecPtrNil(t, "2025-02 after wipeout", rows[0].Months[1])
	assertDecPtrEq(t, "2025 YTD", rows[0].YTD, "0.00")
}

func nwPt(dateStr string, twrPct *string) NetWorthHistoryPoint {
	var d time.Time
	if dateStr != "" {
		var err error
		d, err = time.Parse("2006-01-02", dateStr)
		if err != nil {
			panic(err)
		}
	}
	var v *decimal.Decimal
	if twrPct != nil {
		parsed := decimal.RequireFromString(*twrPct)
		v = &parsed
	}
	return NetWorthHistoryPoint{Date: d, TwrPct: v}
}

func strPtr(s string) *string { return &s }

func TestComputeNetWorthMonthlyReturnsAllNilAndInvalidDates(t *testing.T) {
	rows := ComputeNetWorthMonthlyReturns([]NetWorthHistoryPoint{
		nwPt("2024-01-31", nil),
		nwPt("2024-02-29", nil),
		nwPt("", strPtr("5.00")),
	})
	if rows == nil {
		t.Fatal("expected non-nil empty slice")
	}
	if len(rows) != 0 {
		t.Fatalf("expected 0 rows for all-nil/invalid-date series, got %d", len(rows))
	}
}

func TestComputeNetWorthMonthlyReturnsLeadingNilGapsAndPartialMonth(t *testing.T) {
	series := []NetWorthHistoryPoint{
		nwPt("2023-12-31", nil),
		nwPt("2024-01-31", nil),
		nwPt("2024-02-15", nil),
		nwPt("", strPtr("99.00")),
		nwPt("2024-03-31", strPtr("5.00")),
		nwPt("2024-04-15", strPtr("8.00")),
		nwPt("2024-04-30", nil),
		nwPt("2024-05-31", nil),
		nwPt("2024-06-30", strPtr("18.80")),
		nwPt("2024-12-31", strPtr("18.80")),
		nwPt("2025-01-31", strPtr("24.74")),
		nwPt("2025-02-14", strPtr("21.00")),
	}

	rows := ComputeNetWorthMonthlyReturns(series)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows (2025, 2024; skipping all-nil 2023), got %d", len(rows))
	}
	if rows[0].Year != 2025 || rows[1].Year != 2024 {
		t.Fatalf("expected years [2025 2024], got [%d %d]", rows[0].Year, rows[1].Year)
	}

	y2024 := rows[1]
	assertDecPtrNil(t, "2024-01 leading nil", y2024.Months[0])
	assertDecPtrNil(t, "2024-02 leading nil", y2024.Months[1])
	assertDecPtrEq(t, "2024-03 first valid", y2024.Months[2], "5.00")
	assertDecPtrEq(t, "2024-04 valid before month-end nil", y2024.Months[3], "2.86")
	assertDecPtrNil(t, "2024-05 gap nil", y2024.Months[4])
	assertDecPtrEq(t, "2024-06 after gap", y2024.Months[5], "10.00")
	assertDecPtrEq(t, "2024-12 flat", y2024.Months[11], "0.00")
	assertDecPtrEq(t, "2024 YTD", y2024.YTD, "18.80")

	y2025 := rows[0]
	assertDecPtrEq(t, "2025-01", y2025.Months[0], "5.00")
	assertDecPtrEq(t, "2025-02 partial month", y2025.Months[1], "-3.00")
	for m := 2; m < 12; m++ {
		assertDecPtrNil(t, "2025 future month", y2025.Months[m])
	}
	assertDecPtrEq(t, "2025 YTD", y2025.YTD, "1.85")
}
