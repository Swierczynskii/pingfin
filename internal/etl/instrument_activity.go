package etl

import (
	"context"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

const closedWindowHolidayGraceDays = 7

type instrumentActivity struct {
	hasOpenPosition bool
	hasClosedWindow bool
	firstBuyDate    string
	lastSellDate    string
}

func loadInstrumentActivity(ctx context.Context, q *sqlcdb.Queries) (map[int64]instrumentActivity, error) {
	events, err := q.ListActiveAccountTradeEvents(ctx)
	if err != nil {
		if sqlutil.IsNoSuchTable(err) {
			return map[int64]instrumentActivity{}, nil
		}
		return nil, err
	}
	if len(events) == 0 {
		return map[int64]instrumentActivity{}, nil
	}

	splitRows, err := q.ListMarketSplitsUpTo(ctx, "9999-12-31")
	if err != nil && !sqlutil.IsNoSuchTable(err) {
		return nil, err
	}
	splitsByInst := make(map[int64][]sqlcdb.ListMarketSplitsUpToRow)
	for _, s := range splitRows {
		splitsByInst[s.InstrumentID] = append(splitsByInst[s.InstrumentID], s)
	}

	eventsByInst := make(map[int64][]sqlcdb.ListActiveAccountTradeEventsRow)
	for _, ev := range events {
		if !ev.InstrumentID.Valid {
			continue
		}
		eventsByInst[ev.InstrumentID.Int64] = append(eventsByInst[ev.InstrumentID.Int64], ev)
	}

	decOne := decimal.NewFromInt(1)
	result := make(map[int64]instrumentActivity, len(eventsByInst))
	for instID, instEvents := range eventsByInst {
		instSplits := splitsByInst[instID]
		accountQty := map[int64]decimal.Decimal{}
		splitIdx := 0
		var firstBuyDate, lastSellDate string

		applySplitsUpTo := func(upTo string) {
			for splitIdx < len(instSplits) && (upTo == "" || instSplits[splitIdx].SplitDate <= upTo) {
				ratio := decimal.New(instSplits[splitIdx].RatioE6, -6)
				if ratio.GreaterThan(decimal.Zero) && !ratio.Equal(decOne) {
					for accID, qty := range accountQty {
						if qty.GreaterThan(decimal.Zero) {
							accountQty[accID] = qty.Mul(ratio)
						}
					}
				}
				splitIdx++
			}
		}

		for _, ev := range instEvents {
			applySplitsUpTo(ev.TradeDate)
			qtyInt := ev.QuantityE8
			if qtyInt < 0 {
				qtyInt = -qtyInt
			}
			if qtyInt == 0 {
				continue
			}
			qty := decimal.New(qtyInt, -8)
			switch ev.TxType {
			case "BUY":
				accountQty[ev.AccountID] = accountQty[ev.AccountID].Add(qty)
				if firstBuyDate == "" || ev.TradeDate < firstBuyDate {
					firstBuyDate = ev.TradeDate
				}
			case "SELL":
				rem := accountQty[ev.AccountID].Sub(qty)
				if rem.IsNegative() {
					rem = decimal.Zero
				}
				accountQty[ev.AccountID] = rem
				if lastSellDate == "" || ev.TradeDate > lastSellDate {
					lastSellDate = ev.TradeDate
				}
			}
		}
		applySplitsUpTo("")

		totalOpen := decimal.Zero
		for _, qty := range accountQty {
			if qty.GreaterThan(decimal.Zero) {
				totalOpen = totalOpen.Add(qty)
			}
		}
		hasOpen := totalOpen.GreaterThan(decimal.Zero)
		hasClosed := !hasOpen && firstBuyDate != "" && lastSellDate != "" && lastSellDate >= firstBuyDate
		result[instID] = instrumentActivity{
			hasOpenPosition: hasOpen,
			hasClosedWindow: hasClosed,
			firstBuyDate:    firstBuyDate,
			lastSellDate:    lastSellDate,
		}
	}
	return result, nil
}

func listActiveInstruments(ctx context.Context, q *sqlcdb.Queries) ([]sqlcdb.Instrument, error) {
	rows, err := q.ListInstruments(ctx)
	if err != nil {
		if sqlutil.IsNoSuchTable(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	activity, err := loadInstrumentActivity(ctx, q)
	if err != nil {
		return nil, err
	}
	active := make([]sqlcdb.Instrument, 0, len(rows))
	for _, row := range rows {
		if activity[row.ID].hasOpenPosition {
			active = append(active, row)
		}
	}
	return active, nil
}

func addDaysISO(isoDate string, days int) string {
	t, err := parseDate(isoDate)
	if err != nil {
		return isoDate
	}
	return formatDate(t.AddDate(0, 0, days))
}

func isCryptoAsset(inst MarketInstrument) bool {
	return strings.ToUpper(strings.TrimSpace(inst.AssetClass)) == "CRYPTO" || IsCryptoInstrument(inst)
}

func closedWindowSyncRange(inst MarketInstrument, firstBuyDate, lastSellDate, asOfDate string, bounds priceDateBounds) (string, string, bool) {
	targetEnd := lastSellDate
	if asOfDate != "" && asOfDate < targetEnd {
		targetEnd = asOfDate
	}
	if targetEnd == "" || firstBuyDate == "" || targetEnd < firstBuyDate {
		return "", "", false
	}
	if !bounds.has {
		return "", targetEnd, true
	}
	effectiveFirstBuy := firstBuyDate
	effectiveLastSell := targetEnd
	if !isCryptoAsset(inst) {
		effectiveFirstBuy = addDaysISO(firstBuyDate, closedWindowHolidayGraceDays)
		effectiveLastSell = addDaysISO(targetEnd, -closedWindowHolidayGraceDays)
	}
	missingStart := bounds.minDate > effectiveFirstBuy
	missingEnd := bounds.maxDate < effectiveLastSell
	if !missingStart && !missingEnd {
		return "", "", false
	}
	if missingStart && missingEnd {
		return "", targetEnd, true
	}
	if missingStart {
		endCap := targetEnd
		if beforeMin := addDaysISO(bounds.minDate, -1); beforeMin < endCap {
			endCap = beforeMin
		}
		if endCap < firstBuyDate {
			return "", "", false
		}
		return "", endCap, true
	}
	startDate := addDaysISO(bounds.maxDate, 1)
	if startDate != "" && startDate > targetEnd {
		return "", "", false
	}
	return startDate, targetEnd, true
}
