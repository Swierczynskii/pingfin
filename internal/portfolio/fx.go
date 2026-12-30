package portfolio

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

type fxConverter struct {
	rates             map[string]fxSeries
	latestFXDate      *time.Time
	missingCurrencies map[string]bool
}

type fxSeries struct {
	dates  []time.Time
	values []decimal.Decimal
}

func newFXConverter(rates map[string]fxSeries, latest *time.Time) *fxConverter {
	return &fxConverter{rates: rates, latestFXDate: latest, missingCurrencies: map[string]bool{}}
}

func (fx *fxConverter) plnPerUnit(currency string, asOf time.Time, txRate *decimal.Decimal) *decimal.Decimal {
	if currency == "PLN" {
		v := decOne
		return &v
	}
	entry, ok := fx.rates[currency]
	if ok {
		idx := timeutil.BisectRight(entry.dates, asOf)
		if idx >= 0 {
			v := entry.values[idx]
			return &v
		}
		if txRate != nil && txRate.GreaterThan(decZero) {
			return txRate
		}
		if len(entry.values) > 0 {
			v := entry.values[0]
			return &v
		}
	}
	if txRate != nil && txRate.GreaterThan(decZero) {
		return txRate
	}
	fx.missingCurrencies[currency] = true
	return nil
}

func (fx *fxConverter) convert(amount decimal.Decimal, srcCurrency, dstCurrency string, asOf time.Time, txRate *decimal.Decimal) decimal.Decimal {
	if amount.IsZero() || srcCurrency == dstCurrency {
		return amount
	}
	srcToPLN := fx.plnPerUnit(srcCurrency, asOf, txRate)
	dstToPLN := fx.plnPerUnit(dstCurrency, asOf, nil)
	if srcToPLN == nil || dstToPLN == nil || dstToPLN.IsZero() {
		return decZero
	}
	return amount.Mul(*srcToPLN).Div(*dstToPLN)
}

func (fx *fxConverter) missingSorted() []string {
	if len(fx.missingCurrencies) == 0 {
		return []string{}
	}
	return slices.Sorted(maps.Keys(fx.missingCurrencies))
}

type fxRateRecord struct {
	currency string
	rateDate string
	rateE6   int64
}

func earliestFXDate(ctx context.Context, q *sqlcdb.Queries) (time.Time, error) {
	var earliest time.Time
	lookups := []func(context.Context) (string, error){
		q.GetMinTransactionTradeDate,
		q.GetMinCashBalanceDate,
		q.GetMinBondPurchaseDate,
	}
	for _, lookup := range lookups {
		raw, err := lookup(ctx)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return time.Time{}, fmt.Errorf("earliest fx date: %w", err)
		}
		d, err := parseDate(raw)
		if err != nil {
			return time.Time{}, err
		}
		if earliest.IsZero() || d.Before(earliest) {
			earliest = d
		}
	}
	return earliest, nil
}

func buildFXConverter(rows []fxRateRecord) (*fxConverter, error) {
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.currency]++
	}
	rates := make(map[string]fxSeries, len(counts))
	for ccy, n := range counts {
		rates[ccy] = fxSeries{dates: make([]time.Time, n), values: make([]decimal.Decimal, n)}
	}
	cursor := make(map[string]int, len(counts))
	var latest *time.Time
	for _, r := range rows {
		d, err := parseDate(r.rateDate)
		if err != nil {
			return nil, err
		}
		s := rates[r.currency]
		i := cursor[r.currency]
		s.dates[i] = d
		s.values[i] = money.ScaledIntToDecimal(r.rateE6, money.ScaleE6)
		cursor[r.currency] = i + 1
		if latest == nil || d.After(*latest) {
			dd := d
			latest = &dd
		}
	}
	return newFXConverter(rates, latest), nil
}

func loadFXConverter(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) (*fxConverter, error) {
	asOfStr := timeutil.FormatISODate(asOf)
	fromDate, err := earliestFXDate(ctx, q)
	if err != nil {
		return nil, err
	}
	if fromDate.IsZero() {
		rows, err := q.ListFxRatesUpTo(ctx, asOfStr)
		if err != nil {
			return nil, fmt.Errorf("list fx rates: %w", err)
		}
		records := make([]fxRateRecord, len(rows))
		for i, r := range rows {
			records[i] = fxRateRecord{currency: r.Currency, rateDate: r.RateDate, rateE6: r.RateE6}
		}
		return buildFXConverter(records)
	}
	refFrom := asOf.AddDate(0, 0, -30)
	if fromDate.After(refFrom) {
		fromDate = refFrom
	}
	fromStr := timeutil.FormatISODate(fromDate)
	seeds, err := q.ListLatestFxRatesAsOf(ctx, fromStr)
	if err != nil {
		return nil, fmt.Errorf("list latest fx rates: %w", err)
	}
	rangeRows, err := q.ListFxRatesRange(ctx, sqlcdb.ListFxRatesRangeParams{RateDate: fromStr, RateDate_2: asOfStr})
	if err != nil {
		return nil, fmt.Errorf("list fx rates range: %w", err)
	}
	records := make([]fxRateRecord, 0, len(seeds)+len(rangeRows))
	for _, r := range seeds {
		records = append(records, fxRateRecord{currency: r.Currency, rateDate: r.RateDate, rateE6: r.RateE6})
	}
	for _, r := range rangeRows {
		records = append(records, fxRateRecord{currency: r.Currency, rateDate: r.RateDate, rateE6: r.RateE6})
	}
	return buildFXConverter(records)
}
