package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const preCPIEtlRunsDDL = `
CREATE TABLE etl_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_type TEXT NOT NULL CHECK (job_type IN ('ALL', 'NBP', 'PRICES', 'YFINANCE', 'QUOTES')),
    status TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    trigger_source TEXT NOT NULL CHECK (trigger_source IN ('SCHEDULED', 'UI', 'CLI')),
    current_source TEXT,
    started_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    finished_at TEXT,
    pid INTEGER CHECK (pid IS NULL OR pid > 0),
    rows_written INTEGER NOT NULL DEFAULT 0 CHECK (rows_written >= 0),
    summary_json TEXT NOT NULL DEFAULT '{}',
    error_message TEXT
) STRICT;
CREATE INDEX idx_etl_runs_status_started ON etl_runs (status, started_at);
`

func TestApplySchemaFreshAndIdempotent(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	report, err := ApplySchema(ctx, mgr.DB())
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if report.JournalMode != "wal" {
		t.Errorf("journal mode = %q", report.JournalMode)
	}
	for _, tbl := range []string{"accounts", "instruments", "transactions", "cash_balances", "manual_prices", "bond_purchases", "bond_redemptions", "bond_period_rates", "cpi_monthly", "app_settings", "fx_rates", "market_prices", "benchmark_prices", "market_dividends", "market_splits", "etl_runs"} {
		var n int
		if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing (n=%d err=%v)", tbl, n, err)
		}
	}
}

func userVersionOf(t *testing.T, handle *sql.DB) int {
	t.Helper()
	v, err := schemaUserVersion(context.Background(), handle)
	if err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	return v
}

func TestUserVersionStampedOnFreshAndFastPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	if v := userVersionOf(t, mgr.DB()); v != 0 {
		t.Fatalf("fresh user_version = %d, want 0", v)
	}
	report, err := ApplySchema(ctx, mgr.DB())
	if err != nil {
		t.Fatalf("apply on fresh db: %v", err)
	}
	if !report.Applied {
		t.Error("fresh apply: Applied=false, want true")
	}
	if v := userVersionOf(t, mgr.DB()); v != SchemaUserVersion {
		t.Fatalf("after apply user_version = %d, want %d", v, SchemaUserVersion)
	}
	report, err = ApplySchema(ctx, mgr.DB())
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if report.Applied || len(report.Statements) != 0 {
		t.Errorf("fast-path apply: Applied=%v statements=%d, want false/0", report.Applied, len(report.Statements))
	}
	if report.JournalMode != "wal" {
		t.Errorf("fast-path journal mode = %q, want wal", report.JournalMode)
	}
	if v := userVersionOf(t, mgr.DB()); v != SchemaUserVersion {
		t.Errorf("after fast path user_version = %d, want %d", v, SchemaUserVersion)
	}
}

func TestUserVersionZeroRunsFullApply(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, "PRAGMA user_version = 0"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.DB().ExecContext(ctx, "DROP INDEX idx_etl_runs_status_started"); err != nil {
		t.Fatal(err)
	}
	report, err := ApplySchema(ctx, mgr.DB())
	if err != nil {
		t.Fatalf("apply at version 0: %v", err)
	}
	if !report.Applied {
		t.Error("version-0 apply: Applied=false, want true (full apply)")
	}
	var n int
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_etl_runs_status_started'").Scan(&n); err != nil || n != 1 {
		t.Errorf("index not recreated (n=%d err=%v)", n, err)
	}
	if v := userVersionOf(t, mgr.DB()); v != SchemaUserVersion {
		t.Errorf("after version-0 apply user_version = %d, want %d", v, SchemaUserVersion)
	}
}

func TestFxRatesCoveringIndexMigrationReplacesLegacyIndex(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	handle := mgr.DB()
	if _, err := handle.ExecContext(ctx, "DROP INDEX idx_fx_rates_currency_date_rate"); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, "CREATE INDEX idx_fx_rates_currency_date ON fx_rates (currency, rate_date)"); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA user_version = 3"); err != nil {
		t.Fatal(err)
	}
	report, err := ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Error("expected report.Applied=true after index migration")
	}
	var newCount, oldCount int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_fx_rates_currency_date_rate'").Scan(&newCount); err != nil {
		t.Fatal(err)
	}
	if newCount != 1 {
		t.Errorf("covering index count = %d, want 1", newCount)
	}
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_fx_rates_currency_date'").Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 0 {
		t.Errorf("legacy index count = %d, want 0", oldCount)
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Errorf("user_version = %d, want %d", v, SchemaUserVersion)
	}
}

func TestCashBalancesDateIndexMigrationAddsMissingIndex(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	handle := mgr.DB()
	if _, err := handle.ExecContext(ctx, "DROP INDEX idx_cash_balances_date"); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA user_version = 4"); err != nil {
		t.Fatal(err)
	}
	report, err := ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Error("expected report.Applied=true after index migration")
	}
	var indexCount int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_cash_balances_date'").Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Errorf("cash balances date index count = %d, want 1", indexCount)
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Errorf("user_version = %d, want %d", v, SchemaUserVersion)
	}
}

func TestCustomSchemaNotStamped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	custom := "CREATE TABLE custom_only (id INTEGER PRIMARY KEY);"
	if _, err := ApplySchemaWithOptions(ctx, mgr.DB(), custom, ApplySchemaOptions{Backup: false}); err != nil {
		t.Fatalf("custom apply: %v", err)
	}
	if v := userVersionOf(t, mgr.DB()); v != 0 {
		t.Fatalf("custom schema stamped user_version=%d, want 0", v)
	}
}

func TestExistingDBWithLegacyExtraTableOpensCleanly(t *testing.T) {
	mgr, path := newTestManager(t)
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, `
		CREATE TABLE legacy_extra_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			instrument_id INTEGER NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
			notes TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE INDEX idx_legacy_extra_items_instrument ON legacy_extra_items (instrument_id);
		PRAGMA user_version = 0;
	`); err != nil {
		t.Fatalf("seed legacy table: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, _, err := OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized with legacy table: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if _, err := CreateAccount(ctx, reopened.Queries(), AccountInput{Name: "LegacyOK", Broker: "B", AccountType: "CASH", Currency: "PLN"}); err != nil {
		t.Fatalf("write after reopen: %v", err)
	}
}

func TestExistingPythonStyleDBOpensReadWrite(t *testing.T) {
	_, path := newTestManager(t)
	mgr2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr2.Close() }()
	ctx := context.Background()
	acc, err := CreateAccount(ctx, mgr2.Queries(), AccountInput{Name: "Reopened", Broker: "B", AccountType: "BROKERAGE", Currency: "EUR"})
	if err != nil {
		t.Fatalf("write on reopened db: %v", err)
	}
	if acc.Currency != "EUR" {
		t.Errorf("currency = %q", acc.Currency)
	}
}

func TestEtlRunsCPIMigrationPreservesDataAndIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pre.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	handle := mgr.DB()
	for _, stmt := range splitSQLStatements(preCPIEtlRunsDDL) {
		if _, err := handle.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("create pre-CPI etl_runs: %v", err)
		}
	}
	if _, err := handle.ExecContext(ctx,
		"INSERT INTO etl_runs (job_type, status, trigger_source, rows_written) VALUES ('NBP','succeeded','CLI',42)"); err != nil {
		t.Fatalf("seed row: %v", err)
	}
	if _, err := handle.ExecContext(ctx,
		"INSERT INTO etl_runs (job_type, status, trigger_source) VALUES ('CPI','running','CLI')"); err == nil {
		t.Fatal("expected CPI insert to fail before migration")
	}

	report, err := ApplySchemaWithOptions(ctx, handle, EmbeddedSchema(), ApplySchemaOptions{Backup: false})
	if err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Error("expected report.Applied=true after CPI migration")
	}

	ddl, err := tableDDL(ctx, handle, "etl_runs")
	if err != nil || !EtlRunsHasCPICheck(ddl) {
		t.Fatalf("post-migration DDL lacks CPI check: %q err=%v", ddl, err)
	}
	var rowsWritten int64
	if err := handle.QueryRow("SELECT rows_written FROM etl_runs WHERE job_type='NBP'").Scan(&rowsWritten); err != nil {
		t.Fatalf(" preserved row: %v", err)
	}
	if rowsWritten != 42 {
		t.Errorf("rows_written = %d, want 42", rowsWritten)
	}
	var idx int
	if err := handle.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_etl_runs_status_started'").Scan(&idx); err != nil || idx != 1 {
		t.Errorf("index preserved count=%d err=%v", idx, err)
	}
	var violations int
	if err := handle.QueryRow("SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		t.Fatal(err)
	}
	if violations != 0 {
		t.Errorf("foreign_key_check violations = %d", violations)
	}
	if _, err := handle.ExecContext(ctx,
		"INSERT INTO etl_runs (job_type, status, trigger_source) VALUES ('CPI','running','CLI')"); err != nil {
		t.Fatalf("CPI insert after migration: %v", err)
	}
	if _, err := ApplySchema(ctx, handle); err != nil {
		t.Fatalf("second apply after migration: %v", err)
	}
}

func TestEtlRunsHasCPICheckVariants(t *testing.T) {
	if !EtlRunsHasCPICheck(`CHECK (job_type IN ('ALL', 'CPI'))`) {
		t.Error("plain form should match")
	}
	if !EtlRunsHasCPICheck(`CHECK ("job_type" IN ('ALL','CPI'))`) {
		t.Error("quoted form should match")
	}
	if EtlRunsHasCPICheck(`CHECK (job_type IN ('ALL', 'NBP'))`) {
		t.Error("non-CPI form must not match")
	}
	if EtlRunsHasCPICheck("") {
		t.Error("empty must not match")
	}
}

func TestBackupVacuumIntoManagerAPI(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "BackupMe", Broker: "B", AccountType: "CASH", Currency: "PLN"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "backups")
	backup, err := mgr.BackupVacuumInto(ctx, dir)
	if err != nil {
		t.Fatalf("BackupVacuumInto: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(backup), "pingfin-") || !strings.HasSuffix(backup, ".db") {
		t.Errorf("unexpected backup name %q", backup)
	}
	bmgr, err := OpenReadOnly(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bmgr.Close() }()
	accounts, err := ListAccounts(ctx, bmgr.Queries(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].Name != "BackupMe" {
		t.Fatalf("backup accounts = %+v", accounts)
	}
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.BackupVacuumInto(ctx, dir); err == nil {
		t.Fatal("expected error for closed manager")
	}
}

func TestSplitSQLStatements(t *testing.T) {
	stmts := splitSQLStatements("CREATE TABLE t (x TEXT DEFAULT 'a;b'); -- comment ;\nCREATE TABLE u (y INT);")
	var real []string
	for _, s := range stmts {
		if !isCommentOnly(s) {
			real = append(real, s)
		}
	}
	if len(real) != 2 {
		t.Fatalf("statements = %d (%q)", len(real), real)
	}
}

func TestApplySchemaFastPathSkipsWhenUserVersionMatches(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	handle := mgr.DB()
	if _, err := handle.ExecContext(ctx, "DROP TABLE live_quotes"); err != nil {
		t.Fatal(err)
	}
	report, err := ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("fast-path ApplySchema: %v", err)
	}
	if report.Applied {
		t.Fatalf("expected Applied=false on matching user_version fast path, got true")
	}
	var count int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='live_quotes'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected fast path to skip recreating live_quotes, got count=%d", count)
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA user_version = 4"); err != nil {
		t.Fatal(err)
	}
	report, err = ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("bumped ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Fatalf("expected Applied=true after user_version mismatch")
	}
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='live_quotes'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected live_quotes to be recreated, got count=%d", count)
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, SchemaUserVersion)
	}
}

func TestApplySchemaDoesNotAlterExistingTableColumnsOrChecks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	handle := mgr.DB()
	if _, err := handle.ExecContext(ctx, `
		CREATE TABLE items (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL CHECK (status IN ('A'))
		) STRICT;
	`); err != nil {
		t.Fatal(err)
	}
	updatedSchema := `
		CREATE TABLE items (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL CHECK (status IN ('A', 'B')),
			extra TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE INDEX idx_items_status ON items (status);
	`
	report, err := ApplySchemaWithOptions(ctx, handle, updatedSchema, ApplySchemaOptions{Backup: false})
	if err != nil {
		t.Fatalf("ApplySchemaWithOptions: %v", err)
	}
	if !report.Applied {
		t.Fatalf("expected Applied=true because new index is missing")
	}
	cols, err := tableColumns(ctx, handle, "items")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cols {
		if c == "extra" {
			t.Fatalf("unexpected column extra added to existing table: %v", cols)
		}
	}
	if _, err := handle.ExecContext(ctx, "INSERT INTO items (id, status) VALUES (1, 'B')"); err == nil {
		t.Fatalf("expected CHECK constraint on existing table to remain unchanged")
	}
	var idxCount int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_items_status'").Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 1 {
		t.Fatalf("expected new index idx_items_status to be created, got count=%d", idxCount)
	}
}

func TestApplySchemaLeavesRemovedWatchlistTableIntact(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	handle := mgr.DB()
	if _, err := handle.ExecContext(ctx, `
		CREATE TABLE watchlist_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_name TEXT NOT NULL DEFAULT 'Default',
			instrument_id INTEGER NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
			target_price_micros INTEGER CHECK (target_price_micros IS NULL OR target_price_micros > 0),
			target_currency TEXT,
			notes TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
			updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
			UNIQUE (group_name, instrument_id)
		) STRICT;
		CREATE INDEX idx_watchlist_items_group ON watchlist_items (group_name);
		CREATE INDEX idx_watchlist_items_instrument ON watchlist_items (instrument_id);
		PRAGMA user_version = 4;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplySchema(ctx, handle); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	var count int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='watchlist_items'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected removed watchlist_items table to remain intact, got count=%d", count)
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, SchemaUserVersion)
	}
}

func TestFreshTransactionsSourceAllowsUppercaseSlugs(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	handle := mgr.DB()
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, SchemaUserVersion)
	}
	var accID int64
	if err := handle.QueryRowContext(ctx,
		"INSERT INTO accounts (name, broker, account_type, currency) VALUES ('A', 'B', 'BROKERAGE', 'PLN') RETURNING id").Scan(&accID); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"MANUAL", "BOSSA", "XTB", "MBANK", "GENERIC_CSV"} {
		if _, err := handle.ExecContext(ctx,
			"INSERT INTO transactions (account_id, tx_type, trade_date, currency, source) VALUES (?, 'DEPOSIT', '2026-01-02', 'PLN', ?)",
			accID, slug); err != nil {
			t.Fatalf("source %q insert: %v", slug, err)
		}
	}
	for _, bad := range []string{"", "   ", "mbank", "MY SOURCE", "BOSSA!", "_BOSSA"} {
		if _, err := handle.ExecContext(ctx,
			"INSERT INTO transactions (account_id, tx_type, trade_date, currency, source) VALUES (?, 'DEPOSIT', '2026-01-02', 'PLN', ?)",
			accID, bad); err == nil {
			t.Fatalf("source %q insert should fail", bad)
		}
	}
}

func TestTransactionsSourceMigrationPreservesDataAndIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	handle := mgr.DB()
	legacySchema := strings.Replace(EmbeddedSchema(),
		"CHECK (length(trim(source)) > 0 AND source = upper(source) AND source GLOB '[A-Z0-9]*' AND source NOT GLOB '*[^A-Z0-9_]*')",
		"CHECK (source IN ('MANUAL', 'BOSSA', 'XTB'))", 1)
	if legacySchema == EmbeddedSchema() {
		t.Fatal("legacy schema replacement failed")
	}
	if _, err := ApplySchemaWithOptions(ctx, handle, legacySchema, ApplySchemaOptions{Backup: false}); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	var accID, instID int64
	if err := handle.QueryRowContext(ctx,
		"INSERT INTO accounts (name, broker, account_type, currency) VALUES ('Legacy', 'B', 'BROKERAGE', 'PLN') RETURNING id").Scan(&accID); err != nil {
		t.Fatal(err)
	}
	if err := handle.QueryRowContext(ctx,
		"INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency) VALUES ('XWAR', 'CDR', 'CDR', 'EQUITY', 'PLN') RETURNING id").Scan(&instID); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, `
		INSERT INTO transactions (account_id, instrument_id, tx_type, trade_date, currency, source, external_id, import_hash)
		VALUES (?, ?, 'BUY', '2026-01-02', 'PLN', 'BOSSA', 'ext-1', 'hash-1')`, accID, instID); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx,
		"INSERT INTO transactions (account_id, tx_type, trade_date, currency, source) VALUES (?, 'DEPOSIT', '2026-01-02', 'PLN', 'MBANK')", accID); err == nil {
		t.Fatal("expected MBANK insert to fail before migration")
	}

	report, err := ApplySchemaWithOptions(ctx, handle, EmbeddedSchema(), ApplySchemaOptions{Backup: false})
	if err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Error("expected report.Applied=true after transactions migration")
	}
	ddl, err := tableDDL(ctx, handle, "transactions")
	if err != nil || !TransactionsHasFlexibleSourceCheck(ddl) {
		t.Fatalf("post-migration DDL lacks flexible source check: %q err=%v", ddl, err)
	}
	var source string
	if err := handle.QueryRowContext(ctx, "SELECT source FROM transactions WHERE external_id='ext-1'").Scan(&source); err != nil {
		t.Fatalf("preserved row: %v", err)
	}
	if source != "BOSSA" {
		t.Errorf("preserved source = %q, want BOSSA", source)
	}
	for _, idx := range []string{
		"uq_transactions_account_external_id",
		"uq_transactions_account_import_hash",
		"idx_transactions_account_date",
		"idx_transactions_instrument_date",
		"idx_transactions_trade_date",
	} {
		var n int
		if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='transactions' AND name=?", idx).Scan(&n); err != nil || n != 1 {
			t.Errorf("index %s preserved count=%d err=%v", idx, n, err)
		}
	}
	var violations int
	if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		t.Fatal(err)
	}
	if violations != 0 {
		t.Errorf("foreign_key_check violations = %d", violations)
	}
	if _, err := handle.ExecContext(ctx,
		"INSERT INTO transactions (account_id, tx_type, trade_date, currency, source) VALUES (?, 'DEPOSIT', '2026-01-02', 'PLN', 'MBANK')", accID); err != nil {
		t.Fatalf("MBANK insert after migration: %v", err)
	}
	report, err = ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("second apply after migration: %v", err)
	}
	if report.Applied {
		t.Error("second apply should be a no-op")
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Errorf("user_version = %d, want %d", v, SchemaUserVersion)
	}
}

func TestBenchmarkPricesSymbolMigrationAddsColumnAndPreservesRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-bench.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	handle := mgr.DB()
	legacy := strings.Replace(EmbeddedSchema(), "\n    symbol TEXT NOT NULL DEFAULT '',", "", 1)
	if legacy == EmbeddedSchema() {
		t.Fatal("legacy schema replacement failed")
	}
	if _, err := ApplySchemaWithOptions(ctx, handle, legacy, ApplySchemaOptions{Backup: false}); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	ddl, err := tableDDL(ctx, handle, "benchmark_prices")
	if err != nil {
		t.Fatal(err)
	}
	if BenchmarkPricesHasSymbolColumn(ddl) {
		t.Fatalf("legacy benchmark_prices unexpectedly has symbol column: %q", ddl)
	}
	if _, err := handle.ExecContext(ctx,
		"INSERT INTO benchmark_prices (benchmark_key, price_date, close_micros, currency, source) VALUES ('mwig40', '2024-01-02', 11114790000, 'PLN', 'YFINANCE')"); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA user_version = 7"); err != nil {
		t.Fatal(err)
	}

	report, err := ApplySchemaWithOptions(ctx, handle, EmbeddedSchema(), ApplySchemaOptions{Backup: false})
	if err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Error("expected report.Applied=true after benchmark symbol migration")
	}
	ddl, err = tableDDL(ctx, handle, "benchmark_prices")
	if err != nil || !BenchmarkPricesHasSymbolColumn(ddl) {
		t.Fatalf("post-migration DDL lacks symbol column: %q err=%v", ddl, err)
	}
	var symbol string
	if err := handle.QueryRowContext(ctx,
		"SELECT symbol FROM benchmark_prices WHERE benchmark_key = 'mwig40' AND price_date = '2024-01-02'").Scan(&symbol); err != nil {
		t.Fatalf("preserved row: %v", err)
	}
	if symbol != "" {
		t.Errorf("migrated legacy symbol = %q, want empty", symbol)
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Errorf("user_version = %d, want %d", v, SchemaUserVersion)
	}
	report, err = ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("second apply after migration: %v", err)
	}
	if report.Applied || len(report.Statements) != 0 {
		t.Errorf("second apply: Applied=%v statements=%d, want false/0", report.Applied, len(report.Statements))
	}
}

func TestInstrumentsQuantityUnitMigrationAddsColumnAndPreservesRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-qty.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	handle := mgr.DB()
	legacy := strings.Replace(EmbeddedSchema(), "\n    quantity_unit TEXT NOT NULL DEFAULT 'UNIT' CHECK (quantity_unit IN ('UNIT', 'GRAM', 'TROY_OZ')),", "", 1)
	if legacy == EmbeddedSchema() {
		t.Fatal("legacy schema replacement failed")
	}
	if _, err := ApplySchemaWithOptions(ctx, handle, legacy, ApplySchemaOptions{Backup: false}); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	ddl, err := tableDDL(ctx, handle, "instruments")
	if err != nil {
		t.Fatal(err)
	}
	if InstrumentsHasQuantityUnitColumn(ddl) {
		t.Fatalf("legacy instruments unexpectedly has quantity_unit column: %q", ddl)
	}
	if _, err := handle.ExecContext(ctx,
		"INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency) VALUES ('XNAS', 'AAPL', 'Apple', 'EQUITY', 'USD')"); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA user_version = 8"); err != nil {
		t.Fatal(err)
	}

	report, err := ApplySchemaWithOptions(ctx, handle, EmbeddedSchema(), ApplySchemaOptions{Backup: false})
	if err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Error("expected report.Applied=true after quantity_unit migration")
	}
	ddl, err = tableDDL(ctx, handle, "instruments")
	if err != nil || !InstrumentsHasQuantityUnitColumn(ddl) {
		t.Fatalf("post-migration DDL lacks quantity_unit column: %q err=%v", ddl, err)
	}
	var unit string
	if err := handle.QueryRowContext(ctx, "SELECT quantity_unit FROM instruments WHERE ticker = 'AAPL'").Scan(&unit); err != nil {
		t.Fatalf("preserved row: %v", err)
	}
	if unit != "UNIT" {
		t.Errorf("migrated legacy quantity_unit = %q, want UNIT", unit)
	}
	if _, err := handle.ExecContext(ctx, "UPDATE instruments SET quantity_unit = 'BAD' WHERE ticker = 'AAPL'"); err == nil {
		t.Error("expected CHECK constraint failure for invalid quantity_unit")
	}
	if _, err := handle.ExecContext(ctx, "UPDATE instruments SET quantity_unit = 'GRAM' WHERE ticker = 'AAPL'"); err != nil {
		t.Fatalf("update valid quantity_unit: %v", err)
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Errorf("user_version = %d, want %d", v, SchemaUserVersion)
	}
	report, err = ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("second apply after migration: %v", err)
	}
	if report.Applied || len(report.Statements) != 0 {
		t.Errorf("second apply: Applied=%v statements=%d, want false/0", report.Applied, len(report.Statements))
	}
}

func TestInstrumentsHasQuantityUnitColumnVariants(t *testing.T) {
	full := `CREATE TABLE instruments (ticker TEXT, quantity_unit TEXT NOT NULL DEFAULT 'UNIT') STRICT`
	if !InstrumentsHasQuantityUnitColumn(full) {
		t.Error("plain quantity_unit column should match")
	}
	quoted := `CREATE TABLE instruments ("ticker" TEXT, "quantity_unit" TEXT NOT NULL DEFAULT 'UNIT') STRICT`
	if !InstrumentsHasQuantityUnitColumn(quoted) {
		t.Error("quoted quantity_unit column should match")
	}
	if InstrumentsHasQuantityUnitColumn(`CREATE TABLE instruments (ticker TEXT, currency TEXT) STRICT`) {
		t.Error("schema without quantity_unit column must not match")
	}
	if InstrumentsHasQuantityUnitColumn(`CREATE TABLE instruments (ticker TEXT, quantity_unit_note TEXT) STRICT`) {
		t.Error("similar column name must not match")
	}
	if InstrumentsHasQuantityUnitColumn("") {
		t.Error("empty DDL must not match")
	}
}

func TestBenchmarkPricesHasSymbolColumnVariants(t *testing.T) {
	full := `CREATE TABLE benchmark_prices (benchmark_key TEXT, symbol TEXT NOT NULL DEFAULT '', price_date TEXT) STRICT`
	if !BenchmarkPricesHasSymbolColumn(full) {
		t.Error("plain symbol column should match")
	}
	quoted := `CREATE TABLE benchmark_prices ("benchmark_key" TEXT, "symbol" TEXT NOT NULL DEFAULT '') STRICT`
	if !BenchmarkPricesHasSymbolColumn(quoted) {
		t.Error("quoted symbol column should match")
	}
	if BenchmarkPricesHasSymbolColumn(`CREATE TABLE benchmark_prices (benchmark_key TEXT, price_date TEXT) STRICT`) {
		t.Error("schema without symbol column must not match")
	}
	if BenchmarkPricesHasSymbolColumn(`CREATE TABLE benchmark_prices (benchmark_key TEXT, symbol_name TEXT) STRICT`) {
		t.Error("similar column name must not match")
	}
	if BenchmarkPricesHasSymbolColumn("") {
		t.Error("empty DDL must not match")
	}
}

func TestTransactionsHasFlexibleSourceCheckVariants(t *testing.T) {
	full := `CHECK (length(trim(source)) > 0 AND source = upper(source) AND source GLOB '[A-Z0-9]*' AND source NOT GLOB '*[^A-Z0-9_]*')`
	if !TransactionsHasFlexibleSourceCheck(full) {
		t.Error("plain slug-limited form should match")
	}
	quoted := `CHECK (length(trim("source")) > 0 AND "source" = UPPER("source") AND "source" GLOB '[A-Z0-9]*' AND "source" NOT GLOB '*[^A-Z0-9_]*')`
	if !TransactionsHasFlexibleSourceCheck(quoted) {
		t.Error("quoted uppercase slug-limited form should match")
	}
	if TransactionsHasFlexibleSourceCheck(`CHECK (length(trim(source)) > 0 AND source = upper(source))`) {
		t.Error("old flexible form without slug restriction must not match")
	}
	if TransactionsHasFlexibleSourceCheck(`CHECK (source_other = upper(source_other))`) {
		t.Error("identifier without boundary must not match")
	}
	if TransactionsHasFlexibleSourceCheck(`CHECK (source = upper(source) AND source GLOB '[A-Z0-9]*')`) {
		t.Error("missing non-empty check must not match")
	}
	if TransactionsHasFlexibleSourceCheck(`CHECK (source IN ('MANUAL', 'BOSSA', 'XTB'))`) {
		t.Error("legacy form must not match")
	}
	if TransactionsHasFlexibleSourceCheck("") {
		t.Error("empty must not match")
	}
}

var _ = sql.ErrNoRows
var _ = os.Stat
