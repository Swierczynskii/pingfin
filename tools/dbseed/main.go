package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"pingfin/internal/db"
	"pingfin/internal/etl"
	"pingfin/internal/testdb"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "dbseed:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("dbseed", flag.ContinueOnError)
	ifMissing := fs.Bool("if-missing", false, "keep an existing seeded database instead of recreating it")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "Usage: dbseed [--if-missing] [path]")
		_, _ = fmt.Fprintln(fs.Output(), "\nCreate a deterministic synthetic PingFin database (default path: $PINGFIN_DB_PATH or data/dev.db).")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: dbseed [--if-missing] [path]")
	}
	path := "data/dev.db"
	if v := os.Getenv("PINGFIN_DB_PATH"); v != "" {
		path = v
	}
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	if *ifMissing {
		if _, err := os.Stat(path); err == nil {
			_, _ = fmt.Fprintf(stdout, "Seeded database already exists: %s\n", path)
			return nil
		}
	}
	if err := testdb.Create(ctx, path); err != nil {
		return err
	}
	if err := seedDevExtras(ctx, path); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Seeded %s (as of %s)\n", path, testdb.AsOf)
	return nil
}

func seedDevExtras(ctx context.Context, path string) error {
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		return fmt.Errorf("dbseed: open %s: %w", path, err)
	}
	defer func() { _ = mgr.Close() }()

	tx, err := mgr.DB().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("dbseed: begin dev extras: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmts := []struct {
		name string
		sql  string
	}{
		{
			name: "clear synthetic benchmark prices",
			sql:  `DELETE FROM benchmark_prices`,
		},
		{
			name: "crypto instruments",
			sql: `INSERT INTO instruments (id, isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol, preferred_provider, created_at, updated_at) VALUES
				(11, NULL, 'XXXX', 'BITCOIN', 'Bitcoin', 'CRYPTO', 'PLN', NULL, 'AUTO', '2024-01-10T09:00:00Z', '2024-06-30T09:00:00Z'),
				(12, NULL, 'XXXX', 'ETH', 'Ethereum', 'CRYPTO', 'USD', NULL, 'AUTO', '2024-02-15T09:00:00Z', '2024-06-30T09:00:00Z')`,
		},
		{
			name: "crypto transactions",
			sql: `INSERT INTO transactions (id, account_id, instrument_id, tx_type, trade_date, settlement_date, quantity_e8, unit_price_micros, gross_amount_minor, fee_minor, tax_minor, net_amount_minor, currency, fx_rate_e6, source, external_id, import_hash, notes, created_at, updated_at) VALUES
				(28, 1, 11, 'BUY', '2024-01-10', '2024-01-10', 5000000, 180000000000, 900000, 1000, 0, 901000, 'PLN', NULL, 'MANUAL', NULL, NULL, 'Zakup BTC', '2024-01-10T09:00:00Z', '2024-01-10T09:00:00Z'),
				(29, 4, 12, 'BUY', '2024-02-15', '2024-02-15', 50000000, 2800000000, 140000, 500, 0, 140500, 'USD', NULL, 'MANUAL', NULL, NULL, 'ETH spot', '2024-02-15T09:00:00Z', '2024-02-15T09:00:00Z')`,
		},
		{
			name: "crypto market prices",
			sql: `INSERT INTO market_prices (instrument_id, price_date, open_micros, high_micros, low_micros, close_micros, volume, currency, source, fetched_at) VALUES
				(11, '2024-01-31', 42500000000, 44200000000, 41800000000, 43000000000, 210000, 'USD', 'YFINANCE', '2024-01-31T20:00:00Z'),
				(11, '2024-02-29', 58000000000, 63500000000, 57100000000, 61200000000, 285000, 'USD', 'YFINANCE', '2024-02-29T20:00:00Z'),
				(11, '2024-03-29', 69000000000, 71800000000, 68200000000, 70400000000, 260000, 'USD', 'YFINANCE', '2024-03-29T20:00:00Z'),
				(11, '2024-04-30', 62500000000, 64100000000, 59900000000, 60600000000, 240000, 'USD', 'YFINANCE', '2024-04-30T20:00:00Z'),
				(11, '2024-05-31', 67200000000, 68900000000, 66500000000, 67500000000, 225000, 'USD', 'YFINANCE', '2024-05-31T20:00:00Z'),
				(11, '2024-06-28', 61500000000, 63100000000, 60200000000, 62800000000, 230000, 'USD', 'YFINANCE', '2024-06-28T20:00:00Z'),
				(12, '2024-02-29', 3250000000, 3490000000, 3180000000, 3340000000, 180000, 'USD', 'YFINANCE', '2024-02-29T20:00:00Z'),
				(12, '2024-03-29', 3510000000, 3680000000, 3440000000, 3560000000, 175000, 'USD', 'YFINANCE', '2024-03-29T20:00:00Z'),
				(12, '2024-04-30', 3120000000, 3240000000, 2940000000, 3010000000, 165000, 'USD', 'YFINANCE', '2024-04-30T20:00:00Z'),
				(12, '2024-05-31', 3710000000, 3840000000, 3650000000, 3760000000, 190000, 'USD', 'YFINANCE', '2024-05-31T20:00:00Z'),
				(12, '2024-06-28', 3390000000, 3480000000, 3320000000, 3430000000, 170000, 'USD', 'YFINANCE', '2024-06-28T20:00:00Z')`,
		},
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt.sql); err != nil {
			return fmt.Errorf("dbseed: seed %s: %w", stmt.name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("dbseed: commit crypto seed: %w", err)
	}
	q := mgr.Queries()
	if _, err := etl.SeedCPIBaseline(ctx, q); err != nil {
		return fmt.Errorf("dbseed: seed cpi baseline: %w", err)
	}
	if _, err := etl.SeedNBPBaseline(ctx, q); err != nil {
		return fmt.Errorf("dbseed: seed nbp baseline: %w", err)
	}
	if _, err := mgr.DB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("dbseed: checkpoint %s: %w", path, err)
	}
	return nil
}
