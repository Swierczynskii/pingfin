package etl

import (
	"context"
	"database/sql"
	"strings"

	pdb "pingfin/internal/db"
	"pingfin/internal/sqlutil"
)

func ResolveProviderChain(instrument MarketInstrument, _ pdb.MarketDataSettings, yfinanceAvailable bool) []MarketDataSource {
	if instrument.PreferredProvider == PreferredManual {
		return []MarketDataSource{}
	}
	if yfinanceAvailable {
		return []MarketDataSource{SourceYFinance}
	}
	return []MarketDataSource{}
}

type priceDateBounds struct {
	minDate string
	maxDate string
	has     bool
}

func getPriceDateBounds(ctx context.Context, db *sql.DB, instrumentID int64) (priceDateBounds, error) {
	var minDate, maxDate sql.NullString
	err := db.QueryRowContext(ctx,
		"SELECT MIN(price_date), MAX(price_date) FROM market_prices WHERE instrument_id = ?", instrumentID,
	).Scan(&minDate, &maxDate)
	if err != nil {
		return priceDateBounds{}, err
	}
	if !minDate.Valid || !maxDate.Valid || strings.TrimSpace(minDate.String) == "" || strings.TrimSpace(maxDate.String) == "" {
		return priceDateBounds{}, nil
	}
	return priceDateBounds{
		minDate: strings.TrimSpace(minDate.String),
		maxDate: strings.TrimSpace(maxDate.String),
		has:     true,
	}, nil
}

type marketDB interface {
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func upsertPrices(ctx context.Context, db marketDB, instrumentID int64, prices []PriceBar, fetchedAt string) (int64, error) {
	if len(prices) == 0 {
		return 0, nil
	}
	stmt, err := db.PrepareContext(ctx, `
		INSERT INTO market_prices (
			instrument_id, price_date, open_micros, high_micros, low_micros,
			close_micros, volume, currency, source, fetched_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (instrument_id, price_date) DO UPDATE SET
			open_micros = excluded.open_micros,
			high_micros = excluded.high_micros,
			low_micros = excluded.low_micros,
			close_micros = excluded.close_micros,
			volume = excluded.volume,
			currency = excluded.currency,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, bar := range prices {
		if _, err := stmt.ExecContext(ctx, instrumentID, bar.PriceDate,
			sqlutil.NullInt64(bar.OpenMicros), sqlutil.NullInt64(bar.HighMicros), sqlutil.NullInt64(bar.LowMicros),
			bar.CloseMicros, sqlutil.NullInt64(bar.Volume), bar.Currency, string(bar.Source), fetchedAt); err != nil {
			return 0, err
		}
	}
	return int64(len(prices)), nil
}

func upsertDividends(ctx context.Context, db marketDB, instrumentID int64, dividends []DividendEvent, fetchedAt string) (int64, error) {
	if len(dividends) == 0 {
		return 0, nil
	}
	stmt, err := db.PrepareContext(ctx, `
		INSERT INTO market_dividends (
			instrument_id, ex_date, amount_micros, currency, source, fetched_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (instrument_id, ex_date) DO UPDATE SET
			amount_micros = excluded.amount_micros,
			currency = excluded.currency,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, d := range dividends {
		if _, err := stmt.ExecContext(ctx, instrumentID, d.ExDate, d.AmountMicros, d.Currency, string(d.Source), fetchedAt); err != nil {
			return 0, err
		}
	}
	return int64(len(dividends)), nil
}

func upsertSplits(ctx context.Context, db marketDB, instrumentID int64, splits []SplitEvent, fetchedAt string) (int64, error) {
	if len(splits) == 0 {
		return 0, nil
	}
	stmt, err := db.PrepareContext(ctx, `
		INSERT INTO market_splits (
			instrument_id, split_date, ratio_e6, source, fetched_at
		) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (instrument_id, split_date) DO UPDATE SET
			ratio_e6 = excluded.ratio_e6,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, s := range splits {
		if _, err := stmt.ExecContext(ctx, instrumentID, s.SplitDate, s.RatioE6, string(s.Source), fetchedAt); err != nil {
			return 0, err
		}
	}
	return int64(len(splits)), nil
}

func persistBenchmarkPrices(ctx context.Context, db *sql.DB, benchmarkKey, symbol string, prices []PriceBar, fetchedAt string, replaceExisting bool) (int64, error) {
	valid := make([]PriceBar, 0, len(prices))
	for _, bar := range prices {
		ccy := strings.ToUpper(strings.TrimSpace(bar.Currency))
		if bar.CloseMicros <= 0 || len(ccy) != 3 {
			continue
		}
		bar.Currency = ccy
		valid = append(valid, bar)
	}
	if len(valid) == 0 {
		return 0, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if replaceExisting {
		if _, err := tx.ExecContext(ctx, "DELETE FROM benchmark_prices WHERE benchmark_key = ?", benchmarkKey); err != nil {
			return 0, err
		}
	}
	cleanSymbol := strings.TrimSpace(symbol)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO benchmark_prices (
			benchmark_key, symbol, price_date, close_micros, currency, source, fetched_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (benchmark_key, price_date) DO UPDATE SET
			symbol = excluded.symbol,
			close_micros = excluded.close_micros,
			currency = excluded.currency,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	var written int64
	for _, bar := range valid {
		if _, err := stmt.ExecContext(ctx, benchmarkKey, cleanSymbol, bar.PriceDate, bar.CloseMicros, bar.Currency, string(bar.Source), fetchedAt); err != nil {
			return 0, err
		}
		written++
	}
	if err := stmt.Close(); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return written, nil
}

func persistInstrumentMarketData(ctx context.Context, db *sql.DB, instrumentID int64, result *ProviderFetchResult, fetchedAt string, persistedYFSymbol *string) (pricesWritten, divWritten, splitsWritten int64, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	pricesWritten, err = upsertPrices(ctx, tx, instrumentID, result.Prices, fetchedAt)
	if err == nil {
		divWritten, err = upsertDividends(ctx, tx, instrumentID, result.Dividends, fetchedAt)
	}
	if err == nil {
		splitsWritten, err = upsertSplits(ctx, tx, instrumentID, result.Splits, fetchedAt)
	}
	if err == nil && persistedYFSymbol != nil {
		_, err = tx.ExecContext(ctx,
			"UPDATE instruments SET yfinance_symbol = ?, updated_at = ? WHERE id = ?",
			*persistedYFSymbol, fetchedAt, instrumentID)
	}
	if err != nil {
		return 0, 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, 0, err
	}
	return pricesWritten, divWritten, splitsWritten, nil
}
