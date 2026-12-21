package timeutil

import (
	"context"
	"testing"
	"time"
)

func TestDateHelpers(t *testing.T) {
	d, err := ParseISODate("2024-02-29")
	if err != nil {
		t.Fatalf("ParseISODate leap day: %v", err)
	}
	if FormatISODate(d) != "2024-02-29" {
		t.Fatalf("FormatISODate = %q", FormatISODate(d))
	}
	if ValidISODate("2023-02-29") || ValidISODate("2024-2-01") {
		t.Fatal("expected invalid dates to fail")
	}
	if got := AddYears(d, 1); got != Date(2025, 2, 28) {
		t.Fatalf("AddYears(2024-02-29, 1) = %v", got)
	}
	if got := AddMonths(Date(2025, 1, 31), 1); got != Date(2025, 2, 28) {
		t.Fatalf("AddMonths(2025-01-31, 1) = %v", got)
	}
	if got := DaysBetween(Date(2025, 1, 1), Date(2025, 1, 11)); got != 10 {
		t.Fatalf("DaysBetween = %d, want 10", got)
	}
	dates := []time.Time{Date(2025, 1, 1), Date(2025, 1, 5), Date(2025, 1, 10)}
	if idx := BisectRight(dates, Date(2024, 12, 31)); idx != -1 {
		t.Fatalf("BisectRight before start = %d", idx)
	}
	if idx := BisectRight(dates, Date(2025, 1, 5)); idx != 1 {
		t.Fatalf("BisectRight exact = %d", idx)
	}
	if idx := BisectRight(dates, Date(2025, 1, 9)); idx != 1 {
		t.Fatalf("BisectRight between = %d", idx)
	}
}

func TestYearMonth(t *testing.T) {
	ym, err := ParseYearMonth("2025-11")
	if err != nil {
		t.Fatalf("ParseYearMonth: %v", err)
	}
	if got := ShiftYearMonth(ym, 2); got != (YearMonth{Year: 2026, Month: 1}) {
		t.Fatalf("ShiftYearMonth(+2) = %+v", got)
	}
	if got := ShiftYearMonth(YearMonth{Year: 2025, Month: 1}, -1); got != (YearMonth{Year: 2024, Month: 12}) {
		t.Fatalf("ShiftYearMonth(-1) = %+v", got)
	}
	seq := IterYearMonths(YearMonth{Year: 2025, Month: 11}, YearMonth{Year: 2026, Month: 1})
	if len(seq) != 3 || seq[2].String() != "2026-01" {
		t.Fatalf("IterYearMonths = %+v", seq)
	}
}

func TestSleepContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := SleepContext(ctx, time.Second); err == nil {
		t.Fatal("expected context cancellation error")
	}
}
