package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed schema.sql
var embeddedSchema string

func EmbeddedSchema() string { return embeddedSchema }

const SchemaUserVersion = 10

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

type ApplyReport struct {
	Applied     bool
	Statements  []string
	BackupPath  string
	JournalMode string
}

type ApplySchemaOptions struct {
	Backup    bool
	BackupDir string
	Force     bool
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

func ApplySchema(ctx context.Context, handle *sql.DB) (ApplyReport, error) {
	return ApplySchemaWithOptions(ctx, handle, embeddedSchema, ApplySchemaOptions{Backup: true})
}

func ApplySchemaWithOptions(ctx context.Context, handle *sql.DB, schemaText string, opts ApplySchemaOptions) (ApplyReport, error) {
	if schemaText == embeddedSchema && !opts.Force {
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
		needsTransactionsMigration := false
		if ddl, err := tableDDL(ctx, handle, "transactions"); err == nil && ddl != "" {
			needsTransactionsMigration = !TransactionsHasFlexibleSourceCheck(ddl) && targetTransactionsCreateSQL(schemaText) != ""
		} else if err != nil {
			return ApplyReport{}, fmt.Errorf("inspect transactions: %w", err)
		}
		needsBenchmarkSymbolMigration := false
		if ddl, err := tableDDL(ctx, handle, "benchmark_prices"); err == nil && ddl != "" {
			target := extractCreateTable(schemaText, "benchmark_prices")
			needsBenchmarkSymbolMigration = !BenchmarkPricesHasSymbolColumn(ddl) && BenchmarkPricesHasSymbolColumn(target)
		} else if err != nil {
			return ApplyReport{}, fmt.Errorf("inspect benchmark_prices: %w", err)
		}
		needsQuantityUnitMigration := false
		if ddl, err := tableDDL(ctx, handle, "instruments"); err == nil && ddl != "" {
			target := extractCreateTable(schemaText, "instruments")
			needsQuantityUnitMigration = !InstrumentsHasQuantityUnitColumn(ddl) && InstrumentsHasQuantityUnitColumn(target)
		} else if err != nil {
			return ApplyReport{}, fmt.Errorf("inspect instruments: %w", err)
		}

		missing := missingStatements(ctx, handle, executable)
		var obsolete []string
		if schemaText == embeddedSchema {
			obsolete, err = obsoleteIndexStatements(ctx, handle)
			if err != nil {
				return ApplyReport{}, err
			}
		}

		if needsMigration || needsTransactionsMigration || needsBenchmarkSymbolMigration || needsQuantityUnitMigration || len(missing) > 0 || len(obsolete) > 0 {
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
			if needsTransactionsMigration {
				migStmts, err := migrateTransactionsSourceCheck(ctx, handle, schemaText)
				if err != nil {
					return ApplyReport{}, err
				}
				if len(migStmts) > 0 {
					report.Statements = append(report.Statements, migStmts...)
					report.Applied = true
				}
			}
			if needsBenchmarkSymbolMigration {
				migStmts, err := migrateBenchmarkPricesSymbolColumn(ctx, handle)
				if err != nil {
					return ApplyReport{}, err
				}
				if len(migStmts) > 0 {
					report.Statements = append(report.Statements, migStmts...)
					report.Applied = true
				}
			}
			if needsQuantityUnitMigration {
				migStmts, err := migrateInstrumentsQuantityUnitColumn(ctx, handle)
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
