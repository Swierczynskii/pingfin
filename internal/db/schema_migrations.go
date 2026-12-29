package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pingfin/internal/sqlutil"
)

const (
	etlRunsMigrationTable      = "_etl_runs_cpi_migration"
	transactionsMigrationTable = "_transactions_source_migration"
)

func tableDDL(ctx context.Context, exec interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, name string) (string, error) {
	var ddl sql.NullString
	err := exec.QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&ddl)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !ddl.Valid {
		return "", nil
	}
	return ddl.String, nil
}

func migrateEtlRunsCPICheck(ctx context.Context, handle *sql.DB, schemaText string) (stmts []string, retErr error) {
	target := targetEtlRunsCreateSQL(schemaText)
	if target == "" {
		return nil, nil
	}
	tempCreate := etlRunsCreateRe.ReplaceAllString(target, fmt.Sprintf(`CREATE TABLE "%s" (`, etlRunsMigrationTable))

	conn, err := handle.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire conn for etl_runs migration: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return nil, fmt.Errorf("disable FKs for migration: %w", err)
	}
	defer func() {
		restoreCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, rerr := conn.ExecContext(restoreCtx, "PRAGMA foreign_keys = ON"); rerr != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			if retErr == nil {
				retErr = fmt.Errorf("restore foreign_keys: %w", rerr)
			}
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin etl_runs migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	ddl, err := tableDDL(ctx, tx, "etl_runs")
	if err != nil {
		return nil, fmt.Errorf("inspect etl_runs for migration: %w", err)
	}
	if ddl == "" || EtlRunsHasCPICheck(ddl) {
		return nil, nil
	}

	objRows, err := tx.QueryContext(ctx, `
		SELECT sql FROM sqlite_master
		WHERE type IN ('index', 'trigger') AND tbl_name = 'etl_runs' AND sql IS NOT NULL
		ORDER BY CASE type WHEN 'index' THEN 0 ELSE 1 END, name`)
	if err != nil {
		return nil, fmt.Errorf("list etl_runs objects: %w", err)
	}
	var existingObjects []string
	for objRows.Next() {
		var s string
		if err := objRows.Scan(&s); err == nil {
			existingObjects = append(existingObjects, s)
		}
	}
	_ = objRows.Close()

	oldCols, err := tableColumns(ctx, tx, "etl_runs")
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS "%s"`, etlRunsMigrationTable)); err != nil {
		return nil, fmt.Errorf("drop temp etl_runs: %w", err)
	}
	if _, err := tx.ExecContext(ctx, tempCreate); err != nil {
		return nil, fmt.Errorf("create temp etl_runs: %w", err)
	}
	newCols, err := tableColumns(ctx, tx, etlRunsMigrationTable)
	if err != nil {
		return nil, err
	}
	newSet := map[string]bool{}
	for _, c := range newCols {
		newSet[c] = true
	}
	var shared []string
	for _, c := range oldCols {
		if newSet[c] {
			shared = append(shared, c)
		}
	}
	if len(shared) == 0 {
		return nil, fmt.Errorf("cannot migrate etl_runs: no shared columns between existing and target table")
	}
	quoted := make([]string, len(shared))
	for i, c := range shared {
		quoted[i] = sqlutil.QuoteIdentifier(c)
	}
	cols := strings.Join(quoted, ", ")
	insertSQL := fmt.Sprintf(`INSERT INTO "%s" (%s) SELECT %s FROM "etl_runs"`, etlRunsMigrationTable, cols, cols)
	dropSQL := `DROP TABLE "etl_runs"`
	renameSQL := fmt.Sprintf(`ALTER TABLE "%s" RENAME TO "etl_runs"`, etlRunsMigrationTable)
	for _, s := range []string{insertSQL, dropSQL, renameSQL} {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return nil, fmt.Errorf("migrate etl_runs (%s): %w", s, err)
		}
	}
	for _, s := range existingObjects {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return nil, fmt.Errorf("recreate etl_runs object after migration: %w", err)
		}
	}
	fkRows, err := tx.QueryContext(ctx, fmt.Sprintf("PRAGMA foreign_key_check(%s)", sqlutil.QuoteIdentifier("etl_runs")))
	if err != nil {
		return nil, fmt.Errorf("foreign_key_check after migration: %w", err)
	}
	hasViolation := fkRows.Next()
	var vTable, vRow, vParent, vFK string
	if hasViolation {
		_ = fkRows.Scan(&vTable, &vRow, &vParent, &vFK)
	}
	_ = fkRows.Close()
	if hasViolation {
		return nil, fmt.Errorf("foreign key violation after etl_runs migration: table=%s row=%s parent=%s fk=%s", vTable, vRow, vParent, vFK)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit etl_runs migration: %w", err)
	}
	committed = true
	stmts = []string{tempCreate, insertSQL, dropSQL, renameSQL}
	return append(stmts, existingObjects...), nil
}

func migrateTransactionsSourceCheck(ctx context.Context, handle *sql.DB, schemaText string) (stmts []string, retErr error) {
	target := targetTransactionsCreateSQL(schemaText)
	if target == "" {
		return nil, nil
	}
	tempCreate := transactionsCreateRe.ReplaceAllString(target, fmt.Sprintf(`CREATE TABLE "%s" (`, transactionsMigrationTable))

	conn, err := handle.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire conn for transactions migration: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return nil, fmt.Errorf("disable FKs for migration: %w", err)
	}
	defer func() {
		restoreCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, rerr := conn.ExecContext(restoreCtx, "PRAGMA foreign_keys = ON"); rerr != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			if retErr == nil {
				retErr = fmt.Errorf("restore foreign_keys: %w", rerr)
			}
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transactions migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	ddl, err := tableDDL(ctx, tx, "transactions")
	if err != nil {
		return nil, fmt.Errorf("inspect transactions for migration: %w", err)
	}
	if ddl == "" || TransactionsHasFlexibleSourceCheck(ddl) {
		return nil, nil
	}

	objRows, err := tx.QueryContext(ctx, `
		SELECT sql FROM sqlite_master
		WHERE type IN ('index', 'trigger') AND tbl_name = 'transactions' AND sql IS NOT NULL
		ORDER BY CASE type WHEN 'index' THEN 0 ELSE 1 END, name`)
	if err != nil {
		return nil, fmt.Errorf("list transactions objects: %w", err)
	}
	var existingObjects []string
	for objRows.Next() {
		var s string
		if err := objRows.Scan(&s); err == nil {
			existingObjects = append(existingObjects, s)
		}
	}
	_ = objRows.Close()

	oldCols, err := tableColumns(ctx, tx, "transactions")
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS "%s"`, transactionsMigrationTable)); err != nil {
		return nil, fmt.Errorf("drop temp transactions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, tempCreate); err != nil {
		return nil, fmt.Errorf("create temp transactions: %w", err)
	}
	newCols, err := tableColumns(ctx, tx, transactionsMigrationTable)
	if err != nil {
		return nil, err
	}
	newSet := map[string]bool{}
	for _, c := range newCols {
		newSet[c] = true
	}
	var shared []string
	for _, c := range oldCols {
		if newSet[c] {
			shared = append(shared, c)
		}
	}
	if len(shared) == 0 {
		return nil, fmt.Errorf("cannot migrate transactions: no shared columns between existing and target table")
	}
	quoted := make([]string, len(shared))
	for i, c := range shared {
		quoted[i] = sqlutil.QuoteIdentifier(c)
	}
	cols := strings.Join(quoted, ", ")
	insertSQL := fmt.Sprintf(`INSERT INTO "%s" (%s) SELECT %s FROM "transactions"`, transactionsMigrationTable, cols, cols)
	dropSQL := `DROP TABLE "transactions"`
	renameSQL := fmt.Sprintf(`ALTER TABLE "%s" RENAME TO "transactions"`, transactionsMigrationTable)
	for _, s := range []string{insertSQL, dropSQL, renameSQL} {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return nil, fmt.Errorf("migrate transactions (%s): %w", s, err)
		}
	}
	for _, s := range existingObjects {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return nil, fmt.Errorf("recreate transactions object after migration: %w", err)
		}
	}
	fkRows, err := tx.QueryContext(ctx, fmt.Sprintf("PRAGMA foreign_key_check(%s)", sqlutil.QuoteIdentifier("transactions")))
	if err != nil {
		return nil, fmt.Errorf("foreign_key_check after migration: %w", err)
	}
	hasViolation := fkRows.Next()
	var vTable, vRow, vParent, vFK string
	if hasViolation {
		_ = fkRows.Scan(&vTable, &vRow, &vParent, &vFK)
	}
	_ = fkRows.Close()
	if hasViolation {
		return nil, fmt.Errorf("foreign key violation after transactions migration: table=%s row=%s parent=%s fk=%s", vTable, vRow, vParent, vFK)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit transactions migration: %w", err)
	}
	committed = true
	stmts = []string{tempCreate, insertSQL, dropSQL, renameSQL}
	return append(stmts, existingObjects...), nil
}

func migrateBenchmarkPricesSymbolColumn(ctx context.Context, handle *sql.DB) ([]string, error) {
	cols, err := tableColumns(ctx, handle, "benchmark_prices")
	if err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, nil
	}
	for _, c := range cols {
		if c == "symbol" {
			return nil, nil
		}
	}
	stmt := "ALTER TABLE benchmark_prices ADD COLUMN symbol TEXT NOT NULL DEFAULT ''"
	if _, err := handle.ExecContext(ctx, stmt); err != nil {
		return nil, fmt.Errorf("migrate benchmark_prices symbol column: %w", err)
	}
	return []string{stmt}, nil
}

func migrateInstrumentsQuantityUnitColumn(ctx context.Context, handle *sql.DB) ([]string, error) {
	cols, err := tableColumns(ctx, handle, "instruments")
	if err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, nil
	}
	for _, c := range cols {
		if c == "quantity_unit" {
			return nil, nil
		}
	}
	stmt := "ALTER TABLE instruments ADD COLUMN quantity_unit TEXT NOT NULL DEFAULT 'UNIT' CHECK (quantity_unit IN ('UNIT', 'GRAM', 'TROY_OZ'))"
	if _, err := handle.ExecContext(ctx, stmt); err != nil {
		return nil, fmt.Errorf("migrate instruments quantity_unit column: %w", err)
	}
	return []string{stmt}, nil
}

func tableColumns(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, sqlutil.QuoteIdentifier(table)))
	if err != nil {
		return nil, fmt.Errorf("table_info %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err == nil {
			cols = append(cols, name)
		}
	}
	return cols, rows.Err()
}

func sqliteMainDBPath(ctx context.Context, handle *sql.DB) string {
	rows, err := handle.QueryContext(ctx, "PRAGMA database_list")
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var seq int
		var name string
		var file sql.NullString
		if err := rows.Scan(&seq, &name, &file); err != nil {
			continue
		}
		if name == "main" && file.Valid && strings.TrimSpace(file.String) != "" {
			return file.String
		}
	}
	return ""
}

func backupVacuumIntoHandle(ctx context.Context, handle *sql.DB, dbPath, backupDir string) (string, error) {
	stem := "pingfin"
	dir := backupDir
	if dbPath == "" {
		dbPath = sqliteMainDBPath(ctx, handle)
	}
	if dbPath != "" && dbPath != ":memory:" {
		if abs, err := filepath.Abs(dbPath); err == nil {
			dbPath = abs
		}
		stem = strings.TrimSuffix(filepath.Base(dbPath), filepath.Ext(dbPath))
		if dir == "" {
			dir = filepath.Join(filepath.Dir(dbPath), "backups")
		}
	}
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "pingfin-backups")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create backup dir: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405_000000Z")
	candidate := filepath.Join(dir, fmt.Sprintf("%s-%s.db", stem, stamp))
	for i := 1; ; i++ {
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			break
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s-%s-%d.db", stem, stamp, i))
	}
	if _, err := handle.ExecContext(ctx, "VACUUM INTO ?", candidate); err != nil {
		return "", fmt.Errorf("vacuum into %q: %w", candidate, err)
	}
	return candidate, nil
}

func (m *DBManager) BackupVacuumInto(ctx context.Context, backupDir string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.db == nil {
		return "", fmt.Errorf("db manager for %q is closed", m.path)
	}
	return backupVacuumIntoHandle(ctx, m.db, m.path, backupDir)
}
