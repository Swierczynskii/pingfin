package portfolio

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

const (
	BenchmarkKeyNone = "none"
	BenchmarkKeyCPI  = "cpi"
)

type BenchmarkOption struct {
	Key    string
	Label  string
	Ticker string
}

type BenchmarkPoint struct {
	Date  time.Time
	Value decimal.Decimal
}

type benchmarkPricePoint struct {
	Date  time.Time
	Price decimal.Decimal
}

type cpiRateEntry struct {
	YearMonth string
	YoYBps    int64
}

func ListBenchmarkOptions(ctx context.Context, q *sqlcdb.Queries) ([]BenchmarkOption, error) {
	instruments, err := q.ListInstrumentsWithMarketPrices(ctx)
	if err != nil {
		return nil, err
	}
	options := make([]BenchmarkOption, 0, len(instruments))
	for _, inst := range instruments {
		label := fmt.Sprintf("%s (%s)", inst.Ticker, inst.ExchangeMic)
		options = append(options, BenchmarkOption{
			Key:    fmt.Sprintf("instrument:%d", inst.ID),
			Label:  label,
			Ticker: inst.Ticker,
		})
	}
	return options, nil
}

func ComputeBenchmarkSeries(ctx context.Context, q *sqlcdb.Queries, dates []time.Time, rawBenchmark string) ([]BenchmarkPoint, string, error) {
	trimmed := strings.TrimSpace(rawBenchmark)
	if trimmed == "" || strings.EqualFold(trimmed, BenchmarkKeyNone) {
		return []BenchmarkPoint{}, "", nil
	}
	if len(dates) == 0 {
		return []BenchmarkPoint{}, "", nil
	}

	normalizedDates := make([]time.Time, len(dates))
	for i, d := range dates {
		normalizedDates[i] = dateOnly(d)
	}
	sort.Slice(normalizedDates, func(i, j int) bool { return normalizedDates[i].Before(normalizedDates[j]) })

	lower := strings.ToLower(trimmed)
	if lower == BenchmarkKeyCPI || lower == "polish_cpi" {
		rows, err := q.ListCpiMonthlyAsc(ctx)
		if err != nil {
			return nil, "", err
		}
		entries := make([]cpiRateEntry, 0, len(rows))
		for _, r := range rows {
			entries = append(entries, cpiRateEntry{
				YearMonth: r.YearMonth,
				YoYBps:    r.YoyBps,
			})
		}
		return AlignCPIBenchmarkSeries(normalizedDates, entries), BenchmarkKeyCPI, nil
	}

	instID, found, err := resolveBenchmarkInstrumentID(ctx, q, trimmed)
	if err != nil {
		return nil, "", err
	}
	if !found {
		return []BenchmarkPoint{}, "", nil
	}

	startStr := timeutil.FormatISODate(normalizedDates[0])
	endStr := timeutil.FormatISODate(normalizedDates[len(normalizedDates)-1])

	var seed *benchmarkPricePoint
	seedRow, err := q.GetLatestMarketPriceAsOfForInstrument(ctx, sqlcdb.GetLatestMarketPriceAsOfForInstrumentParams{
		InstrumentID: instID,
		PriceDate:    startStr,
	})
	if err == nil {
		sd, parseErr := timeutil.ParseISODate(seedRow.PriceDate)
		if parseErr != nil {
			return nil, "", parseErr
		}
		seed = &benchmarkPricePoint{
			Date:  sd,
			Price: money.ScaledIntToDecimal(seedRow.PriceMicros, money.ScaleMicros),
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}

	rangeRows, err := q.ListMarketPriceHistoryRangeForInstrument(ctx, sqlcdb.ListMarketPriceHistoryRangeForInstrumentParams{
		InstrumentID: instID,
		PriceDate:    startStr,
		PriceDate_2:  endStr,
	})
	if err != nil {
		return nil, "", err
	}
	prices := make([]benchmarkPricePoint, 0, len(rangeRows))
	for _, row := range rangeRows {
		pd, parseErr := timeutil.ParseISODate(row.PriceDate)
		if parseErr != nil {
			return nil, "", parseErr
		}
		prices = append(prices, benchmarkPricePoint{
			Date:  pd,
			Price: money.ScaledIntToDecimal(row.PriceMicros, money.ScaleMicros),
		})
	}

	resolvedKey := fmt.Sprintf("instrument:%d", instID)
	return AlignInstrumentBenchmarkSeries(normalizedDates, seed, prices), resolvedKey, nil
}

func resolveBenchmarkInstrumentID(ctx context.Context, q *sqlcdb.Queries, raw string) (int64, bool, error) {
	if strings.HasPrefix(strings.ToLower(raw), "instrument:") {
		idPart := strings.TrimSpace(raw[len("instrument:"):])
		id, err := strconv.ParseInt(idPart, 10, 64)
		if err != nil || id <= 0 {
			return 0, false, nil
		}
		instruments, err := q.ListInstrumentsWithMarketPrices(ctx)
		if err != nil {
			return 0, false, err
		}
		for _, inst := range instruments {
			if inst.ID == id {
				return inst.ID, true, nil
			}
		}
		return 0, false, nil
	}

	if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
		instruments, err := q.ListInstrumentsWithMarketPrices(ctx)
		if err != nil {
			return 0, false, err
		}
		for _, inst := range instruments {
			if inst.ID == id {
				return inst.ID, true, nil
			}
		}
		return 0, false, nil
	}

	instruments, err := q.ListInstrumentsWithMarketPrices(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, inst := range instruments {
		if strings.EqualFold(inst.Ticker, raw) {
			return inst.ID, true, nil
		}
	}
	return 0, false, nil
}

func AlignInstrumentBenchmarkSeries(dates []time.Time, seed *benchmarkPricePoint, prices []benchmarkPricePoint) []BenchmarkPoint {
	if len(dates) == 0 {
		return []BenchmarkPoint{}
	}
	out := make([]BenchmarkPoint, 0, len(dates))
	var current *benchmarkPricePoint
	if seed != nil && seed.Price.GreaterThan(decZero) {
		current = seed
	}
	var basePrice decimal.Decimal
	hasBase := false
	idx := 0

	for _, d := range dates {
		curDate := dateOnly(d)
		for idx < len(prices) && !dateOnly(prices[idx].Date).After(curDate) {
			if prices[idx].Price.GreaterThan(decZero) {
				p := prices[idx]
				current = &p
			}
			idx++
		}
		if current == nil || current.Price.LessThanOrEqual(decZero) {
			continue
		}
		if !hasBase {
			basePrice = current.Price
			hasBase = true
			out = append(out, BenchmarkPoint{
				Date:  curDate,
				Value: quantizePct(decZero),
			})
			continue
		}
		pct := current.Price.Div(basePrice).Sub(decOne).Mul(decHundred)
		out = append(out, BenchmarkPoint{
			Date:  curDate,
			Value: quantizePct(pct),
		})
	}
	return out
}

func AlignCPIBenchmarkSeries(dates []time.Time, entries []cpiRateEntry) []BenchmarkPoint {
	if len(dates) == 0 || len(entries) == 0 {
		return []BenchmarkPoint{}
	}

	sortedEntries := make([]cpiRateEntry, len(entries))
	copy(sortedEntries, entries)
	sort.Slice(sortedEntries, func(i, j int) bool {
		return sortedEntries[i].YearMonth < sortedEntries[j].YearMonth
	})

	out := make([]BenchmarkPoint, 0, len(dates))
	idx := 0
	var activeBps int64
	hasActive := false
	index := 1.0
	var prevDate time.Time
	hasStarted := false

	for _, d := range dates {
		curDate := dateOnly(d)
		ym := curDate.Format("2006-01")
		for idx < len(sortedEntries) && sortedEntries[idx].YearMonth <= ym {
			activeBps = sortedEntries[idx].YoYBps
			hasActive = true
			idx++
		}
		if !hasActive {
			continue
		}
		if !hasStarted {
			hasStarted = true
			prevDate = curDate
			out = append(out, BenchmarkPoint{
				Date:  curDate,
				Value: quantizePct(decZero),
			})
			continue
		}

		days := float64(timeutil.DaysBetween(prevDate, curDate))
		if days > 0 {
			annualRate := float64(activeBps) / 10000.0
			base := 1.0 + annualRate
			if base <= 0.0001 {
				base = 0.0001
			}
			index *= math.Pow(base, days/365.0)
			prevDate = curDate
		}
		pctFloat := (index - 1.0) * 100.0
		pctDec := decimal.NewFromFloat(pctFloat)
		out = append(out, BenchmarkPoint{
			Date:  curDate,
			Value: quantizePct(pctDec),
		})
	}
	return out
}
