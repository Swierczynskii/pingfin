package timeutil

import (
	"fmt"
	"strconv"
	"strings"
)

type YearMonth struct {
	Year  int
	Month int
}

func (ym YearMonth) String() string {
	return FormatYearMonth(ym.Year, ym.Month)
}

func (ym YearMonth) Less(other YearMonth) bool {
	return ym.Year < other.Year || (ym.Year == other.Year && ym.Month < other.Month)
}

func (ym YearMonth) Shift(delta int) YearMonth {
	return ShiftYearMonth(ym, delta)
}

func FormatYearMonth(year, month int) string {
	return fmt.Sprintf("%04d-%02d", year, month)
}

func ParseYearMonth(value string) (YearMonth, error) {
	cleaned := strings.TrimSpace(value)
	if len(cleaned) != 7 || cleaned[4] != '-' || !isASCIIDigits(cleaned[:4]) || !isASCIIDigits(cleaned[5:]) {
		return YearMonth{}, fmt.Errorf("invalid year-month %q (expected YYYY-MM)", value)
	}
	year, _ := strconv.Atoi(cleaned[:4])
	month, _ := strconv.Atoi(cleaned[5:])
	if year < 1900 || month < 1 || month > 12 {
		return YearMonth{}, fmt.Errorf("invalid year-month %q (expected YYYY-MM with month 01..12)", value)
	}
	return YearMonth{Year: year, Month: month}, nil
}

func ShiftYearMonth(ym YearMonth, delta int) YearMonth {
	total := ym.Year*12 + (ym.Month - 1) + delta
	y, m := total/12, total%12
	if m < 0 {
		m += 12
		y--
	}
	return YearMonth{Year: y, Month: m + 1}
}

func IterYearMonths(start, end YearMonth) []YearMonth {
	if !start.Less(end) && start != end {
		return nil
	}
	var out []YearMonth
	for cur := start; cur.Less(end) || cur == end; cur = ShiftYearMonth(cur, 1) {
		out = append(out, cur)
	}
	return out
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
