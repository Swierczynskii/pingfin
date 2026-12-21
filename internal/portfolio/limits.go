package portfolio

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

type IKZELimitMode string

const (
	IKZELimitModeStandard IKZELimitMode = "standard"
	IKZELimitModeJDG      IKZELimitMode = "jdg"
)

type StatutoryContributionLimits struct {
	IKE          decimal.Decimal
	IKZEStandard decimal.Decimal
	IKZEJDG      decimal.Decimal
}

func limitPLN(minor int64) decimal.Decimal {
	return money.ScaledIntToDecimal(minor, money.ScaleMinor)
}

var statutoryContributionLimits = map[int]StatutoryContributionLimits{
	2024: {IKE: limitPLN(2_347_200), IKZEStandard: limitPLN(938_880), IKZEJDG: limitPLN(1_408_320)},
	2025: {IKE: limitPLN(2_601_900), IKZEStandard: limitPLN(1_040_760), IKZEJDG: limitPLN(1_561_140)},
	2026: {IKE: limitPLN(2_826_000), IKZEStandard: limitPLN(1_130_400), IKZEJDG: limitPLN(1_695_600)},
}

func StatutoryLimitsForYear(year int) (StatutoryContributionLimits, bool) {
	v, ok := statutoryContributionLimits[year]
	return v, ok
}

type LimitOptions struct {
	AsOfDate        *time.Time
	IKZEMode        string
	IKECustomLimit  *decimal.Decimal
	IKZECustomLimit *decimal.Decimal
}

type ContributionLimitStatus struct {
	Wrapper     string
	Year        int
	Limit       decimal.Decimal
	Contributed decimal.Decimal
	Remaining   decimal.Decimal
	PercentUsed decimal.Decimal
	OverLimit   bool
}

type ContributionLimits struct {
	Year     int
	HasIKE   bool
	HasIKZE  bool
	IKE      ContributionLimitStatus
	IKZE     ContributionLimitStatus
	IKZEMode IKZELimitMode
}

func (c ContributionLimits) Visible() bool {
	return c.HasIKE || c.HasIKZE
}

func normalizeIKZELimitMode(raw string) IKZELimitMode {
	if strings.EqualFold(strings.TrimSpace(raw), string(IKZELimitModeJDG)) {
		return IKZELimitModeJDG
	}
	return IKZELimitModeStandard
}

func resolveContributionLimits(year int, mode IKZELimitMode, ikeCustom, ikzeCustom *decimal.Decimal) (decimal.Decimal, decimal.Decimal) {
	if limits, ok := statutoryContributionLimits[year]; ok {
		ikze := limits.IKZEStandard
		if mode == IKZELimitModeJDG {
			ikze = limits.IKZEJDG
		}
		return limits.IKE, ikze
	}
	ike := decZero
	if ikeCustom != nil && ikeCustom.GreaterThanOrEqual(decZero) {
		ike = *ikeCustom
	}
	ikze := decZero
	if ikzeCustom != nil && ikzeCustom.GreaterThanOrEqual(decZero) {
		ikze = *ikzeCustom
	}
	return ike, ikze
}

func buildContributionLimitStatus(wrapper string, year int, limit, contributed decimal.Decimal) ContributionLimitStatus {
	contributed = quantizeMoney(contributed)
	remaining := quantizeMoney(limit.Sub(contributed))
	percentUsed := decZero
	over := false
	if limit.GreaterThan(decZero) {
		percentUsed = quantizePct(contributed.Div(limit).Mul(decHundred))
		over = contributed.GreaterThanOrEqual(limit)
	}
	return ContributionLimitStatus{
		Wrapper:     wrapper,
		Year:        year,
		Limit:       quantizeMoney(limit),
		Contributed: contributed,
		Remaining:   remaining,
		PercentUsed: percentUsed,
		OverLimit:   over,
	}
}

func convertDepositToPLN(tx txRow, fx *fxConverter) decimal.Decimal {
	if tx.currency == "PLN" {
		return tx.netAmount
	}
	if tx.fxRate != nil && tx.fxRate.GreaterThan(decZero) {
		return tx.netAmount.Mul(*tx.fxRate)
	}
	if fx == nil {
		return decZero
	}
	return fx.convert(tx.netAmount, tx.currency, "PLN", tx.tradeDate, nil)
}

func isBrokerageOrCashAccountType(accountType string) bool {
	return accountType == "BROKERAGE" || accountType == "CASH"
}

func isLimitWrapper(raw string) bool {
	w := strings.ToUpper(strings.TrimSpace(raw))
	return w == "IKE" || w == "IKZE"
}

func depositContributionsByWrapper(ctx context.Context, q *sqlcdb.Queries, asOf, yearStart time.Time, accounts map[int64]sqlcdb.Account, fx *fxConverter) (decimal.Decimal, decimal.Decimal, error) {
	ike := decZero
	ikze := decZero
	for _, wrapper := range []string{"IKE", "IKZE"} {
		txs, err := loadTransactions(ctx, q, asOf, nil, wrapper, nil)
		if err != nil {
			return decZero, decZero, err
		}
		for _, tx := range txs {
			if tx.txType != "DEPOSIT" {
				continue
			}
			if tx.tradeDate.Before(yearStart) || tx.tradeDate.After(asOf) {
				continue
			}
			account, ok := accounts[tx.accountID]
			if !ok || !isBrokerageOrCashAccountType(account.AccountType) {
				continue
			}
			pln := convertDepositToPLN(tx, fx)
			if wrapper == "IKE" {
				ike = ike.Add(pln)
			} else {
				ikze = ikze.Add(pln)
			}
		}
	}
	return ike, ikze, nil
}

func bondContributionsByWrapper(ctx context.Context, q *sqlcdb.Queries, asOf, yearStart time.Time, accounts map[int64]sqlcdb.Account) (decimal.Decimal, decimal.Decimal, bool, bool, error) {
	ike := decZero
	ikze := decZero
	hasIKE := false
	hasIKZE := false
	rows, err := q.ListBondPurchases(ctx)
	if err != nil {
		return decZero, decZero, false, false, fmt.Errorf("list bond purchases: %w", err)
	}
	for _, row := range rows {
		wrapper := strings.ToUpper(strings.TrimSpace(row.TaxWrapper))
		if !isLimitWrapper(wrapper) {
			continue
		}
		if wrapper == "IKE" {
			hasIKE = true
		} else {
			hasIKZE = true
		}
		purchaseDate, err := parseDate(row.PurchaseDate)
		if err != nil {
			return decZero, decZero, false, false, err
		}
		if purchaseDate.Before(yearStart) || purchaseDate.After(asOf) {
			continue
		}
		if row.AccountID.Valid {
			account, ok := accounts[row.AccountID.Int64]
			if ok && account.IsArchived == 0 && isBrokerageOrCashAccountType(account.AccountType) && account.TaxWrapper == wrapper {
				continue
			}
		}
		value := limitPLN(row.PurchasePriceMinor * row.Quantity)
		if wrapper == "IKE" {
			ike = ike.Add(value)
		} else {
			ikze = ikze.Add(value)
		}
	}
	return ike, ikze, hasIKE, hasIKZE, nil
}

func ComputeContributionLimits(ctx context.Context, q *sqlcdb.Queries, opts LimitOptions) (*ContributionLimits, error) {
	asOf := normalizeAsOf(opts.AsOfDate)
	year := asOf.Year()
	yearStart := dateOnly(time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC))
	mode := normalizeIKZELimitMode(opts.IKZEMode)
	result := &ContributionLimits{Year: year, IKZEMode: mode}
	if q == nil {
		ikeLimit, ikzeLimit := resolveContributionLimits(year, mode, opts.IKECustomLimit, opts.IKZECustomLimit)
		result.IKE = buildContributionLimitStatus("IKE", year, ikeLimit, decZero)
		result.IKZE = buildContributionLimitStatus("IKZE", year, ikzeLimit, decZero)
		return result, nil
	}
	accountRows, err := q.ListAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	accounts := make(map[int64]sqlcdb.Account, len(accountRows))
	for _, a := range accountRows {
		accounts[a.ID] = a
		switch strings.ToUpper(strings.TrimSpace(a.TaxWrapper)) {
		case "IKE":
			result.HasIKE = true
		case "IKZE":
			result.HasIKZE = true
		}
	}
	fx, err := loadFXConverter(ctx, q, asOf)
	if err != nil {
		return nil, err
	}
	ikeDeposits, ikzeDeposits, err := depositContributionsByWrapper(ctx, q, asOf, yearStart, accounts, fx)
	if err != nil {
		return nil, err
	}
	ikeBonds, ikzeBonds, bondHasIKE, bondHasIKZE, err := bondContributionsByWrapper(ctx, q, asOf, yearStart, accounts)
	if err != nil {
		return nil, err
	}
	if bondHasIKE {
		result.HasIKE = true
	}
	if bondHasIKZE {
		result.HasIKZE = true
	}
	ikeLimit, ikzeLimit := resolveContributionLimits(year, mode, opts.IKECustomLimit, opts.IKZECustomLimit)
	result.IKE = buildContributionLimitStatus("IKE", year, ikeLimit, ikeDeposits.Add(ikeBonds))
	result.IKZE = buildContributionLimitStatus("IKZE", year, ikzeLimit, ikzeDeposits.Add(ikzeBonds))
	return result, nil
}
