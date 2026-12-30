package portfolio

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

type pricePoint struct {
	price    decimal.Decimal
	currency string
}

type priceHistory struct {
	dates []time.Time
	vals  []pricePoint
}

func loadLatestEffectivePrices(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, now time.Time) (map[int64]EffectivePriceRecord, error) {
	asOfStr := timeutil.FormatISODate(asOf)
	rows, err := q.GetLatestEffectivePricesAsOf(ctx, sqlcdb.GetLatestEffectivePricesAsOfParams{PriceDate: asOfStr, PriceDate_2: asOfStr})
	if err != nil {
		return nil, fmt.Errorf("latest effective prices: %w", err)
	}
	out := make(map[int64]EffectivePriceRecord, len(rows))
	for _, r := range rows {
		d, err := parseDate(r.PriceDate)
		if err != nil {
			return nil, err
		}
		src := ""
		switch v := r.Source.(type) {
		case string:
			src = v
		case []byte:
			src = string(v)
		}
		out[r.InstrumentID] = EffectivePriceRecord{
			InstrumentID: r.InstrumentID,
			PriceDate:    d,
			Price:        money.ScaledIntToDecimal(r.PriceMicros, money.ScaleMicros),
			Currency:     r.Currency,
			Source:       src,
			IsManual:     r.IsManual != 0,
		}
	}

	live, err := loadLiveQuoteOverlays(ctx, q, asOf, now)
	if err != nil {
		return nil, err
	}
	for _, id := range sortedKeys(live) {
		lq := live[id]
		rec, exists := out[id]
		if !exists {
			out[id] = effectivePriceFromLive(lq)
			continue
		}
		if updated, ok := overlayLiveQuote(rec, lq); ok {
			out[id] = updated
		}
	}
	return out, nil
}

func loadPriceHistoryWithLatest(ctx context.Context, q *sqlcdb.Queries, instrumentIDs []int64, fromDate, asOf time.Time, now time.Time) (map[int64]priceHistory, map[int64]EffectivePriceRecord, error) {
	out := make(map[int64]priceHistory, len(instrumentIDs))
	latestOut := make(map[int64]EffectivePriceRecord, len(instrumentIDs))
	if len(instrumentIDs) == 0 {
		return out, latestOut, nil
	}
	idsJSON, err := json.Marshal(instrumentIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal instrument ids: %w", err)
	}
	idsArg := string(idsJSON)
	fromStr := timeutil.FormatISODate(fromDate)
	asOfStr := timeutil.FormatISODate(asOf)

	type seedRow struct {
		date     string
		micros   int64
		currency string
		source   string
		isManual bool
		ok       bool
	}
	seeds := make(map[int64]seedRow, len(instrumentIDs))

	seedMarketRows, err := q.ListLatestMarketPricesAsOfForInstruments(ctx, sqlcdb.ListLatestMarketPricesAsOfForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		AsOf:              fromStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("market price seeds: %w", err)
	}
	for _, r := range seedMarketRows {
		seeds[r.InstrumentID] = seedRow{
			date:     r.PriceDate,
			micros:   r.PriceMicros,
			currency: r.Currency,
			source:   r.Source,
			isManual: false,
			ok:       true,
		}
	}

	seedManualRows, err := q.ListLatestManualPricesAsOfForInstruments(ctx, sqlcdb.ListLatestManualPricesAsOfForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		AsOf:              fromStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("manual price seeds: %w", err)
	}
	for _, r := range seedManualRows {
		if prev, exists := seeds[r.InstrumentID]; !exists || r.PriceDate >= prev.date {
			seeds[r.InstrumentID] = seedRow{
				date:     r.PriceDate,
				micros:   r.PriceMicros,
				currency: r.Currency,
				source:   string(PriceSourceManual),
				isManual: true,
				ok:       true,
			}
		}
	}

	marketRows, err := q.ListMarketPriceHistoryRangeForInstruments(ctx, sqlcdb.ListMarketPriceHistoryRangeForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		FromDate:          fromStr,
		AsOf:              asOfStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("market price history: %w", err)
	}

	manualRows, err := q.ListManualPriceHistoryRangeForInstruments(ctx, sqlcdb.ListManualPriceHistoryRangeForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		FromDate:          fromStr,
		AsOf:              asOfStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("manual price history: %w", err)
	}

	type rowSpan struct {
		start int
		end   int
	}
	marketSpans := make(map[int64]rowSpan, len(instrumentIDs))
	for i := 0; i < len(marketRows); {
		id := marketRows[i].InstrumentID
		j := i + 1
		for j < len(marketRows) && marketRows[j].InstrumentID == id {
			j++
		}
		marketSpans[id] = rowSpan{start: i, end: j}
		i = j
	}

	manualSpans := make(map[int64]rowSpan, len(instrumentIDs))
	for i := 0; i < len(manualRows); {
		id := manualRows[i].InstrumentID
		j := i + 1
		for j < len(manualRows) && manualRows[j].InstrumentID == id {
			j++
		}
		manualSpans[id] = rowSpan{start: i, end: j}
		i = j
	}

	type tailPair struct {
		ID   int64  `json:"id"`
		Date string `json:"date"`
	}
	needSource := make([]tailPair, 0, len(instrumentIDs))

	for _, id := range instrumentIDs {
		seed := seeds[id]
		mkSpan := marketSpans[id]
		mnSpan := manualSpans[id]
		market := marketRows[mkSpan.start:mkSpan.end]
		manual := manualRows[mnSpan.start:mnSpan.end]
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
			tailDate, tailDateStr, tailPoint, tailIsManual, tailFromSeed = d, rDate, pt, isManual, false
		}
		out[id] = h
		src := string(PriceSourceManual)
		if !tailIsManual {
			if tailFromSeed {
				src = seed.source
			} else {
				src = ""
				needSource = append(needSource, tailPair{ID: id, Date: tailDateStr})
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

	if len(needSource) > 0 {
		pairsJSON, err := json.Marshal(needSource)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal tail pairs: %w", err)
		}
		srcRows, err := q.ListMarketPriceSourcesForPairs(ctx, string(pairsJSON))
		if err != nil {
			return nil, nil, fmt.Errorf("market price tail sources: %w", err)
		}
		for _, r := range srcRows {
			rec := latestOut[r.InstrumentID]
			rec.Source = r.Source
			latestOut[r.InstrumentID] = rec
		}
	}

	live, err := loadLiveQuoteOverlays(ctx, q, asOf, now)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range instrumentIDs {
		lq, ok := live[id]
		if !ok {
			continue
		}
		rec, exists := latestOut[id]
		if exists {
			updated, applied := overlayLiveQuote(rec, lq)
			if !applied {
				continue
			}
			latestOut[id] = updated
		} else {
			latestOut[id] = effectivePriceFromLive(lq)
		}
		pt := pricePoint{price: lq.Price, currency: lq.Currency}
		h := out[id]
		if n := len(h.dates); n > 0 && h.dates[n-1].Equal(asOf) {
			h.vals[n-1] = pt
		} else {
			h.dates = append(h.dates, asOf)
			h.vals = append(h.vals, pt)
		}
		out[id] = h
	}

	return out, latestOut, nil
}

func lookupHistoricalPriceAt(history map[int64]priceHistory, instrumentID int64, asOf time.Time) (pricePoint, time.Time, bool) {
	h, ok := history[instrumentID]
	if !ok {
		return pricePoint{}, time.Time{}, false
	}
	idx := timeutil.BisectRight(h.dates, asOf)
	if idx < 0 {
		return pricePoint{}, time.Time{}, false
	}
	return h.vals[idx], h.dates[idx], true
}

func lookupHistoricalPrice(history map[int64]priceHistory, instrumentID int64, asOf time.Time) *pricePoint {
	v, _, ok := lookupHistoricalPriceAt(history, instrumentID, asOf)
	if !ok {
		return nil
	}
	return &v
}
