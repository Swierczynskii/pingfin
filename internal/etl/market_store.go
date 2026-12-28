package etl

import (
	"context"
	"database/sql"
	"strings"

	pdb "pingfin/internal/db"
	"pingfin/internal/sqlutil"
)

func stooqConfigFromSettings(s pdb.MarketDataSettings) StooqConfig {
	base := strings.TrimSpace(s.StooqBaseURL)
	if base == "" {
		base = DefaultStooqBaseURL
	}
	return StooqConfig{Enabled: true, BaseURL: base, APIKey: strings.TrimSpace(s.StooqAPIKey), Timeout: DefaultStooqTimeout}
}

func ResolveProviderChain(instrument MarketInstrument, settings pdb.MarketDataSettings, yfinanceAvailable bool) []MarketDataSource {
	switch instrument.PreferredProvider {
	case PreferredManual:
		return []MarketDataSource{}
	case PreferredYFinance:
		if yfinanceAvailable {
			return []MarketDataSource{SourceYFinance}
		}
		return []MarketDataSource{}
	case PreferredStooq:
		return []MarketDataSource{SourceStooq}
	}
	switch settings.MarketDataProvider {
	case pdb.ProviderYfinance:
		if yfinanceAvailable {
			return []MarketDataSource{SourceYFinance}
		}
		return []MarketDataSource{}
	case pdb.ProviderStooq:
		return []MarketDataSource{SourceStooq}
	case pdb.ProviderStooqWithYfinanceFallback:
		if yfinanceAvailable {
			return []MarketDataSource{SourceStooq, SourceYFinance}
		}
		return []MarketDataSource{SourceStooq}
	default:
		if yfinanceAvailable {
			return []MarketDataSource{SourceYFinance, SourceStooq}
		}
		return []MarketDataSource{SourceStooq}
	}
}

func getLastPriceDate(ctx context.Context, db *sql.DB, instrumentID int64) (string, bool, error) {
	var maxDate sql.NullString
	err := db.QueryRowContext(ctx,
		"SELECT MAX(price_date) AS max_date FROM market_prices WHERE instrument_id = ?", instrumentID,
	).Scan(&maxDate)
	if err != nil {
		return "", false, err
	}
	if !maxDate.Valid || strings.TrimSpace(maxDate.String) == "" {
		return "", false, nil
	}
	return strings.TrimSpace(maxDate.String), true, nil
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

func persistBenchmarkPrices(ctx context.Context, db *sql.DB, benchmarkKey string, prices []PriceBar, fetchedAt string) (int64, error) {
	if len(prices) == 0 {
		return 0, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO benchmark_prices (
			benchmark_key, price_date, close_micros, currency, source, fetched_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (benchmark_key, price_date) DO UPDATE SET
			close_micros = excluded.close_micros,
			currency = excluded.currency,
			source = excluded.source,
			fetched_at = excluded.fetched_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	var written int64
	for _, bar := range prices {
		ccy := strings.ToUpper(strings.TrimSpace(bar.Currency))
		if bar.CloseMicros <= 0 || len(ccy) != 3 {
			continue
		}
		if _, err := stmt.ExecContext(ctx, benchmarkKey, bar.PriceDate, bar.CloseMicros, ccy, string(bar.Source), fetchedAt); err != nil {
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
