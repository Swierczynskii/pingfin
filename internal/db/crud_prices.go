package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

type ManualPriceInput struct {
	InstrumentID int64
	PriceDate    string
	Price        decimal.Decimal
	Currency     string
	Notes        string
}

func (m *ManualPriceInput) Normalize() error {
	if m.InstrumentID <= 0 {
		return validationErr("instrument_id is required.")
	}
	var err error
	if m.PriceDate, err = ParseISODateString(m.PriceDate, "price_date"); err != nil {
		return err
	}
	if _, err := validateDecimal(m.Price, "price", 6, false, false); err != nil {
		return err
	}
	if m.Currency, err = CleanCurrency(m.Currency); err != nil {
		return err
	}
	m.Notes = strings.TrimSpace(m.Notes)
	return nil
}

type ManualPrice struct {
	ID              int64
	InstrumentID    int64
	InstrumentLabel *string
	PriceDate       string
	PriceMicros     int64
	Price           decimal.Decimal
	Currency        string
	Notes           string
	CreatedAt       string
	UpdatedAt       string
}

type ManualPricePageFilter struct {
	Search   string
	DateFrom string
	DateTo   string
	SortKey  string
}

func manualRow(id, instrumentID int64, ticker, mic, date string, micros int64, currency, notes, created, updated string) ManualPrice {
	return ManualPrice{
		ID: id, InstrumentID: instrumentID, InstrumentLabel: formatInstrumentLabel(ticker, mic),
		PriceDate: date, PriceMicros: micros, Price: money.ScaledIntToDecimal(micros, ScaleMicros),
		Currency: currency, Notes: notes, CreatedAt: created, UpdatedAt: updated,
	}
}

func ListManualPricesPage(ctx context.Context, q *sqlcdb.Queries, f ManualPricePageFilter, pp PageParams) ([]ManualPrice, int64, int64, error) {
	searchTerm := sqlutil.OptStrArg(f.Search)
	dateFrom := optDateArg(f.DateFrom)
	dateTo := optDateArg(f.DateTo)
	sortKey := strings.ToLower(strings.TrimSpace(f.SortKey))
	return paginatePage(
		pp,
		func() (int64, error) {
			return q.CountManualPricesPage(ctx, sqlcdb.CountManualPricesPageParams{
				SearchTerm: searchTerm,
				DateFrom:   dateFrom,
				DateTo:     dateTo,
			})
		},
		func(limit, offset int64) ([]sqlcdb.ListManualPricesPageRow, error) {
			return q.ListManualPricesPage(ctx, sqlcdb.ListManualPricesPageParams{
				SearchTerm: searchTerm,
				DateFrom:   dateFrom,
				DateTo:     dateTo,
				SortKey:    sortKey,
				Limit:      limit,
				Offset:     offset,
			})
		},
		func(r sqlcdb.ListManualPricesPageRow) ManualPrice {
			return manualRow(r.ID, r.InstrumentID, r.InstrumentTicker, r.InstrumentMic, r.PriceDate, r.PriceMicros, r.Currency, r.Notes, r.CreatedAt, r.UpdatedAt)
		},
	)
}

func GetManualPrice(ctx context.Context, q *sqlcdb.Queries, id int64) (*ManualPrice, error) {
	r, err := q.GetManualPrice(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := manualRow(r.ID, r.InstrumentID, r.InstrumentTicker, r.InstrumentMic, r.PriceDate, r.PriceMicros, r.Currency, r.Notes, r.CreatedAt, r.UpdatedAt)
	return &v, nil
}

func prepareManualPrice(ctx context.Context, q *sqlcdb.Queries, data *ManualPriceInput) (int64, error) {
	if err := data.Normalize(); err != nil {
		return 0, err
	}
	if err := requireInstrumentExists(ctx, q, data.InstrumentID); err != nil {
		return 0, err
	}
	return DecimalToScaledIntExact(data.Price, ScaleMicros)
}

func CreateManualPrice(ctx context.Context, q *sqlcdb.Queries, data ManualPriceInput) (*ManualPrice, error) {
	micros, err := prepareManualPrice(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	row, err := q.CreateManualPrice(ctx, sqlcdb.CreateManualPriceParams{
		InstrumentID: data.InstrumentID, PriceDate: data.PriceDate, PriceMicros: micros,
		Currency: data.Currency, Notes: data.Notes,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("A manual price already exists for this instrument on %s.", data.PriceDate)
		}
		return nil, err
	}
	return GetManualPrice(ctx, q, row.ID)
}

func UpdateManualPrice(ctx context.Context, q *sqlcdb.Queries, id int64, data ManualPriceInput) (*ManualPrice, error) {
	micros, err := prepareManualPrice(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	res, err := q.UpdateManualPrice(ctx, sqlcdb.UpdateManualPriceParams{
		InstrumentID: data.InstrumentID, PriceDate: data.PriceDate, PriceMicros: micros,
		Currency: data.Currency, Notes: data.Notes, ID: id,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("A manual price already exists for this instrument on %s.", data.PriceDate)
		}
		return nil, err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return nil, notFoundErr("Manual price %d not found.", id)
	}
	return GetManualPrice(ctx, q, id)
}

func DeleteManualPrice(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteManualPrice(ctx, id)
	if err != nil {
		return err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return notFoundErr("Manual price %d not found.", id)
	}
	return nil
}

type EffectivePrice struct {
	InstrumentID    int64
	InstrumentLabel *string
	PriceDate       string
	PriceMicros     int64
	Price           decimal.Decimal
	Currency        string
	Source          string
	IsManual        bool
}

func effectiveRow(instrumentID int64, ticker, mic, date string, micros int64, currency string, source any, isManual int64) EffectivePrice {
	src := ""
	switch v := source.(type) {
	case string:
		src = v
	case []byte:
		src = string(v)
	case nil:
		src = ""
	default:
		src = fmt.Sprint(v)
	}
	return EffectivePrice{
		InstrumentID: instrumentID, InstrumentLabel: formatInstrumentLabel(ticker, mic), PriceDate: date,
		PriceMicros: micros, Price: money.ScaledIntToDecimal(micros, ScaleMicros),
		Currency: currency, Source: src, IsManual: isManual != 0,
	}
}

func GetLatestEffectivePrices(ctx context.Context, q *sqlcdb.Queries, asOf string) ([]EffectivePrice, error) {
	date, err := ParseOptionalISODateString(asOf, "as_of_date")
	if err != nil {
		return nil, err
	}
	cutoff := "9999-12-31"
	if date != nil {
		cutoff = *date
	}
	rows, err := q.GetLatestEffectivePricesAsOf(ctx, sqlcdb.GetLatestEffectivePricesAsOfParams{
		PriceDate: cutoff, PriceDate_2: cutoff,
	})
	if err != nil {
		return nil, err
	}
	out := make([]EffectivePrice, len(rows))
	for i, r := range rows {
		out[i] = effectiveRow(r.InstrumentID, r.InstrumentTicker, r.InstrumentMic, r.PriceDate, r.PriceMicros, r.Currency, r.Source, r.IsManual)
	}
	return out, nil
}
