package portfolio

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/testdb"
)

const (
	benchInstruments = 60
	benchTradingDays = 1250
)

type benchPriceFixture struct {
	mgr      *db.DBManager
	q        *sqlcdb.Queries
	instIDs  []int64
	fromDate time.Time
	asOf     time.Time
}

func setupPriceHistoryBenchDB(b *testing.B) benchPriceFixture {
	b.Helper()
	ctx := context.Background()
	dbPath, err := testdb.CreateIn(ctx, b.TempDir())
	if err != nil {
		b.Fatalf("seed db: %v", err)
	}
	mgr, err := db.Open(dbPath)
	if err != nil {
		b.Fatalf("open db: %v", err)
	}
	b.Cleanup(func() { _ = mgr.Close() })

	tx, err := mgr.DB().BeginTx(ctx, nil)
	if err != nil {
		b.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	instIDs := make([]int64, 0, benchInstruments)
	for i := 1; i <= benchInstruments; i++ {
		var id int64
		ticker := fmt.Sprintf("BCH%03d", i)
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency, preferred_provider)
			VALUES ('XWAR', ?, ?, 'EQUITY', 'PLN', 'YFINANCE')
			RETURNING id`, ticker, ticker).Scan(&id); err != nil {
			b.Fatalf("insert instrument %d: %v", i, err)
		}
		instIDs = append(instIDs, id)
	}

	start := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	dates := make([]string, 0, benchTradingDays)
	cur := start
	for len(dates) < benchTradingDays {
		if cur.Weekday() != time.Saturday && cur.Weekday() != time.Sunday {
			dates = append(dates, cur.Format("2006-01-02"))
		}
		cur = cur.AddDate(0, 0, 1)
	}
	fromDate, err := parseDate(dates[100])
	if err != nil {
		b.Fatalf("parse fromDate: %v", err)
	}
	asOf, err := parseDate(dates[len(dates)-1])
	if err != nil {
		b.Fatalf("parse asOf: %v", err)
	}

	mktStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source)
		VALUES (?, ?, ?, 'PLN', 'YFINANCE')`)
	if err != nil {
		b.Fatalf("prepare market_prices: %v", err)
	}
	defer func() { _ = mktStmt.Close() }()

	manStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO manual_prices (instrument_id, price_date, price_micros, currency)
		VALUES (?, ?, ?, 'PLN')`)
	if err != nil {
		b.Fatalf("prepare manual_prices: %v", err)
	}
	defer func() { _ = manStmt.Close() }()

	for idx, id := range instIDs {
		base := int64(10_000_000 + idx*250_000)
		for dIdx, dStr := range dates {
			if _, err := mktStmt.ExecContext(ctx, id, dStr, base+int64(dIdx)*1000); err != nil {
				b.Fatalf("insert market price: %v", err)
			}
			if idx%10 == 0 && dIdx%60 == 0 {
				if _, err := manStmt.ExecContext(ctx, id, dStr, base+int64(dIdx)*1000+500); err != nil {
					b.Fatalf("insert manual price: %v", err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		b.Fatalf("commit fixture: %v", err)
	}
	if _, err := mgr.DB().ExecContext(ctx, "ANALYZE"); err != nil {
		b.Fatalf("analyze: %v", err)
	}

	return benchPriceFixture{
		mgr:      mgr,
		q:        sqlcdb.New(mgr.DB()),
		instIDs:  instIDs,
		fromDate: fromDate,
		asOf:     asOf,
	}
}

func loadPriceHistoryBatchedJsonEach(ctx context.Context, handle *sql.DB, instrumentIDs []int64, fromDate, asOf time.Time, includeLatest bool) (map[int64]priceHistory, map[int64]EffectivePriceRecord, error) {
	out := make(map[int64]priceHistory, len(instrumentIDs))
	var latestOut map[int64]EffectivePriceRecord
	if includeLatest {
		latestOut = make(map[int64]EffectivePriceRecord, len(instrumentIDs))
	}
	if len(instrumentIDs) == 0 {
		return out, latestOut, nil
	}
	idsJSON, err := json.Marshal(instrumentIDs)
	if err != nil {
		return nil, nil, err
	}
	idsArg := string(idsJSON)
	fromStr := fromDate.Format("2006-01-02")
	asOfStr := asOf.Format("2006-01-02")

	type seedRow struct {
		date     string
		micros   int64
		currency string
		source   string
		isManual bool
		ok       bool
	}
	seeds := make(map[int64]seedRow, len(instrumentIDs))

	mktSeedRows, err := handle.QueryContext(ctx, `
		SELECT mp.instrument_id, mp.price_date, mp.close_micros, mp.currency, mp.source
		FROM json_each(?) j
		JOIN market_prices mp
		  ON mp.instrument_id = CAST(j.value AS INTEGER)
		 AND mp.price_date = (
		     SELECT mp2.price_date
		     FROM market_prices mp2
		     WHERE mp2.instrument_id = CAST(j.value AS INTEGER) AND mp2.price_date <= ?
		     ORDER BY mp2.price_date DESC
		     LIMIT 1
		 )`, idsArg, fromStr)
	if err != nil {
		return nil, nil, err
	}
	for mktSeedRows.Next() {
		var id, micros int64
		var dStr, ccy, src string
		if err := mktSeedRows.Scan(&id, &dStr, &micros, &ccy, &src); err != nil {
			_ = mktSeedRows.Close()
			return nil, nil, err
		}
		seeds[id] = seedRow{date: dStr, micros: micros, currency: ccy, source: src, isManual: false, ok: true}
	}
	if err := mktSeedRows.Err(); err != nil {
		_ = mktSeedRows.Close()
		return nil, nil, err
	}
	_ = mktSeedRows.Close()

	manSeedRows, err := handle.QueryContext(ctx, `
		SELECT mp.instrument_id, mp.price_date, mp.price_micros, mp.currency
		FROM json_each(?) j
		JOIN manual_prices mp
		  ON mp.instrument_id = CAST(j.value AS INTEGER)
		 AND mp.price_date = (
		     SELECT mp2.price_date
		     FROM manual_prices mp2
		     WHERE mp2.instrument_id = CAST(j.value AS INTEGER) AND mp2.price_date <= ?
		     ORDER BY mp2.price_date DESC
		     LIMIT 1
		 )`, idsArg, fromStr)
	if err != nil {
		return nil, nil, err
	}
	for manSeedRows.Next() {
		var id, micros int64
		var dStr, ccy string
		if err := manSeedRows.Scan(&id, &dStr, &micros, &ccy); err != nil {
			_ = manSeedRows.Close()
			return nil, nil, err
		}
		if prev, exists := seeds[id]; !exists || dStr >= prev.date {
			seeds[id] = seedRow{date: dStr, micros: micros, currency: ccy, source: string(PriceSourceManual), isManual: true, ok: true}
		}
	}
	if err := manSeedRows.Err(); err != nil {
		_ = manSeedRows.Close()
		return nil, nil, err
	}
	_ = manSeedRows.Close()

	type rangeRow struct {
		date     string
		micros   int64
		currency string
	}
	marketByInst := make(map[int64][]rangeRow, len(instrumentIDs))
	mktRows, err := handle.QueryContext(ctx, `
		SELECT mp.instrument_id, mp.price_date, mp.close_micros, mp.currency
		FROM json_each(?) j
		CROSS JOIN market_prices mp
		  ON mp.instrument_id = CAST(j.value AS INTEGER)
		 AND mp.price_date > ?
		 AND mp.price_date <= ?`, idsArg, fromStr, asOfStr)
	if err != nil {
		return nil, nil, err
	}
	for mktRows.Next() {
		var id, micros int64
		var dStr, ccy string
		if err := mktRows.Scan(&id, &dStr, &micros, &ccy); err != nil {
			_ = mktRows.Close()
			return nil, nil, err
		}
		marketByInst[id] = append(marketByInst[id], rangeRow{date: dStr, micros: micros, currency: ccy})
	}
	if err := mktRows.Err(); err != nil {
		_ = mktRows.Close()
		return nil, nil, err
	}
	_ = mktRows.Close()

	manualByInst := make(map[int64][]rangeRow, len(instrumentIDs))
	manRows, err := handle.QueryContext(ctx, `
		SELECT mp.instrument_id, mp.price_date, mp.price_micros, mp.currency
		FROM json_each(?) j
		CROSS JOIN manual_prices mp
		  ON mp.instrument_id = CAST(j.value AS INTEGER)
		 AND mp.price_date > ?
		 AND mp.price_date <= ?`, idsArg, fromStr, asOfStr)
	if err != nil {
		return nil, nil, err
	}
	for manRows.Next() {
		var id, micros int64
		var dStr, ccy string
		if err := manRows.Scan(&id, &dStr, &micros, &ccy); err != nil {
			_ = manRows.Close()
			return nil, nil, err
		}
		manualByInst[id] = append(manualByInst[id], rangeRow{date: dStr, micros: micros, currency: ccy})
	}
	if err := manRows.Err(); err != nil {
		_ = manRows.Close()
		return nil, nil, err
	}
	_ = manRows.Close()

	type tailLookup struct {
		id   int64
		date string
	}
	var needSource []tailLookup

	for _, id := range instrumentIDs {
		seed := seeds[id]
		market := marketByInst[id]
		manual := manualByInst[id]
		n := len(market) + len(manual)
		if seed.ok {
			n++
		}
		if n == 0 {
			continue
		}
		h := priceHistory{dates: make([]time.Time, 0, n), vals: make([]pricePoint, 0, n)}
		var tailDate time.Time
		var tailDateStr string
		var tailPoint pricePoint
		var tailIsManual bool
		var tailFromSeed bool
		if seed.ok {
			d, err := parseDate(seed.date)
			if err != nil {
				return nil, nil, err
			}
			pt := pricePoint{price: money.ScaledIntToDecimal(seed.micros, money.ScaleMicros), currency: seed.currency}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, pt)
			tailDate, tailDateStr, tailPoint, tailIsManual, tailFromSeed = d, seed.date, pt, seed.isManual, true
		}
		mi, ni := 0, 0
		for mi < len(market) || ni < len(manual) {
			var rDate, ccy string
			var micros int64
			var isManual bool
			switch {
			case ni < len(manual) && (mi >= len(market) || manual[ni].date < market[mi].date):
				rDate, micros, ccy, isManual = manual[ni].date, manual[ni].micros, manual[ni].currency, true
				ni++
			case mi < len(market) && ni < len(manual) && manual[ni].date == market[mi].date:
				rDate, micros, ccy, isManual = manual[ni].date, manual[ni].micros, manual[ni].currency, true
				mi++
				ni++
			default:
				rDate, micros, ccy, isManual = market[mi].date, market[mi].micros, market[mi].currency, false
				mi++
			}
			d, err := parseDate(rDate)
			if err != nil {
				return nil, nil, err
			}
			pt := pricePoint{price: money.ScaledIntToDecimal(micros, money.ScaleMicros), currency: ccy}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, pt)
			tailDate, tailDateStr, tailPoint, tailIsManual, tailFromSeed = d, rDate, pt, isManual, false
		}
		out[id] = h
		if includeLatest {
			src := string(PriceSourceManual)
			if !tailIsManual {
				if tailFromSeed {
					src = seed.source
				} else {
					src = ""
					needSource = append(needSource, tailLookup{id: id, date: tailDateStr})
				}
			}
			latestOut[id] = EffectivePriceRecord{
				InstrumentID: id,
				PriceDate:    tailDate,
				Price:        tailPoint.price,
				Currency:     tailPoint.currency,
				Source:       src,
				IsManual:     tailIsManual,
			}
		}
	}

	if includeLatest && len(needSource) > 0 {
		pairsJSON, err := json.Marshal(needSource)
		if err != nil {
			return nil, nil, err
		}
		srcRows, err := handle.QueryContext(ctx, `
			SELECT mp.instrument_id, mp.source
			FROM json_each(?) j
			JOIN market_prices mp
			  ON mp.instrument_id = json_extract(j.value, '$.id')
			 AND mp.price_date = json_extract(j.value, '$.date')`, string(pairsJSON))
		if err != nil {
			return nil, nil, err
		}
		for srcRows.Next() {
			var id int64
			var src string
			if err := srcRows.Scan(&id, &src); err != nil {
				_ = srcRows.Close()
				return nil, nil, err
			}
			rec := latestOut[id]
			rec.Source = src
			latestOut[id] = rec
		}
		if err := srcRows.Err(); err != nil {
			_ = srcRows.Close()
			return nil, nil, err
		}
		_ = srcRows.Close()
	}

	return out, latestOut, nil
}

func loadPriceHistoryPerInstrumentWithLatest(ctx context.Context, q *sqlcdb.Queries, handle *sql.DB, instrumentIDs []int64, fromDate, asOf time.Time) (map[int64]priceHistory, map[int64]EffectivePriceRecord, error) {
	out := make(map[int64]priceHistory, len(instrumentIDs))
	latestOut := make(map[int64]EffectivePriceRecord, len(instrumentIDs))
	if len(instrumentIDs) == 0 {
		return out, latestOut, nil
	}
	fromStr := fromDate.Format("2006-01-02")
	asOfStr := asOf.Format("2006-01-02")
	for _, id := range instrumentIDs {
		var seedDate string
		var seedPoint pricePoint
		var seedIsManual bool
		seedMarket, errM := q.GetLatestMarketPriceAsOfForInstrument(ctx, sqlcdb.GetLatestMarketPriceAsOfForInstrumentParams{InstrumentID: id, PriceDate: fromStr})
		if errM != nil && !errors.Is(errM, sql.ErrNoRows) {
			return nil, nil, errM
		}
		seedManual, errMn := q.GetLatestManualPriceAsOfForInstrument(ctx, sqlcdb.GetLatestManualPriceAsOfForInstrumentParams{InstrumentID: id, PriceDate: fromStr})
		if errMn != nil && !errors.Is(errMn, sql.ErrNoRows) {
			return nil, nil, errMn
		}
		switch {
		case errMn == nil && (errM != nil || seedManual.PriceDate >= seedMarket.PriceDate):
			seedDate = seedManual.PriceDate
			seedPoint = pricePoint{price: money.ScaledIntToDecimal(seedManual.PriceMicros, money.ScaleMicros), currency: seedManual.Currency}
			seedIsManual = true
		case errM == nil:
			seedDate = seedMarket.PriceDate
			seedPoint = pricePoint{price: money.ScaledIntToDecimal(seedMarket.PriceMicros, money.ScaleMicros), currency: seedMarket.Currency}
			seedIsManual = false
		}
		hasSeed := seedDate != ""
		market, err := q.ListMarketPriceHistoryRangeForInstrument(ctx, sqlcdb.ListMarketPriceHistoryRangeForInstrumentParams{
			InstrumentID: id, PriceDate: fromStr, PriceDate_2: asOfStr,
		})
		if err != nil {
			return nil, nil, err
		}
		manual, err := q.ListManualPriceHistoryRangeForInstrument(ctx, sqlcdb.ListManualPriceHistoryRangeForInstrumentParams{
			InstrumentID: id, PriceDate: fromStr, PriceDate_2: asOfStr,
		})
		if err != nil {
			return nil, nil, err
		}
		n := len(market) + len(manual)
		if hasSeed {
			n++
		}
		h := priceHistory{dates: make([]time.Time, 0, n), vals: make([]pricePoint, 0, n)}
		var tailDate time.Time
		var tailDateStr string
		var tailPoint pricePoint
		var tailIsManual bool
		if hasSeed {
			d, err := parseDate(seedDate)
			if err != nil {
				return nil, nil, err
			}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, seedPoint)
			tailDate, tailDateStr, tailPoint, tailIsManual = d, seedDate, seedPoint, seedIsManual
		}
		mi, ni := 0, 0
		for mi < len(market) || ni < len(manual) {
			var rDate, ccy string
			var micros int64
			var isManual bool
			switch {
			case ni < len(manual) && (mi >= len(market) || manual[ni].PriceDate < market[mi].PriceDate):
				rDate, micros, ccy, isManual = manual[ni].PriceDate, manual[ni].PriceMicros, manual[ni].Currency, true
				ni++
			case mi < len(market) && ni < len(manual) && manual[ni].PriceDate == market[mi].PriceDate:
				rDate, micros, ccy, isManual = manual[ni].PriceDate, manual[ni].PriceMicros, manual[ni].Currency, true
				mi++
				ni++
			default:
				rDate, micros, ccy, isManual = market[mi].PriceDate, market[mi].PriceMicros, market[mi].Currency, false
				mi++
			}
			d, err := parseDate(rDate)
			if err != nil {
				return nil, nil, err
			}
			pt := pricePoint{price: money.ScaledIntToDecimal(micros, money.ScaleMicros), currency: ccy}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, pt)
			tailDate, tailDateStr, tailPoint, tailIsManual = d, rDate, pt, isManual
		}
		if len(h.dates) > 0 {
			out[id] = h
			src := string(PriceSourceManual)
			if !tailIsManual {
				if err := handle.QueryRowContext(ctx, `SELECT source FROM market_prices WHERE instrument_id = ? AND price_date = ?`, id, tailDateStr).Scan(&src); err != nil {
					return nil, nil, err
				}
			}
			latestOut[id] = EffectivePriceRecord{
				InstrumentID: id,
				PriceDate:    tailDate,
				Price:        tailPoint.price,
				Currency:     tailPoint.currency,
				Source:       src,
				IsManual:     tailIsManual,
			}
		}
	}
	return out, latestOut, nil
}

func loadPriceHistoryPerInstrumentBaseline(ctx context.Context, q *sqlcdb.Queries, instrumentIDs []int64, fromDate, asOf time.Time) (map[int64]priceHistory, error) {
	out := make(map[int64]priceHistory, len(instrumentIDs))
	if len(instrumentIDs) == 0 {
		return out, nil
	}
	fromStr := fromDate.Format("2006-01-02")
	asOfStr := asOf.Format("2006-01-02")
	for _, id := range instrumentIDs {
		var seedDate string
		var seedPoint pricePoint
		seedMarket, errM := q.GetLatestMarketPriceAsOfForInstrument(ctx, sqlcdb.GetLatestMarketPriceAsOfForInstrumentParams{InstrumentID: id, PriceDate: fromStr})
		if errM != nil && !errors.Is(errM, sql.ErrNoRows) {
			return nil, errM
		}
		seedManual, errMn := q.GetLatestManualPriceAsOfForInstrument(ctx, sqlcdb.GetLatestManualPriceAsOfForInstrumentParams{InstrumentID: id, PriceDate: fromStr})
		if errMn != nil && !errors.Is(errMn, sql.ErrNoRows) {
			return nil, errMn
		}
		switch {
		case errMn == nil && (errM != nil || seedManual.PriceDate >= seedMarket.PriceDate):
			seedDate = seedManual.PriceDate
			seedPoint = pricePoint{price: money.ScaledIntToDecimal(seedManual.PriceMicros, money.ScaleMicros), currency: seedManual.Currency}
		case errM == nil:
			seedDate = seedMarket.PriceDate
			seedPoint = pricePoint{price: money.ScaledIntToDecimal(seedMarket.PriceMicros, money.ScaleMicros), currency: seedMarket.Currency}
		}
		hasSeed := seedDate != ""
		market, err := q.ListMarketPriceHistoryRangeForInstrument(ctx, sqlcdb.ListMarketPriceHistoryRangeForInstrumentParams{
			InstrumentID: id, PriceDate: fromStr, PriceDate_2: asOfStr,
		})
		if err != nil {
			return nil, err
		}
		manual, err := q.ListManualPriceHistoryRangeForInstrument(ctx, sqlcdb.ListManualPriceHistoryRangeForInstrumentParams{
			InstrumentID: id, PriceDate: fromStr, PriceDate_2: asOfStr,
		})
		if err != nil {
			return nil, err
		}
		n := len(market) + len(manual)
		if hasSeed {
			n++
		}
		h := priceHistory{dates: make([]time.Time, 0, n), vals: make([]pricePoint, 0, n)}
		if hasSeed {
			d, err := parseDate(seedDate)
			if err != nil {
				return nil, err
			}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, seedPoint)
		}
		mi, ni := 0, 0
		for mi < len(market) || ni < len(manual) {
			var rDate, ccy string
			var micros int64
			switch {
			case ni < len(manual) && (mi >= len(market) || manual[ni].PriceDate < market[mi].PriceDate):
				rDate, micros, ccy = manual[ni].PriceDate, manual[ni].PriceMicros, manual[ni].Currency
				ni++
			case mi < len(market) && ni < len(manual) && manual[ni].PriceDate == market[mi].PriceDate:
				rDate, micros, ccy = manual[ni].PriceDate, manual[ni].PriceMicros, manual[ni].Currency
				mi++
				ni++
			default:
				rDate, micros, ccy = market[mi].PriceDate, market[mi].PriceMicros, market[mi].Currency
				mi++
			}
			d, err := parseDate(rDate)
			if err != nil {
				return nil, err
			}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, pricePoint{price: money.ScaledIntToDecimal(micros, money.ScaleMicros), currency: ccy})
		}
		if len(h.dates) > 0 {
			out[id] = h
		}
	}
	return out, nil
}

func BenchmarkPriceHistory(b *testing.B) {
	f := setupPriceHistoryBenchDB(b)
	ctx := context.Background()

	b.Run("LatestOnly", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			latest, err := loadLatestEffectivePrices(ctx, f.q, f.asOf, time.Now())
			if err != nil {
				b.Fatalf("loadLatestEffectivePrices: %v", err)
			}
			if len(latest) < benchInstruments {
				b.Fatalf("got latest=%d", len(latest))
			}
		}
	})

	b.Run("PerInstrument4N", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			hist, err := loadPriceHistoryPerInstrumentBaseline(ctx, f.q, f.instIDs, f.fromDate, f.asOf)
			if err != nil {
				b.Fatalf("loadPriceHistoryPerInstrumentBaseline: %v", err)
			}
			if len(hist) != benchInstruments {
				b.Fatalf("got %d histories, want %d", len(hist), benchInstruments)
			}
		}
	})

	b.Run("BatchedJsonEachWithMap", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			hist, _, err := loadPriceHistoryBatchedJsonEach(ctx, f.mgr.DB(), f.instIDs, f.fromDate, f.asOf, false)
			if err != nil {
				b.Fatalf("loadPriceHistoryBatchedJsonEach: %v", err)
			}
			if len(hist) != benchInstruments {
				b.Fatalf("got %d histories, want %d", len(hist), benchInstruments)
			}
		}
	})

	b.Run("LatestPlusPerInstrument4N", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			latest, err := loadLatestEffectivePrices(ctx, f.q, f.asOf, time.Now())
			if err != nil {
				b.Fatalf("loadLatestEffectivePrices: %v", err)
			}
			hist, err := loadPriceHistoryPerInstrumentBaseline(ctx, f.q, f.instIDs, f.fromDate, f.asOf)
			if err != nil {
				b.Fatalf("loadPriceHistoryPerInstrumentBaseline: %v", err)
			}
			if len(latest) < benchInstruments || len(hist) != benchInstruments {
				b.Fatalf("got latest=%d hist=%d", len(latest), len(hist))
			}
		}
	})

	b.Run("PerInstrumentReuseTailLatest", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			hist, latest, err := loadPriceHistoryPerInstrumentWithLatest(ctx, f.q, f.mgr.DB(), f.instIDs, f.fromDate, f.asOf)
			if err != nil {
				b.Fatalf("loadPriceHistoryPerInstrumentWithLatest: %v", err)
			}
			if len(latest) != benchInstruments || len(hist) != benchInstruments {
				b.Fatalf("got latest=%d hist=%d", len(latest), len(hist))
			}
		}
	})

	b.Run("BatchedStreamingWithTailLatest", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			hist, latest, err := loadPriceHistoryWithLatest(ctx, f.q, f.instIDs, f.fromDate, f.asOf, time.Now())
			if err != nil {
				b.Fatalf("loadPriceHistoryWithLatest: %v", err)
			}
			if len(latest) != benchInstruments || len(hist) != benchInstruments {
				b.Fatalf("got latest=%d hist=%d", len(latest), len(hist))
			}
		}
	})
}
