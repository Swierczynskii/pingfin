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

type AccountInput struct {
	Name        string
	Broker      string
	AccountType string
	TaxWrapper  string
	Currency    string
	Notes       string
	Active      *bool
}

func (a AccountInput) IsActive() bool {
	if a.Active == nil {
		return true
	}
	return *a.Active
}

func (a *AccountInput) Normalize() error {
	var err error
	if a.Name, err = CleanRequiredText(a.Name, "name"); err != nil {
		return err
	}
	if a.Broker, err = CleanRequiredText(a.Broker, "broker"); err != nil {
		return err
	}
	a.AccountType = strings.ToUpper(strings.TrimSpace(a.AccountType))
	if !slices.Contains(AccountTypes, a.AccountType) {
		return validationErr("account_type must be one of %s.", strings.Join(AccountTypes, ", "))
	}
	if strings.TrimSpace(a.TaxWrapper) == "" {
		a.TaxWrapper = "STANDARD"
	} else {
		a.TaxWrapper = strings.ToUpper(strings.TrimSpace(a.TaxWrapper))
	}
	if !slices.Contains(TaxWrappers, a.TaxWrapper) {
		return validationErr("tax_wrapper must be one of %s.", strings.Join(TaxWrappers, ", "))
	}
	if strings.TrimSpace(a.Currency) == "" {
		a.Currency = "PLN"
	} else if a.Currency, err = CleanCurrency(a.Currency); err != nil {
		return err
	}
	a.Notes = strings.TrimSpace(a.Notes)
	return nil
}

type Account struct {
	ID          int64
	Name        string
	Broker      string
	AccountType string
	TaxWrapper  string
	Currency    string
	Notes       string
	IsArchived  bool
	Active      bool
	CreatedAt   string
	UpdatedAt   string
}

type AccountPageFilter struct {
	Search      string
	AccountType string
	TaxWrapper  string
	Active      string
	SortKey     string
}

func rowToAccount(r sqlcdb.Account) Account {
	return Account{
		ID: r.ID, Name: r.Name, Broker: r.Broker, AccountType: r.AccountType,
		TaxWrapper: r.TaxWrapper, Currency: r.Currency, Notes: r.Notes,
		IsArchived: r.IsArchived != 0, Active: r.IsArchived == 0,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func ListAccounts(ctx context.Context, q *sqlcdb.Queries, activeOnly bool) ([]Account, error) {
	var rows []sqlcdb.Account
	var err error
	if activeOnly {
		rows, err = q.ListActiveAccounts(ctx)
	} else {
		rows, err = q.ListAccounts(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Account, len(rows))
	for i, r := range rows {
		out[i] = rowToAccount(r)
	}
	return out, nil
}

func ListAccountsPage(ctx context.Context, q *sqlcdb.Queries, f AccountPageFilter, pp PageParams) ([]Account, int64, int64, error) {
	searchTerm := sqlutil.OptStrArg(f.Search)
	accountType := sqlutil.OptStrArg(strings.ToUpper(f.AccountType))
	taxWrapper := sqlutil.OptStrArg(strings.ToUpper(f.TaxWrapper))
	var isArchived sql.NullInt64
	switch strings.ToLower(strings.TrimSpace(f.Active)) {
	case "active", "true", "1":
		isArchived = sql.NullInt64{Int64: 0, Valid: true}
	case "archived", "false", "0":
		isArchived = sql.NullInt64{Int64: 1, Valid: true}
	}
	sortKey := strings.ToLower(strings.TrimSpace(f.SortKey))
	return paginatePage(
		pp,
		func() (int64, error) {
			return q.CountAccountsPage(ctx, sqlcdb.CountAccountsPageParams{
				SearchTerm:  searchTerm,
				AccountType: accountType,
				TaxWrapper:  taxWrapper,
				IsArchived:  isArchived,
			})
		},
		func(limit, offset int64) ([]sqlcdb.Account, error) {
			return q.ListAccountsPage(ctx, sqlcdb.ListAccountsPageParams{
				SearchTerm:  searchTerm,
				AccountType: accountType,
				TaxWrapper:  taxWrapper,
				IsArchived:  isArchived,
				SortKey:     sortKey,
				Limit:       limit,
				Offset:      offset,
			})
		},
		rowToAccount,
	)
}

func GetAccount(ctx context.Context, q *sqlcdb.Queries, id int64) (*Account, error) {
	r, err := q.GetAccount(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a := rowToAccount(r)
	return &a, nil
}

func CreateAccount(ctx context.Context, q *sqlcdb.Queries, data AccountInput) (*Account, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	isArchived := int64(0)
	if !data.IsActive() {
		isArchived = 1
	}
	r, err := q.CreateAccount(ctx, sqlcdb.CreateAccountParams{
		Name: data.Name, Broker: data.Broker, AccountType: data.AccountType,
		TaxWrapper: data.TaxWrapper, Currency: data.Currency, Notes: data.Notes,
		IsArchived: isArchived,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("An account named '%s' already exists.", data.Name)
		}
		return nil, err
	}
	a := rowToAccount(r)
	return &a, nil
}

func UpdateAccount(ctx context.Context, q *sqlcdb.Queries, id int64, data AccountInput) (*Account, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	isArchived := int64(0)
	if !data.IsActive() {
		isArchived = 1
	}
	res, err := q.UpdateAccount(ctx, sqlcdb.UpdateAccountParams{
		Name: data.Name, Broker: data.Broker, AccountType: data.AccountType,
		TaxWrapper: data.TaxWrapper, Currency: data.Currency, Notes: data.Notes,
		IsArchived: isArchived, ID: id,
	})
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return nil, conflictErr("An account named '%s' already exists.", data.Name)
		}
		return nil, err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return nil, notFoundErr("Account %d not found.", id)
	}
	return GetAccount(ctx, q, id)
}

func DeleteAccount(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteAccount(ctx, id)
	if err != nil {
		if sqlutil.IsConstraintErr(err) {
			return conflictErr("Cannot delete this account because it is referenced by existing transactions, cash balances, or bonds.")
		}
		return err
	}
	if sqlutil.RowsAffected(res) == 0 {
		return notFoundErr("Account %d not found.", id)
	}
	return nil
}

func DeleteAccountCascade(ctx context.Context, mgr *DBManager, id int64) error {
	return mgr.WithTx(ctx, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		if err := q.DeleteAccountTransactions(ctx, id); err != nil {
			return err
		}
		if err := q.DeleteAccountCashBalances(ctx, id); err != nil {
			return err
		}
		if err := q.DeleteAccountBondPurchases(ctx, sqlutil.NullInt64(&id)); err != nil {
			return err
		}
		res, err := q.DeleteAccount(ctx, id)
		if err != nil {
			if sqlutil.IsConstraintErr(err) {
				return conflictErr("Cannot delete this account because it is referenced by existing transactions, cash balances, or bonds.")
			}
			return err
		}
		if sqlutil.RowsAffected(res) == 0 {
			return notFoundErr("Account %d not found.", id)
		}
		return nil
	})
}
