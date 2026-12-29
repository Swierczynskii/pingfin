package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

type CashBalanceInput struct {
	AccountID int64
	Currency  string
	AsOfDate  string
	Balance   decimal.Decimal
	Notes     string
}

func (c *CashBalanceInput) Normalize() error {
	if c.AccountID <= 0 {
		return validationErr("account_id is required.")
	}
	var err error
	if c.Currency, err = CleanCurrency(c.Currency); err != nil {
		return err
	}
	if c.AsOfDate, err = ParseISODateString(c.AsOfDate, "as_of_date"); err != nil {
		return err
	}
	if _, err := validateDecimal(c.Balance, "balance", 2, true, true); err != nil {
		return err
	}
	c.Notes = strings.TrimSpace(c.Notes)
	return nil
}

type CashBalance struct {
	ID           int64
	AccountID    int64
	AccountName  *string
	AsOfDate     string
	Currency     string
	BalanceMinor int64
	Balance      decimal.Decimal
	Notes        string
	CreatedAt    string
	UpdatedAt    string
}

type CashBalancePageFilter struct {
	AccountID *int64
	Currency  string
	Search    string
	DateFrom  string
	DateTo    string
	SortKey   string
}

func cashRowToBalance(id, accountID int64, accountName, asOf, currency string, minor int64, notes, created, updated string) CashBalance {
	var name *string
	if accountName != "" {
		name = &accountName
	}
	return CashBalance{
		ID: id, AccountID: accountID, AccountName: name, AsOfDate: asOf, Currency: currency,
		BalanceMinor: minor, Balance: money.ScaledIntToDecimal(minor, ScaleMinor),
		Notes: notes, CreatedAt: created, UpdatedAt: updated,
	}
}

func ListCashBalancesPage(ctx context.Context, q *sqlcdb.Queries, f CashBalancePageFilter, pp PageParams) ([]CashBalance, int64, int64, error) {
	accountID := sqlutil.OptIntArg(f.AccountID)
	currency := sqlutil.OptStrArg(strings.ToUpper(f.Currency))
	searchTerm := sqlutil.OptStrArg(f.Search)
	dateFrom := optDateArg(f.DateFrom)
	dateTo := optDateArg(f.DateTo)
	sortKey := strings.ToLower(strings.TrimSpace(f.SortKey))
	return paginatePage(
		pp,
		func() (int64, error) {
			return q.CountCashBalancesPage(ctx, sqlcdb.CountCashBalancesPageParams{
				AccountID:  accountID,
				Currency:   currency,
				SearchTerm: searchTerm,
				DateFrom:   dateFrom,
				DateTo:     dateTo,
			})
		},
		func(limit, offset int64) ([]sqlcdb.ListCashBalancesPageRow, error) {
			return q.ListCashBalancesPage(ctx, sqlcdb.ListCashBalancesPageParams{
				AccountID:  accountID,
				Currency:   currency,
				SearchTerm: searchTerm,
				DateFrom:   dateFrom,
				DateTo:     dateTo,
				SortKey:    sortKey,
				Limit:      limit,
				Offset:     offset,
			})
		},
		func(r sqlcdb.ListCashBalancesPageRow) CashBalance {
			return cashRowToBalance(r.ID, r.AccountID, r.AccountName, r.AsOfDate, r.Currency, r.BalanceMinor, r.Notes, r.CreatedAt, r.UpdatedAt)
		},
	)
}

func GetCashBalance(ctx context.Context, q *sqlcdb.Queries, id int64) (*CashBalance, error) {
	r, err := q.GetCashBalance(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := cashRowToBalance(r.ID, r.AccountID, r.AccountName, r.AsOfDate, r.Currency, r.BalanceMinor, r.Notes, r.CreatedAt, r.UpdatedAt)
	return &v, nil
}

func prepareCashBalance(ctx context.Context, q *sqlcdb.Queries, data *CashBalanceInput) (int64, error) {
	if err := data.Normalize(); err != nil {
		return 0, err
	}
	if err := requireAccountExists(ctx, q, data.AccountID); err != nil {
		return 0, err
	}
	return DecimalToScaledIntExact(data.Balance, ScaleMinor)
}

func CreateCashBalance(ctx context.Context, q *sqlcdb.Queries, data CashBalanceInput) (*CashBalance, error) {
	minor, err := prepareCashBalance(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	row, err := q.CreateCashBalance(ctx, sqlcdb.CreateCashBalanceParams{
		AccountID: data.AccountID, AsOfDate: data.AsOfDate, Currency: data.Currency,
		BalanceMinor: minor, Notes: data.Notes,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("A cash balance already exists for this account, currency (%s), and date (%s).", data.Currency, data.AsOfDate)
		}
		return nil, err
	}
	return GetCashBalance(ctx, q, row.ID)
}

func UpdateCashBalance(ctx context.Context, q *sqlcdb.Queries, id int64, data CashBalanceInput) (*CashBalance, error) {
	minor, err := prepareCashBalance(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	res, err := q.UpdateCashBalance(ctx, sqlcdb.UpdateCashBalanceParams{
		AccountID: data.AccountID, AsOfDate: data.AsOfDate, Currency: data.Currency,
		BalanceMinor: minor, Notes: data.Notes, ID: id,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("A cash balance already exists for this account, currency (%s), and date (%s).", data.Currency, data.AsOfDate)
		}
		return nil, err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return nil, notFoundErr("Cash balance %d not found.", id)
	}
	return GetCashBalance(ctx, q, id)
}

func DeleteCashBalance(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteCashBalance(ctx, id)
	if err != nil {
		return err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return notFoundErr("Cash balance %d not found.", id)
	}
	return nil
}
