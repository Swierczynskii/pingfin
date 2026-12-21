// Package testdb builds a deterministic, purely synthetic PingFin SQLite
// database. It exists so local development (mise run dev), manual UI
// exploration, and automated tests (unit + E2E) can work against a rich,
// reproducible dataset without ever touching a real pingfin.db.
//
// Everything here is synthetic: no personal data, no external calls, no
// wall-clock timestamps. The seed covers every user-facing domain
// (accounts across all tax wrappers/currencies, instruments on several
// exchanges, every transaction type, market/manual prices, NBP FX rates,
// Polish treasury bond lots with redemptions and period-rate overrides,
// CPI readings, cash snapshots, app settings, and ETL run history).
package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pingfin/internal/db"
)

// AsOf is the latest date represented by the seed data. UI screenshots,
// golden assertions, and manual exploration should use this date so the
// rendered numbers stay deterministic.
const AsOf = "2024-06-30"

// Create (re)creates a seeded database at path (and its WAL/SHM
// sidecars) from the embedded schema, then seeds the synthetic dataset.
// The result is a self-contained WAL database that any PingFin binary or
// test can open read-write.
func Create(ctx context.Context, path string) error {
	if path == "" {
		return fmt.Errorf("testdb: empty database path")
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("testdb: remove %s: %w", path+suffix, err)
		}
	}
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		return fmt.Errorf("testdb: initialize %s: %w", path, err)
	}
	defer func() { _ = mgr.Close() }()
	if err := Seed(ctx, mgr.DB()); err != nil {
		return err
	}
	// Fold the WAL back into the main file so a plain file copy (or a
	// backup tool) sees the seeded rows without the sidecars.
	if _, err := mgr.DB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("testdb: checkpoint %s: %w", path, err)
	}
	return nil
}

// CreateIn recreates a seeded database inside dir and returns its path.
// It is the convenience helper for tests that use t.TempDir().
func CreateIn(ctx context.Context, dir string) (string, error) {
	return createIn(ctx, dir, "pingfin-seed.db")
}

func createIn(ctx context.Context, dir, name string) (string, error) {
	path := filepath.Join(dir, name)
	return path, Create(ctx, path)
}

// Seed inserts the synthetic dataset into an already-initialized
// database. It is a no-op-safe fresh insert: callers must pass an empty
// database (Create handles that). All rows are written in one
// transaction with explicit primary keys so IDs are stable across runs.
func Seed(ctx context.Context, dbh *sql.DB) error {
	tx, err := dbh.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("testdb: begin seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range seedStatements() {
		if _, err := tx.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			return fmt.Errorf("testdb: seed %s: %w", stmt.name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("testdb: commit seed: %w", err)
	}
	return nil
}

type statement struct {
	name string
	sql  string
	args []any
}

// seedStatements returns the full synthetic dataset in FK-safe order.
// IDs are explicit so tests can reference stable records.
func seedStatements() []statement {
	stmts := []statement{
		{
			name: "accounts",
			sql: `INSERT INTO accounts (id, name, broker, account_type, tax_wrapper, currency, notes, is_archived, created_at, updated_at) VALUES
				(1, 'XTB Domowe', 'XTB', 'BROKERAGE', 'STANDARD', 'PLN', 'Konto maklerskie w PLN', 0, '2023-01-01T09:00:00Z', '2024-06-30T09:00:00Z'),
				(2, 'IKE Obligacje', 'PKO BP', 'BOND', 'IKE', 'PLN', 'Obligacje skarbowe w IKE', 0, '2022-01-05T09:00:00Z', '2024-06-30T09:00:00Z'),
				(3, 'mBank Oszczędności', 'mBank', 'CASH', 'STANDARD', 'PLN', 'Konto oszczędnościowe', 0, '2023-01-01T09:00:00Z', '2024-06-30T09:00:00Z'),
				(4, 'IBKR USA', 'Interactive Brokers', 'BROKERAGE', 'STANDARD', 'USD', 'Akcje i ETF-y w USD', 0, '2023-03-01T09:00:00Z', '2024-06-30T09:00:00Z'),
				(5, 'IKZE XTB', 'XTB', 'BROKERAGE', 'IKZE', 'PLN', 'IKZE z ETF-ami akumulującymi', 0, '2023-05-05T09:00:00Z', '2024-06-30T09:00:00Z'),
				(6, 'OKI Obligacje', 'PKO BP', 'BOND', 'OKI', 'PLN', 'Obligacje skarbowe w OKI', 0, '2024-02-01T09:00:00Z', '2024-06-30T09:00:00Z'),
				(7, 'Revolut EUR', 'Revolut', 'CASH', 'STANDARD', 'EUR', 'Gotówka w EUR', 0, '2024-01-15T09:00:00Z', '2024-06-30T09:00:00Z'),
				(8, 'Archiwum DM BOŚ', 'DM BOŚ', 'BROKERAGE', 'STANDARD', 'PLN', 'Zamknięte konto (archiwum)', 1, '2022-01-03T09:00:00Z', '2022-09-01T09:00:00Z')`,
		},
		{
			name: "instruments",
			sql: `INSERT INTO instruments (id, isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol, stooq_symbol, preferred_provider, created_at, updated_at) VALUES
				(1, 'PLPKN0000018', 'XWAR', 'PKN', 'PKN Orlen', 'EQUITY', 'PLN', 'PKN.WA', 'pkn', 'AUTO', '2023-01-01T09:00:00Z', '2024-06-30T09:00:00Z'),
				(2, 'IE00BK5BQT80', 'XETR', 'VWCE', 'Vanguard FTSE All-World UCITS ETF', 'ETF', 'EUR', 'VWCE.DE', '', 'AUTO', '2023-01-01T09:00:00Z', '2024-06-30T09:00:00Z'),
				(3, 'IE00B5BMR087', 'XLON', 'CSPX', 'iShares Core S&P 500 UCITS ETF', 'ETF', 'USD', 'CSPX.L', '', 'YFINANCE', '2023-05-05T09:00:00Z', '2024-06-30T09:00:00Z'),
				(4, 'US0378331005', 'XNYS', 'AAPL', 'Apple Inc.', 'EQUITY', 'USD', 'AAPL', 'aapl.us', 'AUTO', '2023-03-01T09:00:00Z', '2024-06-30T09:00:00Z'),
				(5, 'US4642874329', 'XNYS', 'TLT', 'iShares 20+ Year Treasury Bond ETF', 'BOND_ETF', 'USD', 'TLT', 'tlt.us', 'STOOQ', '2024-04-02T09:00:00Z', '2024-06-30T09:00:00Z'),
				(6, 'US7561091049', 'XNYS', 'O', 'Realty Income Corp.', 'REIT', 'USD', 'O', 'o.us', 'AUTO', '2024-05-02T09:00:00Z', '2024-06-30T09:00:00Z'),
				(7, 'US78463V1070', 'XNYS', 'GLD', 'SPDR Gold Shares', 'COMMODITY', 'USD', 'GLD', 'gld.us', 'AUTO', '2024-06-03T09:00:00Z', '2024-06-30T09:00:00Z'),
				(8, 'PLPZU0000011', 'XWAR', 'PZU', 'PZU SA', 'EQUITY', 'PLN', 'PZU.WA', 'pzu', 'AUTO', '2024-01-08T09:00:00Z', '2024-06-30T09:00:00Z'),
				(9, 'US5949181045', 'XNYS', 'MSFT', 'Microsoft Corp.', 'EQUITY', 'USD', 'MSFT', 'msft.us', 'AUTO', '2023-08-14T09:00:00Z', '2024-06-30T09:00:00Z'),
				(10, NULL, 'XWAR', 'OBL1027', 'Obligacja korporacyjna 2027 (wycena ręczna)', 'OTHER', 'PLN', NULL, NULL, 'MANUAL', '2024-01-02T09:00:00Z', '2024-06-30T09:00:00Z')`,
		},
		{
			name: "transactions",
			sql: `INSERT INTO transactions (id, account_id, instrument_id, tx_type, trade_date, settlement_date, quantity_e8, unit_price_micros, gross_amount_minor, fee_minor, tax_minor, net_amount_minor, currency, fx_rate_e6, source, external_id, import_hash, notes, created_at, updated_at) VALUES
				(1, 1, NULL, 'DEPOSIT', '2023-01-02', '2023-01-02', 0, 0, 5000000, 0, 0, 5000000, 'PLN', NULL, 'MANUAL', NULL, NULL, 'Wpłata startowa', '2023-01-02T09:00:00Z', '2023-01-02T09:00:00Z'),
				(2, 1, 1, 'BUY', '2023-01-10', '2023-01-12', 30000000000, 58200000, 1746000, 500, 0, 1746500, 'PLN', NULL, 'MANUAL', NULL, NULL, '', '2023-01-10T09:00:00Z', '2023-01-10T09:00:00Z'),
				(3, 1, 2, 'BUY', '2023-02-15', '2023-02-17', 2000000000, 95300000, 190600, 390, 0, 190990, 'EUR', 4700000, 'MANUAL', NULL, NULL, 'ETF akumulujący', '2023-02-15T09:00:00Z', '2023-02-15T09:00:00Z'),
				(4, 1, 1, 'DIVIDEND', '2023-07-14', '2023-07-14', 0, 0, 66000, 0, 12540, 53460, 'PLN', NULL, 'MANUAL', NULL, NULL, '', '2023-07-14T09:00:00Z', '2023-07-14T09:00:00Z'),
				(5, 1, NULL, 'FEE', '2023-12-29', NULL, 0, 0, 0, 1200, 0, -1200, 'PLN', NULL, 'MANUAL', NULL, NULL, 'Opłata za prowadzenie', '2023-12-29T09:00:00Z', '2023-12-29T09:00:00Z'),
				(6, 1, 8, 'BUY', '2024-01-08', '2024-01-10', 10000000000, 42100000, 421000, 500, 0, 421500, 'PLN', NULL, 'BOSSA', 'BOSSA-1', NULL, '', '2024-01-08T09:00:00Z', '2024-01-08T09:00:00Z'),
				(7, 1, 1, 'SELL', '2024-03-20', '2024-03-22', 10000000000, 62400000, 624000, 500, 0, 623500, 'PLN', NULL, 'BOSSA', 'BOSSA-2', NULL, 'Częściowa realizacja', '2024-03-20T09:00:00Z', '2024-03-20T09:00:00Z'),
				(8, 1, 8, 'DIVIDEND', '2024-06-05', '2024-06-05', 0, 0, 38000, 0, 7220, 30780, 'PLN', NULL, 'MANUAL', NULL, NULL, '', '2024-06-05T09:00:00Z', '2024-06-05T09:00:00Z'),
				(9, 1, NULL, 'INTEREST', '2024-06-28', NULL, 0, 0, 1500, 0, 0, 1500, 'PLN', NULL, 'MANUAL', NULL, NULL, 'Odsetki od środków', '2024-06-28T09:00:00Z', '2024-06-28T09:00:00Z'),
				(10, 4, NULL, 'DEPOSIT', '2023-03-01', '2023-03-01', 0, 0, 2500000, 0, 0, 2500000, 'USD', NULL, 'MANUAL', NULL, NULL, '', '2023-03-01T09:00:00Z', '2023-03-01T09:00:00Z'),
				(11, 4, 4, 'BUY', '2023-03-06', '2023-03-08', 5000000000, 152000000, 760000, 100, 0, 760100, 'USD', NULL, 'MANUAL', NULL, NULL, '', '2023-03-06T09:00:00Z', '2023-03-06T09:00:00Z'),
				(12, 4, 9, 'BUY', '2023-08-14', '2023-08-16', 2000000000, 320500000, 641000, 100, 0, 641100, 'USD', NULL, 'MANUAL', NULL, NULL, '', '2023-08-14T09:00:00Z', '2023-08-14T09:00:00Z'),
				(13, 4, 4, 'DIVIDEND', '2024-02-15', '2024-02-15', 0, 0, 1200, 0, 180, 1020, 'USD', NULL, 'MANUAL', NULL, NULL, '', '2024-02-15T09:00:00Z', '2024-02-15T09:00:00Z'),
				(14, 4, NULL, 'FEE', '2024-05-31', NULL, 0, 0, 0, 450, 0, -450, 'USD', NULL, 'MANUAL', NULL, NULL, 'Opłata platformowa', '2024-05-31T09:00:00Z', '2024-05-31T09:00:00Z'),
				(15, 4, 5, 'BUY', '2024-04-02', '2024-04-04', 3000000000, 92100000, 276300, 100, 0, 276400, 'USD', NULL, 'MANUAL', NULL, NULL, '', '2024-04-02T09:00:00Z', '2024-04-02T09:00:00Z'),
				(16, 4, 6, 'BUY', '2024-05-02', '2024-05-06', 4000000000, 54300000, 217200, 100, 0, 217300, 'USD', NULL, 'MANUAL', NULL, NULL, '', '2024-05-02T09:00:00Z', '2024-05-02T09:00:00Z'),
				(17, 4, 7, 'BUY', '2024-06-03', '2024-06-05', 1000000000, 215400000, 215400, 100, 0, 215500, 'USD', NULL, 'MANUAL', NULL, NULL, '', '2024-06-03T09:00:00Z', '2024-06-03T09:00:00Z'),
				(18, 5, NULL, 'DEPOSIT', '2023-05-05', '2023-05-05', 0, 0, 2000000, 0, 0, 2000000, 'PLN', NULL, 'MANUAL', NULL, NULL, '', '2023-05-05T09:00:00Z', '2023-05-05T09:00:00Z'),
				(19, 5, 3, 'BUY', '2023-05-10', '2023-05-12', 500000000, 420000000, 210000, 200, 0, 210200, 'USD', 4150000, 'MANUAL', NULL, NULL, '', '2023-05-10T09:00:00Z', '2023-05-10T09:00:00Z'),
				(20, 5, 2, 'BUY', '2024-02-01', '2024-02-05', 1000000000, 108500000, 108500, 200, 0, 108700, 'EUR', 4320000, 'MANUAL', NULL, NULL, '', '2024-02-01T09:00:00Z', '2024-02-01T09:00:00Z'),
				(21, 5, NULL, 'ADJUSTMENT', '2024-06-01', NULL, 0, 0, -350, 0, 0, -350, 'PLN', NULL, 'MANUAL', NULL, NULL, 'Korekta salda', '2024-06-01T09:00:00Z', '2024-06-01T09:00:00Z'),
				(22, 7, NULL, 'FX_IN', '2024-01-15', '2024-01-15', 0, 0, 200000, 0, 0, 200000, 'EUR', NULL, 'MANUAL', NULL, NULL, 'Wymiana z PLN', '2024-01-15T09:00:00Z', '2024-01-15T09:00:00Z'),
				(23, 7, NULL, 'FX_OUT', '2024-04-10', '2024-04-10', 0, 0, 50000, 0, 0, 50000, 'EUR', NULL, 'MANUAL', NULL, NULL, 'Wymiana na PLN', '2024-04-10T09:00:00Z', '2024-04-10T09:00:00Z'),
				(24, 7, NULL, 'INTEREST', '2024-06-30', NULL, 0, 0, 825, 0, 0, 825, 'EUR', NULL, 'MANUAL', NULL, NULL, '', '2024-06-30T09:00:00Z', '2024-06-30T09:00:00Z'),
				(25, 8, NULL, 'DEPOSIT', '2022-01-03', '2022-01-03', 0, 0, 500000, 0, 0, 500000, 'PLN', NULL, 'MANUAL', NULL, NULL, '', '2022-01-03T09:00:00Z', '2022-01-03T09:00:00Z'),
				(26, 8, 8, 'BUY', '2022-01-05', '2022-01-07', 10000000000, 35000000, 350000, 300, 0, 350300, 'PLN', NULL, 'MANUAL', NULL, NULL, '', '2022-01-05T09:00:00Z', '2022-01-05T09:00:00Z'),
				(27, 8, 8, 'SELL', '2022-09-01', '2022-09-05', 10000000000, 30000000, 300000, 300, 0, 299700, 'PLN', NULL, 'MANUAL', NULL, NULL, 'Konto zamknięte', '2022-09-01T09:00:00Z', '2022-09-01T09:00:00Z')`,
		},
		{
			name: "cash_balances",
			sql: `INSERT INTO cash_balances (id, account_id, as_of_date, currency, balance_minor, notes, created_at, updated_at) VALUES
				(1, 3, '2024-03-31', 'PLN', 850000, 'Saldo na koniec I kwartału', '2024-04-01T09:00:00Z', '2024-04-01T09:00:00Z'),
				(2, 3, '2024-06-30', 'PLN', 912345, 'Saldo na koniec II kwartału', '2024-07-01T09:00:00Z', '2024-07-01T09:00:00Z'),
				(3, 7, '2024-06-30', 'EUR', 152500, '', '2024-07-01T09:00:00Z', '2024-07-01T09:00:00Z'),
				(4, 4, '2024-06-30', 'USD', 250000, 'Gotówka w IBKR', '2024-07-01T09:00:00Z', '2024-07-01T09:00:00Z')`,
		},
		{
			name: "manual_prices",
			sql: `INSERT INTO manual_prices (id, instrument_id, price_date, price_micros, currency, notes, created_at, updated_at) VALUES
				(1, 10, '2024-01-31', 100000000, 'PLN', 'Wycena emitenta', '2024-02-01T09:00:00Z', '2024-02-01T09:00:00Z'),
				(2, 10, '2024-03-31', 101500000, 'PLN', 'Wycena emitenta', '2024-04-01T09:00:00Z', '2024-04-01T09:00:00Z'),
				(3, 10, '2024-06-30', 103000000, 'PLN', 'Wycena emitenta', '2024-07-01T09:00:00Z', '2024-07-01T09:00:00Z'),
				(4, 1, '2024-06-30', 65000000, 'PLN', 'Reczna korekta po sesji', '2024-07-01T09:00:00Z', '2024-07-01T09:00:00Z')`,
		},
		{
			name: "bond_purchases",
			sql: `INSERT INTO bond_purchases (id, account_id, emission_code, series_type, purchase_date, quantity, purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps, early_redemption_fee_minor, notes, created_at, updated_at) VALUES
				(1, 2, 'EDO0134', 'EDO', '2023-01-10', 100, 10000, 'IKE', 600, 150, 0, 'Częściowo wykupione', '2023-01-10T09:00:00Z', '2024-05-10T09:00:00Z'),
				(2, 2, 'TOS0326', 'TOS', '2022-03-01', 50, 10000, 'IKE', 450, 0, 200, 'Wykupione w terminie', '2022-03-01T09:00:00Z', '2024-03-01T09:00:00Z'),
				(3, 6, 'OTS1025', 'OTS', '2024-02-01', 20, 10000, 'OKI', 500, 0, 0, 'Emisja 3-miesięczna', '2024-02-01T09:00:00Z', '2024-02-01T09:00:00Z')`,
		},
		{
			name: "bond_period_rates",
			sql: `INSERT INTO bond_period_rates (lot_id, period_no, rate_bps, notes, created_at) VALUES
				(1, 2, 680, 'Ustalona stopa II okresu', '2024-01-10T09:00:00Z'),
				(1, 3, 720, 'Ustalona stopa III okresu', '2024-01-10T09:00:00Z'),
				(2, 2, 500, '', '2023-03-01T09:00:00Z')`,
		},
		{
			name: "bond_redemptions",
			sql: `INSERT INTO bond_redemptions (id, lot_id, redemption_date, redemption_type, quantity, payout_net_minor, notes, created_at, updated_at) VALUES
				(1, 1, '2024-05-10', 'EARLY', 40, NULL, 'Wcześniejszy wykup części', '2024-05-10T09:00:00Z', '2024-05-10T09:00:00Z'),
				(2, 2, '2024-03-01', 'MATURITY', 50, 500000, 'Wykup w dniu zapadalności', '2024-03-01T09:00:00Z', '2024-03-01T09:00:00Z')`,
		},
		{
			name: "cpi_monthly",
			sql: `INSERT INTO cpi_monthly ("year_month", yoy_bps, notes, created_at, updated_at) VALUES
				('2023-01', 1660, '', '2023-02-15T09:00:00Z', '2023-02-15T09:00:00Z'),
				('2023-02', 1850, '', '2023-03-15T09:00:00Z', '2023-03-15T09:00:00Z'),
				('2023-03', 1610, '', '2023-04-15T09:00:00Z', '2023-04-15T09:00:00Z'),
				('2023-04', 1470, '', '2023-05-15T09:00:00Z', '2023-05-15T09:00:00Z'),
				('2023-05', 1300, '', '2023-06-15T09:00:00Z', '2023-06-15T09:00:00Z'),
				('2023-06', 1150, '', '2023-07-15T09:00:00Z', '2023-07-15T09:00:00Z'),
				('2023-07', 1080, '', '2023-08-15T09:00:00Z', '2023-08-15T09:00:00Z'),
				('2023-08', 1000, '', '2023-09-15T09:00:00Z', '2023-09-15T09:00:00Z'),
				('2023-09', 850, '', '2023-10-15T09:00:00Z', '2023-10-15T09:00:00Z'),
				('2023-10', 670, '', '2023-11-15T09:00:00Z', '2023-11-15T09:00:00Z'),
				('2023-11', 660, '', '2023-12-15T09:00:00Z', '2023-12-15T09:00:00Z'),
				('2023-12', 620, '', '2024-01-15T09:00:00Z', '2024-01-15T09:00:00Z'),
				('2024-01', 370, 'MF preliminary', '2024-02-15T09:00:00Z', '2024-02-15T09:00:00Z'),
				('2024-02', 280, '', '2024-03-15T09:00:00Z', '2024-03-15T09:00:00Z'),
				('2024-03', 200, '', '2024-04-15T09:00:00Z', '2024-04-15T09:00:00Z'),
				('2024-04', 240, '', '2024-05-15T09:00:00Z', '2024-05-15T09:00:00Z'),
				('2024-05', 250, '', '2024-06-15T09:00:00Z', '2024-06-15T09:00:00Z'),
				('2024-06', 260, '', '2024-07-15T09:00:00Z', '2024-07-15T09:00:00Z')`,
		},
		{
			name: "app_settings",
			sql: `INSERT INTO app_settings ("key", "value", is_secret, updated_at) VALUES
				('ui_language', 'en', 0, '2024-06-30T09:00:00Z'),
				('reporting_currency', 'PLN', 0, '2024-06-30T09:00:00Z'),
				('market_data_provider', 'yfinance', 0, '2024-06-30T09:00:00Z'),
				('stooq_enabled', '0', 0, '2024-06-30T09:00:00Z'),
				('stooq_base_url', 'https://stooq.com/q/d/l/?s={symbol}&i=d', 0, '2024-06-30T09:00:00Z')`,
		},
		{
			name: "etl_runs",
			sql: `INSERT INTO etl_runs (id, job_type, status, trigger_source, current_source, started_at, finished_at, pid, rows_written, summary_json, error_message) VALUES
				(1, 'ALL', 'succeeded', 'SCHEDULED', 'PRICES', '2024-06-28T02:00:00Z', '2024-06-28T02:03:12Z', 1234, 42, '{"rows_written":42}', NULL),
				(2, 'NBP', 'succeeded', 'CLI', 'NBP', '2024-06-29T09:15:00Z', '2024-06-29T09:15:08Z', 1235, 16, '{"rows_written":16}', NULL),
				(3, 'PRICES', 'failed', 'UI', 'PRICES', '2024-06-30T10:00:00Z', '2024-06-30T10:00:31Z', 1236, 0, '{}', 'stooq: HTTP 429 Too Many Requests')`,
		},
	}

	// Market prices and NBP FX rates are generated from fixed bases and
	// steps so the whole series stays reproducible and easy to eyeball.
	dates := []string{"2024-01-31", "2024-02-29", "2024-03-29", "2024-04-30", "2024-05-31", "2024-06-28"}
	bases := []struct {
		instrumentID int64
		baseMicros   int64
		stepMicros   int64
		currency     string
		source       string
	}{
		{1, 58_000_000, 600_000, "PLN", "STOOQ"},
		{2, 104_200_000, 1_100_000, "EUR", "YFINANCE"},
		{3, 505_000_000, 7_000_000, "USD", "YFINANCE"},
		{4, 184_400_000, 8_500_000, "USD", "YFINANCE"},
		{5, 93_100_000, -400_000, "USD", "STOOQ"},
		{6, 55_200_000, -300_000, "USD", "YFINANCE"},
		{7, 190_100_000, 2_400_000, "USD", "YFINANCE"},
		{8, 43_100_000, 1_200_000, "PLN", "STOOQ"},
		{9, 397_200_000, 9_000_000, "USD", "YFINANCE"},
	}
	var priceRows [][]any
	for _, b := range bases {
		absStep := b.stepMicros
		if absStep < 0 {
			absStep = -absStep
		}
		for i, d := range dates {
			closeMicros := b.baseMicros + int64(i)*b.stepMicros
			openMicros := closeMicros - b.stepMicros/2
			highMicros := max(openMicros, closeMicros) + absStep*3/4
			lowMicros := min(openMicros, closeMicros) - absStep
			volume := int64(100_000 + i*7_500)
			priceRows = append(priceRows, []any{
				b.instrumentID, d, openMicros, highMicros, lowMicros, closeMicros,
				volume, b.currency, b.source, d + "T20:00:00Z",
			})
		}
	}
	stmts = append(stmts, statement{
		name: "market_prices",
		sql: `INSERT INTO market_prices (instrument_id, price_date, open_micros, high_micros, low_micros, close_micros, volume, currency, source, fetched_at) VALUES ` +
			placeholders(len(priceRows), 10),
		args: flatten(priceRows),
	})

	fx := []struct {
		currency string
		baseE6   int64
		stepE6   int64
	}{
		{"USD", 4_000_000, 10_000},
		{"EUR", 4_350_000, 5_000},
		{"GBP", 5_050_000, -8_000},
		{"CHF", 4_550_000, 4_000},
	}
	var fxRows [][]any
	for _, f := range fx {
		for i, d := range dates {
			fxRows = append(fxRows, []any{
				d, f.currency, f.baseE6 + int64(i)*f.stepE6, "001/A/NBP/2024", "NBP", d + "T12:00:00Z",
			})
		}
	}
	stmts = append(stmts, statement{
		name: "fx_rates",
		sql: `INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source, fetched_at) VALUES ` +
			placeholders(len(fxRows), 6),
		args: flatten(fxRows),
	})

	return stmts
}

// placeholders builds " (?, ?, ...), (?, ?, ...)" for rows x cols.
func placeholders(rows, cols int) string {
	row := make([]string, cols)
	for i := range row {
		row[i] = "?"
	}
	one := "(" + strings.Join(row, ", ") + ")"
	out := ""
	for i := 0; i < rows; i++ {
		if i > 0 {
			out += ", "
		}
		out += one
	}
	return out
}

func flatten(rows [][]any) []any {
	out := make([]any, 0, len(rows)*8)
	for _, r := range rows {
		out = append(out, r...)
	}
	return out
}
