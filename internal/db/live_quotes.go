package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"pingfin/internal/db/sqlcdb"
)

const (
	LiveQuoteSourceYFinance = "YFINANCE"
	LiveQuoteSourceStooq    = "STOOQ"
)

var LiveQuoteSources = []string{LiveQuoteSourceYFinance, LiveQuoteSourceStooq}

type LiveQuoteInput struct {
	InstrumentID    int64
	PriceMicros     int64
	PrevCloseMicros *int64
	Currency        string
	Source          string
	QuotedAt        string
	FetchedAt       string
}

func (q LiveQuoteInput) normalize() (sqlcdb.UpsertLiveQuoteParams, error) {
	if q.InstrumentID <= 0 {
		return sqlcdb.UpsertLiveQuoteParams{}, validationErr("instrument_id must be > 0 (got %d)", q.InstrumentID)
	}
	if q.PriceMicros <= 0 {
		return sqlcdb.UpsertLiveQuoteParams{}, validationErr("price_micros must be > 0 (got %d)", q.PriceMicros)
	}
	if q.PrevCloseMicros != nil && *q.PrevCloseMicros <= 0 {
		return sqlcdb.UpsertLiveQuoteParams{}, validationErr("prev_close_micros must be > 0 when provided (got %d)", *q.PrevCloseMicros)
	}
	currency, err := CleanCurrency(q.Currency)
	if err != nil {
		return sqlcdb.UpsertLiveQuoteParams{}, err
	}
	source := strings.ToUpper(strings.TrimSpace(q.Source))
	if !slices.Contains(LiveQuoteSources, source) {
		return sqlcdb.UpsertLiveQuoteParams{}, validationErr("source must be one of %v (got %q)", LiveQuoteSources, q.Source)
	}
	quotedAt, err := CleanRequiredText(q.QuotedAt, "quoted_at")
	if err != nil {
		return sqlcdb.UpsertLiveQuoteParams{}, err
	}
	fetchedAt, err := CleanRequiredText(q.FetchedAt, "fetched_at")
	if err != nil {
		return sqlcdb.UpsertLiveQuoteParams{}, err
	}
	params := sqlcdb.UpsertLiveQuoteParams{
		InstrumentID: q.InstrumentID,
		PriceMicros:  q.PriceMicros,
		Currency:     currency,
		Source:       source,
		QuotedAt:     quotedAt,
		FetchedAt:    fetchedAt,
	}
	if q.PrevCloseMicros != nil {
		params.PrevCloseMicros = sql.NullInt64{Int64: *q.PrevCloseMicros, Valid: true}
	}
	return params, nil
}

func WriteLiveQuotes(ctx context.Context, mgr *DBManager, quotes []LiveQuoteInput) (int64, error) {
	if mgr == nil {
		return 0, fmt.Errorf("write live quotes: nil db manager")
	}
	if len(quotes) == 0 {
		return 0, nil
	}
	params := make([]sqlcdb.UpsertLiveQuoteParams, len(quotes))
	for i, quote := range quotes {
		p, err := quote.normalize()
		if err != nil {
			return 0, err
		}
		params[i] = p
	}
	err := mgr.WithTx(ctx, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		for _, p := range params {
			if err := q.UpsertLiveQuote(ctx, p); err != nil {
				return fmt.Errorf("upsert live quote for instrument %d: %w", p.InstrumentID, err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	mgr.NotifyWrite()
	return int64(len(params)), nil
}
