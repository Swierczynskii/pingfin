package web

import (
	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/portfolio"
)

type returnCellView struct {
	Label    string
	Class    string
	HasValue bool
}

type yearlyReturnsRowView struct {
	Year   int
	Months [12]returnCellView
	YTD    returnCellView
}

type monthlyReturnsView struct {
	HasRows  bool
	Rows     []yearlyReturnsRowView
	AriaKey  string
	TitleKey string
	NoteKey  string
}

func returnCellClass(v *decimal.Decimal) string {
	if v == nil {
		return "heatmap-cell--empty"
	}
	q := money.RoundHalfUp(*v, 2)
	if q.IsZero() {
		return "heatmap-cell--flat"
	}
	if q.GreaterThan(decimal.Zero) {
		switch {
		case q.GreaterThanOrEqual(decimal.NewFromInt(5)):
			return "heatmap-cell--pos-3"
		case q.GreaterThanOrEqual(decimal.NewFromInt(2)):
			return "heatmap-cell--pos-2"
		default:
			return "heatmap-cell--pos-1"
		}
	}
	abs := q.Abs()
	switch {
	case abs.GreaterThanOrEqual(decimal.NewFromInt(5)):
		return "heatmap-cell--neg-3"
	case abs.GreaterThanOrEqual(decimal.NewFromInt(2)):
		return "heatmap-cell--neg-2"
	default:
		return "heatmap-cell--neg-1"
	}
}

func invReturnCellClass(v *decimal.Decimal) string {
	return returnCellClass(v)
}

func returnCellViewFrom(v *decimal.Decimal) returnCellView {
	if v == nil {
		return returnCellView{
			Label: "-",
			Class: "heatmap-cell--empty",
		}
	}
	return returnCellView{
		Label:    invFormatPct(v, true),
		Class:    returnCellClass(v),
		HasValue: true,
	}
}

func monthlyReturnsViewFromRows(rows []portfolio.YearlyReturnsRow, ariaKey, titleKey, noteKey string) monthlyReturnsView {
	if len(rows) == 0 {
		return monthlyReturnsView{
			AriaKey:  ariaKey,
			TitleKey: titleKey,
			NoteKey:  noteKey,
		}
	}
	out := make([]yearlyReturnsRowView, len(rows))
	for i, r := range rows {
		var months [12]returnCellView
		for m := range 12 {
			months[m] = returnCellViewFrom(r.Months[m])
		}
		out[i] = yearlyReturnsRowView{
			Year:   r.Year,
			Months: months,
			YTD:    returnCellViewFrom(r.YTD),
		}
	}
	return monthlyReturnsView{
		HasRows:  true,
		Rows:     out,
		AriaKey:  ariaKey,
		TitleKey: titleKey,
		NoteKey:  noteKey,
	}
}

func invMonthlyReturnsViewFrom(series []portfolio.PerformancePoint) monthlyReturnsView {
	return monthlyReturnsViewFromRows(
		portfolio.ComputeMonthlyReturns(series),
		"investments.returns_aria",
		"investments.returns_title",
		"investments.returns_note",
	)
}

func dashMonthlyReturnsViewFrom(history []portfolio.NetWorthHistoryPoint) monthlyReturnsView {
	return monthlyReturnsViewFromRows(
		portfolio.ComputeNetWorthMonthlyReturns(history),
		"dashboard.returns_aria",
		"dashboard.returns_title",
		"dashboard.returns_note",
	)
}
