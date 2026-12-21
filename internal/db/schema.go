package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed schema.sql
var embeddedSchema string

// EmbeddedSchema returns the schema.sql text embedded at build time.
// It originated byte-identical to the Python prototype's schema.sql and
// is now the single source of truth (schema tests guard its behavior).
func EmbeddedSchema() string { return embeddedSchema }

const etlRunsMigrationTable = "_etl_runs_cpi_migration"

var (
	etlRunsCPICheckRe = regexp.MustCompile(`(?is)\bCHECK\s*\(\s*(?:"job_type"|job_type)\s+IN\s*\([^)]*'CPI'[^)]*\)\s*\)`)
	etlRunsCreateRe   = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"etl_runs"|etl_runs)\s*\(`)
	createTableRe     = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+`)
	createUniqueIdxRe = regexp.MustCompile(`(?i)\bCREATE\s+UNIQUE\s+INDEX\s+`)
	createIndexRe     = regexp.MustCompile(`(?i)\bCREATE\s+INDEX\s+`)
)

// SchemaUserVersion is stamped into PRAGMA user_version after the
// embedded schema has been fully applied (pin-o9af). Bump it whenever
// embeddedSchema changes in a way the idempotent full apply would need
// to detect. Databases at this version skip the full apply on startup;
// databases at 0 (fresh, Python-created, or pre-stamp Go) or any other
// version always run the full apply first and are then stamped. The
// pragma was previously unused anywhere in this codebase.
// v2 (pin-k6cz): adds idx_market_prices_inst_date_close covering index.
const SchemaUserVersion = 5

func schemaUserVersion(ctx context.Context, handle *sql.DB) (int, error) {
	var v int
	if err := handle.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("read user_version: %w", err)
	}
	return v, nil
}

func stampSchemaUserVersion(ctx context.Context, handle *sql.DB) error {
	if _, err := handle.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", SchemaUserVersion)); err != nil {
		return fmt.Errorf("stamp user_version: %w", err)
	}
	return nil
}

// ApplyReport summarizes ApplySchema, mirroring schema.py ApplyReport.
type ApplyReport struct {
	Applied     bool
	Statements  []string
	BackupPath  string
	JournalMode string
}

// ApplySchemaOptions mirrors schema.py apply_schema keyword arguments.
type ApplySchemaOptions struct {
	Backup    bool
	BackupDir string
}

// EtlRunsHasCPICheck reports whether etl_runs DDL permits 'CPI' in job_type.
func EtlRunsHasCPICheck(ddl string) bool {
	return etlRunsCPICheckRe.MatchString(ddl)
}

// splitSQLStatements splits a SQL script on top-level semicolons, honoring
// single-quoted strings and -- line comments.
func splitSQLStatements(script string) []string {
	var out []string
	var b strings.Builder
	inQuote, inComment := false, false
	runes := []rune(script)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if inComment {
			b.WriteRune(ch)
			if ch == '\n' {
				inComment = false
			}
			continue
		}
		if inQuote {
			b.WriteRune(ch)
			if ch == '\'' {
				if i+1 < len(runes) && runes[i+1] == '\'' {
					b.WriteRune('\'')
					i++
					continue
				}
				inQuote = false
			}
			continue
		}
		if ch == '-' && i+1 < len(runes) && runes[i+1] == '-' {
			inComment = true
			b.WriteString("--")
			i++
			continue
		}
		if ch == '\'' {
			inQuote = true
			b.WriteRune(ch)
			continue
		}
		if ch == ';' {
			b.WriteRune(';')
			stmt := strings.TrimSpace(b.String())
			if stmt != "" && stmt != ";" {
				// Drop comment-only fragments.
				if strings.Trim(strings.TrimSpace(strings.TrimPrefix(stmt, "--")), ";") != "" || !strings.HasPrefix(stmt, "--") {
					out = append(out, stmt)
				}
			}
			b.Reset()
			continue
		}
		b.WriteRune(ch)
	}
	if tail := strings.TrimSpace(b.String()); tail != "" {
		out = append(out, tail)
	}
	return out
}

// isCommentOnly reports whether stmt contains no executable SQL.
func isCommentOnly(stmt string) bool {
	for _, line := range strings.Split(stmt, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		return false
	}
	return true
}

// extractCreateTable returns the CREATE TABLE statement for name (..)
// including an optional trailing STRICT, or "" if not found.
func extractCreateTable(script, name string) string {
	re := regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"` + regexp.QuoteMeta(name) + `"|` + regexp.QuoteMeta(name) + `)\s*\(`)
	loc := re.FindStringIndex(script)
	if loc == nil {
		return ""
	}
	pos := loc[1] - 1 // at '('
	depth := 0
	inQuote, inComment := false, false
	start := loc[0]
	i := pos
	for i < len(script) {
		ch := script[i]
		if inComment {
			if ch == '\n' {
				inComment = false
			}
			i++
			continue
		}
		if inQuote {
			if ch == '\'' {
				if i+1 < len(script) && script[i+1] == '\'' {
					i += 2
					continue
				}
				inQuote = false
			}
			i++
			continue
		}
		if ch == '-' && i+1 < len(script) && script[i+1] == '-' {
			inComment = true
			i += 2
			continue
		}
		if ch == '\'' {
			inQuote = true
		} else if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				i++
				break
			}
		}
		i++
	}
	if depth != 0 {
		return ""
	}
	tail := script[i:]
	m := regexp.MustCompile(`(?i)^\s*(?:STRICT\b)?`).FindString(tail)
	end := i + len(m)
	return strings.TrimSpace(script[start:end])
}

func targetEtlRunsCreateSQL(schemaText string) string {
	create := extractCreateTable(schemaText, "etl_runs")
	if create == "" || !EtlRunsHasCPICheck(create) {
		return ""
	}
	return create
}

// idempotent rewrites CREATE TABLE / CREATE [UNIQUE] INDEX to their
// IF NOT EXISTS forms (statements already carrying IF NOT EXISTS are
// left untouched; RE2 has no lookahead, so this is checked manually).
func idempotent(stmt string) string {
	if strings.Contains(strings.ToUpper(stmt), "IF NOT EXISTS") {
		return stmt
	}
	stmt = createTableRe.ReplaceAllString(stmt, "CREATE TABLE IF NOT EXISTS ")
	stmt = createUniqueIdxRe.ReplaceAllString(stmt, "CREATE UNIQUE INDEX IF NOT EXISTS ")
	stmt = createIndexRe.ReplaceAllString(stmt, "CREATE INDEX IF NOT EXISTS ")
	return stmt
}

// tableDDL fetches sqlite_master sql for a table, "" if absent.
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

func hasAnyTable(ctx context.Context, handle *sql.DB) (bool, error) {
	var n int
	err := handle.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").Scan(&n)
	return n > 0, err
}

func journalMode(ctx context.Context, handle *sql.DB) (string, error) {
	var mode string
	err := handle.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode)
	if err != nil {
		return "", err
	}
	return strings.ToLower(mode), nil
}

// ApplySchema applies the embedded schema to handle: fresh databases get
// the full schema in one transaction; existing databases get missing
// objects (IF NOT EXISTS form) plus the etl_runs 'CPI' CHECK migration
// when needed. A VACUUM INTO backup is taken first unless
// opts.Backup is false.
func ApplySchema(ctx context.Context, handle *sql.DB) (ApplyReport, error) {
	return ApplySchemaWithOptions(ctx, handle, embeddedSchema, ApplySchemaOptions{Backup: true})
}

// ApplySchemaWithOptions is ApplySchema with explicit schema text/options
// (used by tests with custom schema texts).
func ApplySchemaWithOptions(ctx context.Context, handle *sql.DB, schemaText string, opts ApplySchemaOptions) (ApplyReport, error) {
	// Fast path (pin-o9af): a database stamped at SchemaUserVersion has
	// already had this exact embedded schema fully applied, so skip the
	// statement split, sqlite_master scans and regexes and return after
	// verifying WAL. Only the embedded schema participates: a custom
	// schemaText must never be stamped nor fast-pathed (tests/downstream
	// callers pass EmbeddedSchema() verbatim when they want this).
	if schemaText == embeddedSchema {
		v, err := schemaUserVersion(ctx, handle)
		if err != nil {
			return ApplyReport{}, fmt.Errorf("inspect schema: %w", err)
		}
		if v == SchemaUserVersion {
			mode, err := journalMode(ctx, handle)
			if err != nil {
				return ApplyReport{}, fmt.Errorf("read journal_mode: %w", err)
			}
			if mode != "wal" {
				return ApplyReport{JournalMode: mode}, fmt.Errorf("expected journal_mode=wal after schema apply, got %q", mode)
			}
			return ApplyReport{JournalMode: mode}, nil
		}
	}
	// Ensure WAL (RW connections already carry it via DSN pragma).
	_, _ = handle.ExecContext(ctx, "PRAGMA journal_mode = WAL")

	exists, err := hasAnyTable(ctx, handle)
	if err != nil {
		return ApplyReport{}, fmt.Errorf("inspect schema: %w", err)
	}
	stmts := splitSQLStatements(schemaText)
	var executable []string
	for _, s := range stmts {
		if !isCommentOnly(s) {
			executable = append(executable, s)
		}
	}

	report := ApplyReport{}

	if !exists {
		tx, err := handle.BeginTx(ctx, nil)
		if err != nil {
			return ApplyReport{}, fmt.Errorf("begin schema tx: %w", err)
		}
		for _, s := range executable {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				_ = tx.Rollback()
				return ApplyReport{}, fmt.Errorf("apply schema: %w (statement: %.80s)", err, s)
			}
			report.Statements = append(report.Statements, s)
		}
		if err := tx.Commit(); err != nil {
			return ApplyReport{}, fmt.Errorf("commit schema: %w", err)
		}
		report.Applied = true
	} else {
		needsMigration := false
		if ddl, err := tableDDL(ctx, handle, "etl_runs"); err == nil && ddl != "" {
			needsMigration = !EtlRunsHasCPICheck(ddl) && targetEtlRunsCreateSQL(schemaText) != ""
		} else if err != nil {
			return ApplyReport{}, fmt.Errorf("inspect etl_runs: %w", err)
		}

		// Work out whether any objects are missing.
		missing := missingStatements(ctx, handle, executable)
		var obsolete []string
		if schemaText == embeddedSchema {
			obsolete, err = obsoleteIndexStatements(ctx, handle)
			if err != nil {
				return ApplyReport{}, err
			}
		}

		if needsMigration || len(missing) > 0 || len(obsolete) > 0 {
			if opts.Backup {
				if bp, berr := backupVacuumIntoHandle(ctx, handle, "", opts.BackupDir); berr == nil {
					report.BackupPath = bp
				} else {
					return ApplyReport{}, fmt.Errorf("pre-apply backup: %w", berr)
				}
			}
			if needsMigration {
				migStmts, err := migrateEtlRunsCPICheck(ctx, handle, schemaText)
				if err != nil {
					return ApplyReport{}, err
				}
				if len(migStmts) > 0 {
					report.Statements = append(report.Statements, migStmts...)
					report.Applied = true
				}
			}
			if len(missing) > 0 || len(obsolete) > 0 {
				tx, err := handle.BeginTx(ctx, nil)
				if err != nil {
					return ApplyReport{}, fmt.Errorf("begin schema tx: %w", err)
				}
				for _, s := range obsolete {
					if _, err := tx.ExecContext(ctx, s); err != nil {
						_ = tx.Rollback()
						return ApplyReport{}, fmt.Errorf("drop obsolete schema objects: %w", err)
					}
					report.Statements = append(report.Statements, s)
				}
				for _, s := range missing {
					if _, err := tx.ExecContext(ctx, s); err != nil {
						_ = tx.Rollback()
						return ApplyReport{}, fmt.Errorf("apply missing schema objects: %w", err)
					}
					report.Statements = append(report.Statements, s)
				}
				if err := tx.Commit(); err != nil {
					return ApplyReport{}, fmt.Errorf("commit schema: %w", err)
				}
				report.Applied = true
			}
		}
	}

	mode, err := journalMode(ctx, handle)
	if err != nil {
		return ApplyReport{}, fmt.Errorf("read journal_mode: %w", err)
	}
	report.JournalMode = mode
	if mode != "wal" {
		return report, fmt.Errorf("expected journal_mode=wal after schema apply, got %q", mode)
	}
	// Stamp only after the full apply (and WAL verification) succeeded:
	// a crash before this point leaves user_version behind, so the next
	// startup simply re-runs the idempotent full apply.
	if schemaText == embeddedSchema {
		if err := stampSchemaUserVersion(ctx, handle); err != nil {
			return report, err
		}
	}
	return report, nil
}

func obsoleteIndexStatements(ctx context.Context, handle *sql.DB) ([]string, error) {
	var out []string
	for _, name := range []string{"idx_fx_rates_currency_date"} {
		var n int
		if err := handle.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", name).Scan(&n); err != nil {
			return nil, fmt.Errorf("inspect obsolete index %s: %w", name, err)
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("DROP INDEX %q", name))
		}
	}
	return out, nil
}

// missingStatements returns idempotent statements for tables/indexes that
// do not exist yet in the database.
func missingStatements(ctx context.Context, handle *sql.DB, executable []string) []string {
	existing := map[string]bool{}
	rows, err := handle.QueryContext(ctx, "SELECT type, name FROM sqlite_master")
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err == nil {
			existing[name] = true
		}
	}
	var out []string
	for _, s := range executable {
		name := createdObjectName(s)
		if name == "" || !existing[name] {
			out = append(out, idempotent(s))
		}
	}
	return out
}

var createObjectRe = regexp.MustCompile(`(?i)\bCREATE\s+(?:TABLE|UNIQUE\s+INDEX|INDEX)\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"([^"]+)"|([A-Za-z0-9_]+))`)

func createdObjectName(stmt string) string {
	m := createObjectRe.FindStringSubmatch(stmt)
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

// migrateEtlRunsCPICheck rebuilds etl_runs in place to add 'CPI' to the
// job_type CHECK, preserving data, indexes/triggers, and FK integrity.
// Mirrors schema.py _migrate_etl_runs_cpi_check.
func migrateEtlRunsCPICheck(ctx context.Context, handle *sql.DB, schemaText string) ([]string, error) {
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
	defer func() { _, _ = conn.ExecContext(ctx, "PRAGMA foreign_keys = ON") }()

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

	// Existing indexes/triggers on etl_runs, indexes first.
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
	quote := func(id string) string { return `"` + strings.ReplaceAll(id, `"`, `""`) + `"` }
	quoted := make([]string, len(shared))
	for i, c := range shared {
		quoted[i] = quote(c)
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
	// FK check via tx.
	fkRows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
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
	stmts := []string{tempCreate, insertSQL, dropSQL, renameSQL}
	return append(stmts, existingObjects...), nil
}

func tableColumns(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, strings.ReplaceAll(table, `"`, `""`)))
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

// backupVacuumIntoHandle runs VACUUM INTO a timestamped file under backupDir
// (default: <dbPath dir>/backups). dbPath is only used for naming/defaults;
// when empty "pingfin" is used. Mirrors schema.py backup_db_vacuum_into.
func backupVacuumIntoHandle(ctx context.Context, handle *sql.DB, dbPath, backupDir string) (string, error) {
	stem := "pingfin"
	dir := backupDir
	if dbPath != "" {
		stem = strings.TrimSuffix(filepath.Base(dbPath), filepath.Ext(dbPath))
		if dir == "" {
			dir = filepath.Join(filepath.Dir(dbPath), "backups")
		}
	}
	if dir == "" {
		dir = "backups"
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

// BackupVacuumInto backs up this manager's database via VACUUM INTO.
func (m *DBManager) BackupVacuumInto(ctx context.Context, backupDir string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.db == nil {
		return "", fmt.Errorf("db manager for %q is closed", m.path)
	}
	return backupVacuumIntoHandle(ctx, m.db, m.path, backupDir)
}
