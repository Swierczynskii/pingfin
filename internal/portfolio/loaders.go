package portfolio

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

func loadInstruments(ctx context.Context, q *sqlcdb.Queries) (map[int64]instrumentRow, error) {
	rows, err := q.ListInstruments(ctx)
	if err != nil {
		return nil, fmt.Errorf("list instruments: %w", err)
	}
	out := make(map[int64]instrumentRow, len(rows))
	for _, r := range rows {
		unit := r.QuantityUnit
		if unit == "" {
			unit = "UNIT"
		}
		out[r.ID] = instrumentRow{
			id:           r.ID,
			isin:         sqlutil.StringPtr(r.Isin),
			exchangeMIC:  r.ExchangeMic,
			ticker:       r.Ticker,
			name:         r.Name,
			assetClass:   r.AssetClass,
			currency:     r.Currency,
			quantityUnit: unit,
		}
	}
	return out, nil
}

func loadTransactions(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, accountID *int64, wrapper string, instrumentID *int64) ([]txRow, error) {
	var wrapperArg any
	if wrapper != "ALL" && wrapper != "" {
		wrapperArg = wrapper
	}
	rows, err := q.ListPortfolioTransactions(ctx, sqlcdb.ListPortfolioTransactionsParams{
		TradeDate:    timeutil.FormatISODate(asOf),
		AccountID:    sqlutil.OptIntArg(accountID),
		TaxWrapper:   wrapperArg,
		InstrumentID: sqlutil.OptIntArg(instrumentID),
	})
	if err != nil {
		return nil, fmt.Errorf("list portfolio transactions: %w", err)
	}
	txs := make([]txRow, 0, len(rows))
	for _, r := range rows {
		d, err := parseDate(r.TradeDate)
		if err != nil {
			return nil, err
		}
		tx := txRow{
			id: r.ID, accountID: r.AccountID, accountName: r.AccountName, taxWrapper: r.TaxWrapper,
			instrumentID: sqlutil.Int64Ptr(r.InstrumentID),
			txType:       r.TxType, tradeDate: d,
			quantity:    money.ScaledIntToDecimal(r.QuantityE8, money.ScaleE8),
			unitPrice:   money.ScaledIntToDecimal(r.UnitPriceMicros, money.ScaleMicros),
			grossAmount: money.ScaledIntToDecimal(r.GrossAmountMinor, money.ScaleMinor),
			fee:         money.ScaledIntToDecimal(r.FeeMinor, money.ScaleMinor),
			tax:         money.ScaledIntToDecimal(r.TaxMinor, money.ScaleMinor),
			netAmount:   money.ScaledIntToDecimal(r.NetAmountMinor, money.ScaleMinor),
			currency:    r.Currency, notes: r.Notes,
		}
		if r.FxRateE6.Valid {
			v := money.ScaledIntToDecimal(r.FxRateE6.Int64, money.ScaleE6)
			tx.fxRate = &v
		}
		txs = append(txs, tx)
	}
	sort.SliceStable(txs, func(i, j int) bool {
		if !txs[i].tradeDate.Equal(txs[j].tradeDate) {
			return txs[i].tradeDate.Before(txs[j].tradeDate)
		}
		if txTypeOrd(txTypeOrder, txs[i].txType) != txTypeOrd(txTypeOrder, txs[j].txType) {
			return txTypeOrd(txTypeOrder, txs[i].txType) < txTypeOrd(txTypeOrder, txs[j].txType)
		}
		return txs[i].id < txs[j].id
	})
	return txs, nil
}

func txTypeOrd(m map[string]int, k string) int {
	if v, ok := m[k]; ok {
		return v
	}
	return 99
}

func loadSplits(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) (map[int64][]splitEvent, error) {
	rows, err := q.ListMarketSplitsUpTo(ctx, timeutil.FormatISODate(asOf))
	if err != nil {
		return nil, fmt.Errorf("list market splits: %w", err)
	}
	out := map[int64][]splitEvent{}
	for _, r := range rows {
		d, err := parseDate(r.SplitDate)
		if err != nil {
			return nil, err
		}
		out[r.InstrumentID] = append(out[r.InstrumentID], splitEvent{
			date: d, ratio: money.ScaledIntToDecimal(r.RatioE6, money.ScaleE6),
		})
	}
	return out, nil
}

func instrumentIDsOf(txs []txRow) []int64 {
	seen := map[int64]bool{}
	for _, tx := range txs {
		if tx.instrumentID != nil {
			seen[*tx.instrumentID] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}
