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
	QuantityUnit      string
	YfinanceSymbol    *string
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
	if strings.TrimSpace(in.QuantityUnit) == "" {
		in.QuantityUnit = "UNIT"
	} else {
		in.QuantityUnit = strings.ToUpper(strings.TrimSpace(in.QuantityUnit))
	}
	if !slices.Contains(QuantityUnits, in.QuantityUnit) {
		return validationErr("quantity_unit must be one of %s.", strings.Join(QuantityUnits, ", "))
	}
	if in.YfinanceSymbol != nil {
		in.YfinanceSymbol = CleanOptionalText(*in.YfinanceSymbol)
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
	QuantityUnit      string
	YfinanceSymbol    *string
	PreferredProvider string
	CreatedAt         string
	UpdatedAt         string
}

type InstrumentPageFilter struct {
	Search     string
	AssetClass string
	SortKey    string
}

func rowToInstrument(r sqlcdb.Instrument) Instrument {
	return Instrument{
		ID: r.ID, ISIN: sqlutil.StringPtr(r.Isin), ExchangeMIC: r.ExchangeMic, Ticker: r.Ticker,
		Name: r.Name, AssetClass: r.AssetClass, Currency: r.Currency, QuantityUnit: r.QuantityUnit,
		YfinanceSymbol:    sqlutil.StringPtr(r.YfinanceSymbol),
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
	sortKey := strings.ToLower(strings.TrimSpace(f.SortKey))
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
				SortKey:    sortKey,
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
		Name: data.Name, AssetClass: data.AssetClass, Currency: data.Currency, QuantityUnit: data.QuantityUnit,
		YfinanceSymbol:    sqlutil.NullString(data.YfinanceSymbol),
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
	existing, err := GetInstrument(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, notFoundErr("Instrument %d not found.", id)
	}
	res, err := q.UpdateInstrument(ctx, sqlcdb.UpdateInstrumentParams{
		Isin: sqlutil.NullString(data.ISIN), ExchangeMic: data.ExchangeMIC, Ticker: data.Ticker,
		Name: data.Name, AssetClass: data.AssetClass, Currency: data.Currency, QuantityUnit: data.QuantityUnit,
		YfinanceSymbol:    sqlutil.NullString(data.YfinanceSymbol),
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
	if existing.QuantityUnit != data.QuantityUnit {
		if err := q.DeleteMarketPricesForInstrument(ctx, id); err != nil {
			return nil, err
		}
		if err := q.DeleteLiveQuoteForInstrument(ctx, id); err != nil {
			return nil, err
		}
	}
	return GetInstrument(ctx, q, id)
}

type InstrumentDependentCounts struct {
	Transactions int64
	ManualPrices int64
}

func GetInstrumentDependentCounts(ctx context.Context, q *sqlcdb.Queries, id int64) (InstrumentDependentCounts, error) {
	var out InstrumentDependentCounts
	txCount, err := q.CountInstrumentTransactions(ctx, sqlutil.NullInt64(&id))
	if err != nil {
		return out, err
	}
	mpCount, err := q.CountInstrumentManualPrices(ctx, id)
	if err != nil {
		return out, err
	}
	out.Transactions = txCount
	out.ManualPrices = mpCount
	return out, nil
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

func DeleteInstrumentCascade(ctx context.Context, mgr *DBManager, id int64) error {
	return mgr.WithTx(ctx, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		if err := q.DeleteInstrumentTransactions(ctx, sqlutil.NullInt64(&id)); err != nil {
			return err
		}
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
	})
}
