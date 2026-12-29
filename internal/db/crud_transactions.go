package db

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

type TransactionInput struct {
	AccountID      int64
	InstrumentID   *int64
	TxType         string
	TradeDate      string
	SettlementDate *string
	Quantity       decimal.Decimal
	Price          decimal.Decimal
	GrossAmount    decimal.Decimal
	Fee            decimal.Decimal
	Tax            decimal.Decimal
	NetAmount      *decimal.Decimal
	Currency       string
	FxRate         *decimal.Decimal
	Notes          string
}

func (t *TransactionInput) Normalize() error {
	if t.AccountID <= 0 {
		return validationErr("account_id is required.")
	}
	if t.InstrumentID != nil && *t.InstrumentID <= 0 {
		return validationErr("instrument_id must be > 0.")
	}
	var err error
	if t.TxType, err = CleanRequiredText(strings.ToUpper(t.TxType), "tx_type"); err != nil {
		return err
	}
	if !slices.Contains(TxTypes, t.TxType) {
		return validationErr("tx_type must be one of %s.", strings.Join(TxTypes, ", "))
	}
	if t.TradeDate, err = ParseISODateString(t.TradeDate, "trade_date"); err != nil {
		return err
	}
	if t.SettlementDate != nil {
		if t.SettlementDate, err = ParseOptionalISODateString(*t.SettlementDate, "settlement_date"); err != nil {
			return err
		}
	}
	if _, err := validateDecimal(t.Quantity, "quantity", 8, true, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.Price, "price", 6, false, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.GrossAmount, "gross_amount", 2, true, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.Fee, "fee", 2, false, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.Tax, "tax", 2, false, true); err != nil {
		return err
	}
	if t.NetAmount != nil {
		if _, err := validateDecimal(*t.NetAmount, "net_amount", 2, true, true); err != nil {
			return err
		}
	}
	if t.Currency, err = CleanCurrency(t.Currency); err != nil {
		return err
	}
	if t.FxRate != nil {
		if _, err := validateDecimal(*t.FxRate, "fx_rate", 6, false, false); err != nil {
			return err
		}
	}
	t.Notes = strings.TrimSpace(t.Notes)
	return nil
}

func (t TransactionInput) NetAmountValue() decimal.Decimal {
	if t.NetAmount != nil {
		return *t.NetAmount
	}
	return t.GrossAmount.Sub(t.Fee).Sub(t.Tax)
}

func (t TransactionInput) scaledParams() (q sqlcdb.CreateTransactionParams, err error) {
	q.AccountID = t.AccountID
	q.InstrumentID = sqlutil.NullInt64(t.InstrumentID)
	q.TxType = t.TxType
	q.TradeDate = t.TradeDate
	q.SettlementDate = sqlutil.NullString(t.SettlementDate)
	if q.QuantityE8, err = DecimalToScaledIntExact(t.Quantity, ScaleE8); err != nil {
		return q, err
	}
	if q.UnitPriceMicros, err = DecimalToScaledIntExact(t.Price, ScaleMicros); err != nil {
		return q, err
	}
	if q.GrossAmountMinor, err = DecimalToScaledIntExact(t.GrossAmount, ScaleMinor); err != nil {
		return q, err
	}
	if q.FeeMinor, err = DecimalToScaledIntExact(t.Fee, ScaleMinor); err != nil {
		return q, err
	}
	if q.TaxMinor, err = DecimalToScaledIntExact(t.Tax, ScaleMinor); err != nil {
		return q, err
	}
	if q.NetAmountMinor, err = DecimalToScaledIntExact(t.NetAmountValue(), ScaleMinor); err != nil {
		return q, err
	}
	q.Currency = t.Currency
	if t.FxRate != nil {
		var fx int64
		if fx, err = DecimalToScaledIntExact(*t.FxRate, ScaleE6); err != nil {
			return q, err
		}
		q.FxRateE6 = sql.NullInt64{Int64: fx, Valid: true}
	}
	q.Notes = t.Notes
	return q, nil
}

type Transaction struct {
	ID               int64
	AccountID        int64
	AccountName      *string
	InstrumentID     *int64
	InstrumentLabel  *string
	TxType           string
	TradeDate        string
	SettlementDate   *string
	QuantityE8       int64
	UnitPriceMicros  int64
	GrossAmountMinor int64
	FeeMinor         int64
	TaxMinor         int64
	NetAmountMinor   int64
	Quantity         decimal.Decimal
	Price            decimal.Decimal
	GrossAmount      decimal.Decimal
	Fee              decimal.Decimal
	Tax              decimal.Decimal
	NetAmount        decimal.Decimal
	Currency         string
	FxRateE6         *int64
	FxRate           *decimal.Decimal
	Source           string
	Notes            string
	CreatedAt        string
	UpdatedAt        string
}

type TransactionPageFilter struct {
	AccountID    *int64
	InstrumentID *int64
	TxType       string
	Search       string
	DateFrom     string
	DateTo       string
	SortKey      string
}

func rowToTransaction(id, accountID int64, accountName string, instrumentID sql.NullInt64,
	ticker, mic sql.NullString, txType, tradeDate string, settlement sql.NullString,
	qtyE8, priceMicros, grossMinor, feeMinor, taxMinor, netMinor int64,
	currency string, fxE6 sql.NullInt64, source, notes, createdAt, updatedAt string) Transaction {
	var fxRate *decimal.Decimal
	if fxE6.Valid {
		d := money.ScaledIntToDecimal(fxE6.Int64, ScaleE6)
		fxRate = &d
	}
	var acctName *string
	if accountName != "" {
		acctName = &accountName
	}
	return Transaction{
		ID: id, AccountID: accountID, AccountName: acctName,
		InstrumentID: sqlutil.Int64Ptr(instrumentID), InstrumentLabel: instrumentLabel(ticker, mic),
		TxType: txType, TradeDate: tradeDate, SettlementDate: sqlutil.StringPtr(settlement),
		QuantityE8: qtyE8, UnitPriceMicros: priceMicros,
		GrossAmountMinor: grossMinor, FeeMinor: feeMinor, TaxMinor: taxMinor, NetAmountMinor: netMinor,
		Quantity: money.ScaledIntToDecimal(qtyE8, ScaleE8), Price: money.ScaledIntToDecimal(priceMicros, ScaleMicros),
		GrossAmount: money.ScaledIntToDecimal(grossMinor, ScaleMinor), Fee: money.ScaledIntToDecimal(feeMinor, ScaleMinor),
		Tax: money.ScaledIntToDecimal(taxMinor, ScaleMinor), NetAmount: money.ScaledIntToDecimal(netMinor, ScaleMinor),
		Currency: currency, FxRateE6: sqlutil.Int64Ptr(fxE6), FxRate: fxRate,
		Source: source, Notes: notes, CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
}

func ListTransactionsPage(ctx context.Context, q *sqlcdb.Queries, f TransactionPageFilter, pp PageParams) ([]Transaction, int64, int64, error) {
	accountID := sqlutil.OptIntArg(f.AccountID)
	instrumentID := sqlutil.OptIntArg(f.InstrumentID)
	txType := sqlutil.OptStrArg(strings.ToUpper(f.TxType))
	searchTerm := sqlutil.OptStrArg(f.Search)
	dateFrom := optDateArg(f.DateFrom)
	dateTo := optDateArg(f.DateTo)
	sortKey := strings.ToLower(strings.TrimSpace(f.SortKey))
	return paginatePage(
		pp,
		func() (int64, error) {
			return q.CountTransactionsPage(ctx, sqlcdb.CountTransactionsPageParams{
				AccountID:    accountID,
				InstrumentID: instrumentID,
				TxType:       txType,
				SearchTerm:   searchTerm,
				DateFrom:     dateFrom,
				DateTo:       dateTo,
			})
		},
		func(limit, offset int64) ([]sqlcdb.ListTransactionsPageRow, error) {
			if sortKey == "" {
				return q.ListTransactionsPage(ctx, sqlcdb.ListTransactionsPageParams{
					AccountID:    accountID,
					InstrumentID: instrumentID,
					TxType:       txType,
					SearchTerm:   searchTerm,
					DateFrom:     dateFrom,
					DateTo:       dateTo,
					Limit:        limit,
					Offset:       offset,
				})
			}
			rows, err := q.ListTransactionsPageSorted(ctx, sqlcdb.ListTransactionsPageSortedParams{
				AccountID:    accountID,
				InstrumentID: instrumentID,
				TxType:       txType,
				SearchTerm:   searchTerm,
				DateFrom:     dateFrom,
				DateTo:       dateTo,
				SortKey:      sortKey,
				Limit:        limit,
				Offset:       offset,
			})
			if err != nil {
				return nil, err
			}
			out := make([]sqlcdb.ListTransactionsPageRow, len(rows))
			for i, r := range rows {
				out[i] = sqlcdb.ListTransactionsPageRow(r)
			}
			return out, nil
		},
		func(r sqlcdb.ListTransactionsPageRow) Transaction {
			return rowToTransaction(r.ID, r.AccountID, r.AccountName, r.InstrumentID,
				r.InstrumentTicker, r.InstrumentMic, r.TxType, r.TradeDate, r.SettlementDate,
				r.QuantityE8, r.UnitPriceMicros, r.GrossAmountMinor, r.FeeMinor, r.TaxMinor, r.NetAmountMinor,
				r.Currency, r.FxRateE6, r.Source, r.Notes, r.CreatedAt, r.UpdatedAt)
		},
	)
}

func GetTransaction(ctx context.Context, q *sqlcdb.Queries, id int64) (*Transaction, error) {
	r, err := q.GetTransaction(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := rowToTransaction(r.ID, r.AccountID, r.AccountName, r.InstrumentID,
		r.InstrumentTicker, r.InstrumentMic, r.TxType, r.TradeDate, r.SettlementDate,
		r.QuantityE8, r.UnitPriceMicros, r.GrossAmountMinor, r.FeeMinor, r.TaxMinor, r.NetAmountMinor,
		r.Currency, r.FxRateE6, r.Source, r.Notes, r.CreatedAt, r.UpdatedAt)
	return &v, nil
}

func prepareTransactionParams(ctx context.Context, q *sqlcdb.Queries, data TransactionInput) (sqlcdb.CreateTransactionParams, error) {
	if err := data.Normalize(); err != nil {
		return sqlcdb.CreateTransactionParams{}, err
	}
	if err := requireAccountExists(ctx, q, data.AccountID); err != nil {
		return sqlcdb.CreateTransactionParams{}, err
	}
	if data.InstrumentID != nil {
		if err := requireInstrumentExists(ctx, q, *data.InstrumentID); err != nil {
			return sqlcdb.CreateTransactionParams{}, err
		}
	}
	return data.scaledParams()
}

func CreateTransaction(ctx context.Context, q *sqlcdb.Queries, data TransactionInput) (*Transaction, error) {
	params, err := prepareTransactionParams(ctx, q, data)
	if err != nil {
		return nil, err
	}
	row, err := q.CreateTransaction(ctx, params)
	if err != nil {
		return nil, err
	}
	return GetTransaction(ctx, q, row.ID)
}

func UpdateTransaction(ctx context.Context, q *sqlcdb.Queries, id int64, data TransactionInput) (*Transaction, error) {
	params, err := prepareTransactionParams(ctx, q, data)
	if err != nil {
		return nil, err
	}
	res, err := q.UpdateTransaction(ctx, sqlcdb.UpdateTransactionParams{
		AccountID: params.AccountID, InstrumentID: params.InstrumentID, TxType: params.TxType,
		TradeDate: params.TradeDate, SettlementDate: params.SettlementDate,
		QuantityE8: params.QuantityE8, UnitPriceMicros: params.UnitPriceMicros,
		GrossAmountMinor: params.GrossAmountMinor, FeeMinor: params.FeeMinor, TaxMinor: params.TaxMinor,
		NetAmountMinor: params.NetAmountMinor, Currency: params.Currency, FxRateE6: params.FxRateE6,
		Notes: params.Notes, ID: id,
	})
	if err != nil {
		return nil, err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return nil, notFoundErr("Transaction %d not found.", id)
	}
	return GetTransaction(ctx, q, id)
}

func DeleteTransaction(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteTransaction(ctx, id)
	if err != nil {
		return err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return notFoundErr("Transaction %d not found.", id)
	}
	return nil
}
