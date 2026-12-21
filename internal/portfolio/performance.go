package portfolio

import (
	"context"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/timeutil"
)

func rateFromFloat(rate float64) decimal.Decimal {
	d, err := decimal.NewFromString(strconv.FormatFloat(rate, 'f', 6, 64))
	if err != nil {
		return decZero
	}
	return quantizeRate(d)
}

func chainTWRStep(cumulative, priorValue, endValue, cashFlow decimal.Decimal) (decimal.Decimal, bool) {
	if priorValue.GreaterThan(decZero) {
		preCfVal := endValue.Sub(cashFlow)
		if preCfVal.GreaterThanOrEqual(decZero) {
			return cumulative.Mul(preCfVal.Div(priorValue)), true
		}
		return cumulative, false
	}
	if cashFlow.GreaterThan(decZero) && endValue.GreaterThan(decZero) {
		return cumulative.Mul(endValue.Div(cashFlow)), true
	}
	return cumulative, false
}

func cagrFromTWR(twr decimal.Decimal, firstDate, lastDate time.Time) *decimal.Decimal {
	if timeutil.DaysBetween(firstDate, lastDate) <= 0 {
		return nil
	}
	growth := decOne.Add(twr)
	if !growth.GreaterThan(decZero) {
		return nil
	}
	return CalculateCAGR(decOne, growth, firstDate, lastDate)
}

func CalculateXIRR(cashFlows []CashFlow, maxIterations int, tolerance float64) *decimal.Decimal {
	if maxIterations <= 0 {
		maxIterations = 100
	}
	if tolerance == 0 {
		tolerance = 1e-9
	}
	if len(cashFlows) < 2 {
		return nil
	}

	byDate := map[time.Time]float64{}
	var order []time.Time
	for _, cf := range cashFlows {
		val, _ := cf.Amount.Float64()
		if val == 0.0 {
			continue
		}
		d := dateOnly(cf.Date)
		if _, seen := byDate[d]; !seen {
			order = append(order, d)
		}
		byDate[d] += val
	}
	type datedAmount struct {
		date   time.Time
		years  float64
		amount float64
	}
	var cleaned []datedAmount
	for _, d := range order {
		if math.Abs(byDate[d]) > 1e-12 {
			cleaned = append(cleaned, datedAmount{date: d, amount: byDate[d]})
		}
	}
	if len(cleaned) < 2 {
		return nil
	}
	sort.Slice(cleaned, func(i, j int) bool { return cleaned[i].date.Before(cleaned[j].date) })

	hasPositive, hasNegative := false, false
	for _, c := range cleaned {
		if c.amount > 0 {
			hasPositive = true
		}
		if c.amount < 0 {
			hasNegative = true
		}
	}
	if !hasPositive || !hasNegative {
		return nil
	}
	d0 := cleaned[0].date
	if timeutil.DaysBetween(d0, cleaned[len(cleaned)-1].date) <= 0 {
		return nil
	}
	for i := range cleaned {
		cleaned[i].years = float64(timeutil.DaysBetween(d0, cleaned[i].date)) / 365.0
	}

	npv := func(rate float64) float64 {
		base := 1.0 + rate
		if base <= 0.0 {
			return math.Inf(1)
		}
		total := 0.0
		for _, c := range cleaned {
			total += c.amount / math.Pow(base, c.years)
		}
		return total
	}
	dNPV := func(rate float64) float64 {
		base := 1.0 + rate
		if base <= 0.0 {
			return 0.0
		}
		total := 0.0
		for _, c := range cleaned {
			if c.years != 0.0 {
				total -= c.years * c.amount / math.Pow(base, c.years+1.0)
			}
		}
		return total
	}

	rate := 0.1
	for range maxIterations {
		val := npv(rate)
		if math.Abs(val) < tolerance {
			if rate > -0.999999 && rate < 1000.0 {
				r := rateFromFloat(rate)
				return &r
			}
			break
		}
		deriv := dNPV(rate)
		if math.Abs(deriv) < 1e-14 {
			break
		}
		nextRate := rate - val/deriv
		if !(nextRate > -0.999999 && nextRate < 1000.0) {
			break
		}
		if math.Abs(nextRate-rate) < tolerance {
			r := rateFromFloat(nextRate)
			return &r
		}
		rate = nextRate
	}

	grid := []float64{-0.9999, -0.99, -0.9, -0.75, -0.5, -0.25, -0.1, 0.0, 0.05, 0.1, 0.2, 0.5, 1.0, 2.0, 5.0, 10.0, 50.0, 200.0}
	var bracket [2]float64
	found := false
	prevR := grid[0]
	prevVal := npv(prevR)
	for _, curR := range grid[1:] {
		curVal := npv(curR)
		if math.Abs(curVal) < tolerance {
			r := rateFromFloat(curR)
			return &r
		}
		if (prevVal > 0.0 && curVal < 0.0) || (prevVal < 0.0 && curVal > 0.0) {
			bracket = [2]float64{prevR, curR}
			found = true
			break
		}
		prevR = curR
		prevVal = curVal
	}
	if !found {
		return nil
	}

	low, high := bracket[0], bracket[1]
	fLow := npv(low)
	for range maxIterations * 2 {
		mid := (low + high) / 2.0
		fMid := npv(mid)
		if math.Abs(fMid) < tolerance || (high-low)/2.0 < tolerance {
			r := rateFromFloat(mid)
			return &r
		}
		if (fLow > 0.0 && fMid > 0.0) || (fLow < 0.0 && fMid < 0.0) {
			low = mid
			fLow = fMid
		} else {
			high = mid
		}
	}

	r := rateFromFloat((low + high) / 2.0)
	return &r
}

func CalculateCAGR(startValue, endValue decimal.Decimal, startDate, endDate time.Time) *decimal.Decimal {
	days := timeutil.DaysBetween(dateOnly(startDate), dateOnly(endDate))
	if days <= 0 || startValue.LessThanOrEqual(decZero) || endValue.LessThanOrEqual(decZero) {
		return nil
	}
	years := float64(days) / 365.0
	startF, _ := startValue.Float64()
	endF, _ := endValue.Float64()
	ratio := endF / startF
	if ratio <= 0.0 {
		return nil
	}
	cagr := math.Pow(ratio, 1.0/years) - 1.0
	r := rateFromFloat(cagr)
	return &r
}

func CalculateTWR(periods []TwrPeriod) *decimal.Decimal {
	if len(periods) == 0 {
		return nil
	}
	ordered := make([]TwrPeriod, len(periods))
	copy(ordered, periods)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Date.Before(ordered[j].Date) })

	cumulative := decOne
	priorValue := decZero
	hasActive := false
	for _, period := range ordered {
		var stepped bool
		cumulative, stepped = chainTWRStep(cumulative, priorValue, period.EndingValue, period.NetCashFlow)
		if stepped {
			hasActive = true
		}
		priorValue = period.EndingValue
	}
	if !hasActive {
		return nil
	}
	r := quantizeRate(cumulative.Sub(decOne))
	return &r
}

func GetPerformanceSeries(ctx context.Context, q *sqlcdb.Queries, opts ReportOptions) ([]PerformancePoint, error) {
	now := resolveNow(opts.Now)
	asOf := normalizeAsOfAt(opts.AsOfDate, now)
	wrapper := normalizeTaxWrapper(opts.TaxWrapper)
	d, err := loadReportData(ctx, q, asOf, now, opts.AccountID, wrapper)
	if err != nil {
		return nil, err
	}
	if len(d.txs) == 0 {
		return []PerformancePoint{}, nil
	}
	_, series, err := computeReportFromData(ctx, q, d, opts)
	if err != nil {
		return nil, err
	}
	if series == nil {
		series = []PerformancePoint{}
	}
	return series, nil
}
