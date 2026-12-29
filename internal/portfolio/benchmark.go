package portfolio

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/benchmarks"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

const (
	BenchmarkKeyNone = "none"
	BenchmarkKeyCPI  = "cpi"
)

type BenchmarkOption struct {
	Key      string
	Label    string
	Ticker   string
	LabelKey string
}

type BenchmarkPoint struct {
	Date  time.Time
	Value decimal.Decimal
}

type benchmarkPricePoint struct {
	Date     time.Time
	Price    decimal.Decimal
	Currency string
}

type cpiRateEntry struct {
	YearMonth string
	YoYBps    int64
}

func ListBenchmarkOptions(enabled []db.BenchmarkConfig) []BenchmarkOption {
	if enabled == nil {
		enabled = db.DefaultMarketDataSettings().EnabledBenchmarks
	}
	byKey := make(map[string]db.BenchmarkConfig, len(enabled))
	for _, cfg := range enabled {
		byKey[cfg.Key] = cfg
	}
	options := make([]BenchmarkOption, 0, len(enabled)+1)
	for _, def := range benchmarks.All() {
		if _, ok := byKey[def.Key]; !ok {
			continue
		}
		options = append(options, BenchmarkOption{
			Key:      def.Key,
			Label:    def.FallbackEN,
			Ticker:   def.Ticker,
			LabelKey: def.LabelKey,
		})
		delete(byKey, def.Key)
	}
	for _, cfg := range enabled {
		if _, ok := byKey[cfg.Key]; !ok {
			continue
		}
		options = append(options, BenchmarkOption{
			Key:    cfg.Key,
			Label:  cfg.Label,
			Ticker: cfg.Symbol,
		})
	}
	options = append(options, BenchmarkOption{
		Key:      BenchmarkKeyCPI,
		Label:    "Polish CPI",
		Ticker:   "CPI",
		LabelKey: "investments.benchmark_cpi",
	})
	return options
}

func resolveBenchmarkConfig(raw string, enabled []db.BenchmarkConfig) *db.BenchmarkConfig {
	for i := range enabled {
		if strings.EqualFold(enabled[i].Key, raw) {
			return &enabled[i]
		}
	}
	def, found := benchmarks.Lookup(raw)
	if !found {
		return nil
	}
	return &db.BenchmarkConfig{
		Key:      def.Key,
		Symbol:   def.YFinanceSymbol,
		Label:    def.FallbackEN,
		Currency: def.Currency,
	}
}

func ComputeBenchmarkSeries(ctx context.Context, q *sqlcdb.Queries, dates []time.Time, rawBenchmark, reportingCurrency string, enabled []db.BenchmarkConfig) ([]BenchmarkPoint, string, error) {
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

	cfg := resolveBenchmarkConfig(trimmed, enabled)
	if cfg == nil {
		return []BenchmarkPoint{}, "", nil
	}

	startStr := timeutil.FormatISODate(normalizedDates[0])
	endStr := timeutil.FormatISODate(normalizedDates[len(normalizedDates)-1])

	var seed *benchmarkPricePoint
	seedRow, err := q.GetLatestBenchmarkPriceAsOf(ctx, sqlcdb.GetLatestBenchmarkPriceAsOfParams{
		BenchmarkKey: cfg.Key,
		PriceDate:    startStr,
	})
	if err == nil {
		sd, parseErr := timeutil.ParseISODate(seedRow.PriceDate)
		if parseErr != nil {
			return nil, "", parseErr
		}
		seed = &benchmarkPricePoint{
			Date:     sd,
			Price:    money.ScaledIntToDecimal(seedRow.PriceMicros, money.ScaleMicros),
			Currency: seedRow.Currency,
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}

	rangeRows, err := q.ListBenchmarkPriceHistoryRange(ctx, sqlcdb.ListBenchmarkPriceHistoryRangeParams{
		BenchmarkKey: cfg.Key,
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
			Date:     pd,
			Price:    money.ScaledIntToDecimal(row.PriceMicros, money.ScaleMicros),
			Currency: row.Currency,
		})
	}

	convertedSeed, convertedPrices, available, err := convertBenchmarkPrices(ctx, q, cfg.Currency, reportingCurrency, normalizedDates[len(normalizedDates)-1], seed, prices)
	if err != nil {
		return nil, "", err
	}
	if !available {
		return []BenchmarkPoint{}, cfg.Key, nil
	}
	return AlignInstrumentBenchmarkSeries(normalizedDates, convertedSeed, convertedPrices), cfg.Key, nil
}

func convertBenchmarkPrices(ctx context.Context, q *sqlcdb.Queries, benchmarkCurrency, reportingCurrency string, asOf time.Time, seed *benchmarkPricePoint, prices []benchmarkPricePoint) (*benchmarkPricePoint, []benchmarkPricePoint, bool, error) {
	target := string(db.NormalizeReportingCurrency(reportingCurrency))
	currencyOf := func(p benchmarkPricePoint) string {
		if c := strings.ToUpper(strings.TrimSpace(p.Currency)); c != "" {
			return c
		}
		return strings.ToUpper(strings.TrimSpace(benchmarkCurrency))
	}
	needsFX := seed != nil && currencyOf(*seed) != target
	if !needsFX {
		for _, p := range prices {
			if currencyOf(p) != target {
				needsFX = true
				break
			}
		}
	}
	var fx *fxConverter
	if needsFX {
		var err error
		fx, err = loadFXConverter(ctx, q, asOf)
		if err != nil {
			return nil, nil, false, err
		}
	}
	convert := func(p benchmarkPricePoint) (benchmarkPricePoint, bool) {
		if src := currencyOf(p); src != target {
			converted := fx.convert(p.Price, src, target, dateOnly(p.Date), nil)
			if !converted.GreaterThan(decZero) && p.Price.GreaterThan(decZero) {
				return benchmarkPricePoint{}, false
			}
			p.Price = converted
		}
		p.Currency = target
		return p, true
	}
	var convertedSeed *benchmarkPricePoint
	if seed != nil {
		converted, ok := convert(*seed)
		if !ok {
			return nil, nil, false, nil
		}
		convertedSeed = &converted
	}
	convertedPrices := make([]benchmarkPricePoint, len(prices))
	for i, p := range prices {
		converted, ok := convert(p)
		if !ok {
			return nil, nil, false, nil
		}
		convertedPrices[i] = converted
	}
	return convertedSeed, convertedPrices, true, nil
}

func AlignInstrumentBenchmarkSeries(dates []time.Time, seed *benchmarkPricePoint, prices []benchmarkPricePoint) []BenchmarkPoint {
	if len(dates) == 0 {
		return []BenchmarkPoint{}
	}

	sortedPrices := make([]benchmarkPricePoint, len(prices))
	copy(sortedPrices, prices)
	sort.Slice(sortedPrices, func(i, j int) bool {
		return dateOnly(sortedPrices[i].Date).Before(dateOnly(sortedPrices[j].Date))
	})

	startDate := dateOnly(dates[0])
	var current *benchmarkPricePoint
	if seed != nil && seed.Price.GreaterThan(decZero) && !dateOnly(seed.Date).After(startDate) {
		copied := *seed
		current = &copied
	}
	idx := 0
	for idx < len(sortedPrices) && !dateOnly(sortedPrices[idx].Date).After(startDate) {
		if sortedPrices[idx].Price.GreaterThan(decZero) {
			p := sortedPrices[idx]
			current = &p
		}
		idx++
	}

	var basePrice decimal.Decimal
	hasStartPrice := current != nil && current.Price.GreaterThan(decZero)
	if hasStartPrice {
		basePrice = current.Price
	} else {
		for _, p := range sortedPrices[idx:] {
			if p.Price.GreaterThan(decZero) {
				basePrice = p.Price
				break
			}
		}
		if !basePrice.GreaterThan(decZero) {
			return []BenchmarkPoint{}
		}
	}

	out := make([]BenchmarkPoint, 0, len(dates))
	for _, d := range dates {
		curDate := dateOnly(d)
		for idx < len(sortedPrices) && !dateOnly(sortedPrices[idx].Date).After(curDate) {
			if sortedPrices[idx].Price.GreaterThan(decZero) {
				p := sortedPrices[idx]
				current = &p
			}
			idx++
		}
		if current == nil || current.Price.LessThanOrEqual(decZero) {
			out = append(out, BenchmarkPoint{Date: curDate, Value: quantizePct(decZero)})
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
	activeStarted := false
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
		if !hasStarted {
			hasStarted = true
			prevDate = curDate
			out = append(out, BenchmarkPoint{Date: curDate, Value: quantizePct(decZero)})
			if hasActive {
				activeStarted = true
			}
			continue
		}
		if !hasActive {
			out = append(out, BenchmarkPoint{Date: curDate, Value: quantizePct(decZero)})
			continue
		}
		if !activeStarted {
			activeStarted = true
			prevDate = curDate
			out = append(out, BenchmarkPoint{Date: curDate, Value: quantizePct(decZero)})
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
