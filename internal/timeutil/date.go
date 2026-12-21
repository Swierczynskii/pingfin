package timeutil

import (
	"context"
	"fmt"
	"sort"
	"time"
)

const (
	DateLayout         = "2006-01-02"
	TimestampUTCLayout = "2006-01-02T15:04:05Z"
)

var daysInMonthTable = [...]int{0, 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

func Date(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func DateOnly(t time.Time) time.Time {
	if t.Location() == time.UTC {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	u := t.UTC()
	y, m, d := u.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func ParseISODate(s string) (time.Time, error) {
	if len(s) != 10 {
		return time.Time{}, fmt.Errorf("invalid date %q", s)
	}
	t, err := time.Parse(DateLayout, s)
	if err != nil || t.Format(DateLayout) != s {
		return time.Time{}, fmt.Errorf("invalid date %q", s)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), nil
}

func ValidISODate(s string) bool {
	_, err := ParseISODate(s)
	return err == nil
}

func FormatISODate(t time.Time) string {
	return DateOnly(t).Format(DateLayout)
}

func UTCNowISO(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return now.UTC().Format(TimestampUTCLayout)
}

func TodayUTCDate(now time.Time) time.Time {
	if now.IsZero() {
		now = time.Now()
	}
	return DateOnly(now)
}

func IsLeapYear(y int) bool {
	return (y%4 == 0 && y%100 != 0) || y%400 == 0
}

func DaysInMonth(y int, m time.Month) int {
	if m == time.February && IsLeapYear(y) {
		return 29
	}
	return daysInMonthTable[m]
}

func AddMonths(t time.Time, months int) time.Time {
	y, m, d := t.Date()
	total := y*12 + int(m-1) + months
	ny := total / 12
	nm := total % 12
	if nm < 0 {
		nm += 12
		ny--
	}
	newMonth := time.Month(nm + 1)
	maxDay := DaysInMonth(ny, newMonth)
	if d > maxDay {
		d = maxDay
	}
	return Date(ny, newMonth, d)
}

func AddYears(t time.Time, years int) time.Time {
	return AddMonths(t, years*12)
}

func DaysBetween(start, end time.Time) int {
	return int(DateOnly(end).Sub(DateOnly(start)).Hours() / 24)
}

func MaxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func MinTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func BisectRight(dates []time.Time, target time.Time) int {
	return sort.Search(len(dates), func(i int) bool {
		return dates[i].After(target)
	}) - 1
}

func SleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
