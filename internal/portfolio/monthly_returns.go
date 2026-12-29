package portfolio

import (
	"slices"
	"sort"
	"time"

	"github.com/shopspring/decimal"
)

type ReturnPoint struct {
	Date   time.Time
	TwrPct *decimal.Decimal
}

type YearlyReturnsRow struct {
	Year   int
	Months [12]*decimal.Decimal
	YTD    *decimal.Decimal
}

func ComputeMonthlyReturnsFromPoints(series []ReturnPoint) []YearlyReturnsRow {
	if len(series) == 0 {
		return []YearlyReturnsRow{}
	}

	ordered := make([]ReturnPoint, 0, len(series))
	for _, pt := range series {
		if pt.Date.IsZero() || pt.TwrPct == nil {
			continue
		}
		ordered = append(ordered, pt)
	}
	if len(ordered) == 0 {
		return []YearlyReturnsRow{}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Date.Before(ordered[j].Date)
	})

	type monthKey struct {
		year  int
		month int
	}

	monthEnd := make(map[monthKey]decimal.Decimal)
	var keys []monthKey
	for _, pt := range ordered {
		mk := monthKey{year: pt.Date.Year(), month: int(pt.Date.Month())}
		if _, exists := monthEnd[mk]; !exists {
			keys = append(keys, mk)
		}
		monthEnd[mk] = decOne.Add(pt.TwrPct.Div(decHundred))
	}

	rowByYear := make(map[int]*YearlyReturnsRow)
	var years []int
	prevIndex := decOne

	for _, mk := range keys {
		row, exists := rowByYear[mk.year]
		if !exists {
			row = &YearlyReturnsRow{Year: mk.year}
			rowByYear[mk.year] = row
			years = append(years, mk.year)
		}
		endIndex := monthEnd[mk]
		if prevIndex.GreaterThan(decZero) {
			ret := endIndex.Div(prevIndex).Sub(decOne).Mul(decHundred)
			q := quantizePct(ret)
			row.Months[mk.month-1] = &q
		}
		prevIndex = endIndex
	}

	slices.Sort(years)

	yearStart := decOne
	for _, y := range years {
		row := rowByYear[y]
		var lastIdx decimal.Decimal
		hasEnd := false
		for m := 12; m >= 1; m-- {
			if idx, ok := monthEnd[monthKey{year: y, month: m}]; ok {
				lastIdx = idx
				hasEnd = true
				break
			}
		}
		if hasEnd && yearStart.GreaterThan(decZero) {
			ret := lastIdx.Div(yearStart).Sub(decOne).Mul(decHundred)
			q := quantizePct(ret)
			row.YTD = &q
		}
		if hasEnd {
			yearStart = lastIdx
		}
	}

	rows := make([]YearlyReturnsRow, len(years))
	for i, y := range years {
		rows[len(years)-1-i] = *rowByYear[y]
	}
	return rows
}

func ComputeMonthlyReturns(series []PerformancePoint) []YearlyReturnsRow {
	if len(series) == 0 {
		return []YearlyReturnsRow{}
	}
	pts := make([]ReturnPoint, len(series))
	for i := range series {
		v := series[i].TwrPct
		pts[i] = ReturnPoint{Date: series[i].Date, TwrPct: &v}
	}
	return ComputeMonthlyReturnsFromPoints(pts)
}

func ComputeNetWorthMonthlyReturns(series []NetWorthHistoryPoint) []YearlyReturnsRow {
	if len(series) == 0 {
		return []YearlyReturnsRow{}
	}
	pts := make([]ReturnPoint, 0, len(series))
	for i := range series {
		if series[i].TwrPct == nil {
			continue
		}
		pts = append(pts, ReturnPoint{Date: series[i].Date, TwrPct: series[i].TwrPct})
	}
	return ComputeMonthlyReturnsFromPoints(pts)
}
