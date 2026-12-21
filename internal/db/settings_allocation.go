package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

type TargetAllocationSettings struct {
	InvestmentsPct decimal.Decimal
	BondsPct       decimal.Decimal
	CashPct        decimal.Decimal
	Configured     bool
}

func (s TargetAllocationSettings) Sum() decimal.Decimal {
	return s.InvestmentsPct.Add(s.BondsPct).Add(s.CashPct)
}

func (s TargetAllocationSettings) Valid() bool {
	if s.InvestmentsPct.IsNegative() || s.BondsPct.IsNegative() || s.CashPct.IsNegative() {
		return false
	}
	return s.Sum().Equal(decimal.NewFromInt(100))
}

func DefaultTargetAllocationSettings() TargetAllocationSettings {
	return TargetAllocationSettings{}
}

type TargetAllocationUpdate struct {
	InvestmentsPct decimal.Decimal
	BondsPct       decimal.Decimal
	CashPct        decimal.Decimal
}

func (u TargetAllocationUpdate) Sum() decimal.Decimal {
	return u.InvestmentsPct.Add(u.BondsPct).Add(u.CashPct)
}

func (u TargetAllocationUpdate) Validate() error {
	for _, v := range []struct {
		name  string
		value decimal.Decimal
	}{
		{"investments_pct", u.InvestmentsPct},
		{"bonds_pct", u.BondsPct},
		{"cash_pct", u.CashPct},
	} {
		if v.value.IsNegative() {
			return fmt.Errorf("%s must be non-negative", v.name)
		}
	}
	sum := u.Sum()
	if !sum.Equal(decimal.NewFromInt(100)) {
		return fmt.Errorf("target percentages must sum to 100%% (got %s%%)", sum.String())
	}
	return nil
}

func parseTargetPct(raw string) (decimal.Decimal, bool) {
	d, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}

func LoadTargetAllocationSettings(ctx context.Context, q *sqlcdb.Queries) (TargetAllocationSettings, error) {
	if q == nil {
		return DefaultTargetAllocationSettings(), nil
	}
	keys := []string{KeyInvestmentsPct, KeyBondsPct, KeyCashPct}
	values := make([]decimal.Decimal, 3)
	for i, key := range keys {
		row, err := q.GetAppSetting(ctx, key)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) || sqlutil.IsNoSuchTable(err) {
				return DefaultTargetAllocationSettings(), nil
			}
			return TargetAllocationSettings{}, fmt.Errorf("load %s: %w", key, err)
		}
		d, ok := parseTargetPct(row.Value)
		if !ok {
			return DefaultTargetAllocationSettings(), nil
		}
		values[i] = d
	}
	settings := TargetAllocationSettings{
		InvestmentsPct: values[0],
		BondsPct:       values[1],
		CashPct:        values[2],
		Configured:     true,
	}
	if !settings.Valid() {
		return DefaultTargetAllocationSettings(), nil
	}
	return settings, nil
}

func SaveTargetAllocationSettings(ctx context.Context, q *sqlcdb.Queries, update TargetAllocationUpdate) (TargetAllocationSettings, error) {
	if err := update.Validate(); err != nil {
		return TargetAllocationSettings{}, err
	}
	now := utcNowISO()
	for _, kv := range []struct {
		k, v string
	}{
		{KeyInvestmentsPct, update.InvestmentsPct.String()},
		{KeyBondsPct, update.BondsPct.String()},
		{KeyCashPct, update.CashPct.String()},
	} {
		if err := upsertSetting(ctx, q, kv.k, kv.v, false, now); err != nil {
			return TargetAllocationSettings{}, fmt.Errorf("save setting %q: %w", kv.k, err)
		}
	}
	return TargetAllocationSettings{
		InvestmentsPct: update.InvestmentsPct,
		BondsPct:       update.BondsPct,
		CashPct:        update.CashPct,
		Configured:     true,
	}, nil
}
