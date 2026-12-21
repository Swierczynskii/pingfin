package db

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

type InstrumentInput struct {
	ISIN              *string
	ExchangeMIC       string
	Ticker            string
	Name              string
	AssetClass        string
	Currency          string
	YfinanceSymbol    *string
	StooqSymbol       *string
	PreferredProvider string
}

func (in *InstrumentInput) Normalize() error {
	var err error
	if in.ISIN != nil {
		upper := strings.ToUpper(strings.TrimSpace(*in.ISIN))
		in.ISIN = nil
		if upper != "" {
			if !isinRe.MatchString(upper) {
				return validationErr("ISIN must be 12 uppercase alphanumeric characters.")
			}
			in.ISIN = &upper
		}
	}
	if in.ExchangeMIC, err = CleanRequiredText(strings.ToUpper(in.ExchangeMIC), "exchange_mic"); err != nil {
		return err
	}
	if !micRe.MatchString(in.ExchangeMIC) {
		return validationErr("Exchange MIC must be a 4-character code (e.g. XWAR, XNAS).")
	}
	if in.Ticker, err = CleanRequiredText(in.Ticker, "ticker"); err != nil {
		return err
	}
	if in.Name, err = CleanRequiredText(in.Name, "name"); err != nil {
		return err
	}
	in.AssetClass = strings.ToUpper(strings.TrimSpace(in.AssetClass))
	if !slices.Contains(AssetClasses, in.AssetClass) {
		return validationErr("asset_class must be one of %s.", strings.Join(AssetClasses, ", "))
	}
	if in.Currency, err = CleanCurrency(in.Currency); err != nil {
		return err
	}
	if in.YfinanceSymbol != nil {
		in.YfinanceSymbol = CleanOptionalText(*in.YfinanceSymbol)
	}
	if in.StooqSymbol != nil {
		in.StooqSymbol = CleanOptionalText(*in.StooqSymbol)
	}
	if strings.TrimSpace(in.PreferredProvider) == "" {
		in.PreferredProvider = "AUTO"
	} else {
		in.PreferredProvider = strings.ToUpper(strings.TrimSpace(in.PreferredProvider))
	}
	if !slices.Contains(PreferredProviders, in.PreferredProvider) {
		return validationErr("preferred_provider must be one of %s.", strings.Join(PreferredProviders, ", "))
	}
	return nil
}

type Instrument struct {
	ID                int64
	ISIN              *string
	ExchangeMIC       string
	Ticker            string
	Name              string
	AssetClass        string
	Currency          string
	YfinanceSymbol    *string
	StooqSymbol       *string
	PreferredProvider string
	CreatedAt         string
	UpdatedAt         string
}

type InstrumentPageFilter struct {
	Search     string
	AssetClass string
}

func rowToInstrument(r sqlcdb.Instrument) Instrument {
	return Instrument{
		ID: r.ID, ISIN: sqlutil.StringPtr(r.Isin), ExchangeMIC: r.ExchangeMic, Ticker: r.Ticker,
		Name: r.Name, AssetClass: r.AssetClass, Currency: r.Currency,
		YfinanceSymbol: sqlutil.StringPtr(r.YfinanceSymbol), StooqSymbol: sqlutil.StringPtr(r.StooqSymbol),
		PreferredProvider: r.PreferredProvider, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func ListInstruments(ctx context.Context, q *sqlcdb.Queries) ([]Instrument, error) {
	rows, err := q.ListInstruments(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Instrument, len(rows))
	for i, r := range rows {
		out[i] = rowToInstrument(r)
	}
	return out, nil
}

func ListInstrumentsPage(ctx context.Context, q *sqlcdb.Queries, f InstrumentPageFilter, pp PageParams) ([]Instrument, int64, int64, error) {
	searchTerm := sqlutil.OptStrArg(f.Search)
	assetClass := sqlutil.OptStrArg(strings.ToUpper(f.AssetClass))
	return paginatePage(
		pp,
		func() (int64, error) {
			return q.CountInstrumentsPage(ctx, sqlcdb.CountInstrumentsPageParams{
				SearchTerm: searchTerm,
				AssetClass: assetClass,
			})
		},
		func(limit, offset int64) ([]sqlcdb.Instrument, error) {
			return q.ListInstrumentsPage(ctx, sqlcdb.ListInstrumentsPageParams{
				SearchTerm: searchTerm,
				AssetClass: assetClass,
				Limit:      limit,
				Offset:     offset,
			})
		},
		rowToInstrument,
	)
}

func GetInstrument(ctx context.Context, q *sqlcdb.Queries, id int64) (*Instrument, error) {
	r, err := q.GetInstrument(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := rowToInstrument(r)
	return &v, nil
}

func CreateInstrument(ctx context.Context, q *sqlcdb.Queries, data InstrumentInput) (*Instrument, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	r, err := q.CreateInstrument(ctx, sqlcdb.CreateInstrumentParams{
		Isin: sqlutil.NullString(data.ISIN), ExchangeMic: data.ExchangeMIC, Ticker: data.Ticker,
		Name: data.Name, AssetClass: data.AssetClass, Currency: data.Currency,
		YfinanceSymbol: sqlutil.NullString(data.YfinanceSymbol), StooqSymbol: sqlutil.NullString(data.StooqSymbol),
		PreferredProvider: data.PreferredProvider,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("Instrument %s (%s) already exists.", data.Ticker, data.ExchangeMIC)
		}
		return nil, err
	}
	v := rowToInstrument(r)
	return &v, nil
}

func UpdateInstrument(ctx context.Context, q *sqlcdb.Queries, id int64, data InstrumentInput) (*Instrument, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	res, err := q.UpdateInstrument(ctx, sqlcdb.UpdateInstrumentParams{
		Isin: sqlutil.NullString(data.ISIN), ExchangeMic: data.ExchangeMIC, Ticker: data.Ticker,
		Name: data.Name, AssetClass: data.AssetClass, Currency: data.Currency,
		YfinanceSymbol: sqlutil.NullString(data.YfinanceSymbol), StooqSymbol: sqlutil.NullString(data.StooqSymbol),
		PreferredProvider: data.PreferredProvider, ID: id,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("Instrument %s (%s) already exists.", data.Ticker, data.ExchangeMIC)
		}
		return nil, err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return nil, notFoundErr("Instrument %d not found.", id)
	}
	return GetInstrument(ctx, q, id)
}

func DeleteInstrument(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteInstrument(ctx, id)
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return conflictErr("Cannot delete this instrument because it is referenced by existing transactions.")
		}
		return err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return notFoundErr("Instrument %d not found.", id)
	}
	return nil
}
