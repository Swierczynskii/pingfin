package portfolio

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

const LiveQuoteMaxAge = 24 * time.Hour

type liveQuoteOverlay struct {
	InstrumentID    int64
	QuoteDate       time.Time
	QuotedAt        time.Time
	Price           decimal.Decimal
	Currency        string
	Source          string
	PrevCloseMicros *int64
}

func parseLiveQuoteTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, raw)
	if err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func isLiveQuoteFresh(quotedAt, fetchedAt, now time.Time) bool {
	if quotedAt.After(now) || fetchedAt.After(now) {
		return false
	}
	return now.Sub(quotedAt) <= LiveQuoteMaxAge
}

func loadLiveQuoteOverlays(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, now time.Time) (map[int64]liveQuoteOverlay, error) {
	if !asOf.Equal(dateOnly(now)) {
		return nil, nil
	}
	rows, err := q.ListLiveQuotes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list live quotes: %w", err)
	}
	nowUTC := now.UTC()
	loc := now.Location()
	out := make(map[int64]liveQuoteOverlay, len(rows))
	for _, r := range rows {
		quotedAt, err := parseLiveQuoteTime(r.QuotedAt)
		if err != nil {
			continue
		}
		fetchedAt, err := parseLiveQuoteTime(r.FetchedAt)
		if err != nil {
			continue
		}
		quotedUTC := quotedAt.UTC()
		fetchedUTC := fetchedAt.UTC()
		quoteDate := dateOnly(quotedAt.In(loc))
		if quoteDate.After(asOf) || !isLiveQuoteFresh(quotedUTC, fetchedUTC, nowUTC) {
			continue
		}
		out[r.InstrumentID] = liveQuoteOverlay{
			InstrumentID:    r.InstrumentID,
			QuoteDate:       quoteDate,
			QuotedAt:        quotedUTC,
			Price:           money.ScaledIntToDecimal(r.PriceMicros, money.ScaleMicros),
			Currency:        r.Currency,
			Source:          r.Source,
			PrevCloseMicros: sqlutil.Int64Ptr(r.PrevCloseMicros),
		}
	}
	return out, nil
}

func effectivePriceFromLive(lq liveQuoteOverlay) EffectivePriceRecord {
	quotedAt := lq.QuotedAt
	var prev *int64
	if lq.PrevCloseMicros != nil {
		v := *lq.PrevCloseMicros
		prev = &v
	}
	return EffectivePriceRecord{
		InstrumentID:    lq.InstrumentID,
		PriceDate:       lq.QuoteDate,
		Price:           lq.Price,
		Currency:        lq.Currency,
		Source:          lq.Source,
		IsLive:          true,
		QuotedAt:        &quotedAt,
		PrevCloseMicros: prev,
	}
}

func overlayLiveQuote(rec EffectivePriceRecord, lq liveQuoteOverlay) (EffectivePriceRecord, bool) {
	if !lq.QuoteDate.After(rec.PriceDate) {
		return rec, false
	}
	return effectivePriceFromLive(lq), true
}
