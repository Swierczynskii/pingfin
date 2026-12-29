package ops

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/filelock"
	"pingfin/internal/sqlutil"
)

const SQLiteHeaderMagic = "SQLite format 3\x00"

var requiredCoreTables = map[string]bool{
	"accounts":       true,
	"instruments":    true,
	"transactions":   true,
	"bond_purchases": true,
	"cpi_monthly":    true,
	"app_settings":   true,
	"etl_runs":       true,
}

type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

type RestoreResult struct {
	DBPath       string
	SnapshotPath string
	TableCounts  map[string]int
	JournalMode  string
}

func listTables(ctx context.Context, handle *sql.DB) ([]string, error) {
	rows, err := handle.QueryContext(ctx, `
		SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func collectTableCounts(ctx context.Context, handle *sql.DB) (map[string]int, error) {
	tables, err := listTables(ctx, handle)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(tables))
	for _, table := range tables {
		var n int
		if err := handle.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s", sqlutil.QuoteIdentifier(table))).Scan(&n); err != nil {
			return nil, err
		}
		counts[table] = n
	}
	return counts, nil
}

func validateSQLiteCandidate(ctx context.Context, candidatePath string) error {
	mgr, err := db.OpenReadOnly(candidatePath)
	if err != nil {
		return &ValidationError{Message: fmt.Sprintf("Unable to open uploaded file as SQLite database: %v", err)}
	}
	defer func() { _ = mgr.Close() }()
	handle := mgr.DB()

	rows, err := handle.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return &ValidationError{Message: fmt.Sprintf("SQLite integrity check failed: %v", err)}
	}
	var integrityMessages []string
	for rows.Next() {
		var msg string
		if err := rows.Scan(&msg); err != nil {
			_ = rows.Close()
			return &ValidationError{Message: fmt.Sprintf("SQLite integrity check failed: %v", err)}
		}
		integrityMessages = append(integrityMessages, msg)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return &ValidationError{Message: fmt.Sprintf("SQLite integrity check failed: %v", err)}
	}
	if len(integrityMessages) != 1 || integrityMessages[0] != "ok" {
		detail := strings.Join(integrityMessages[:min(5, len(integrityMessages))], "; ")
		if detail == "" {
			detail = "unknown integrity error"
		}
		return &ValidationError{Message: fmt.Sprintf("SQLite integrity check failed: %s", detail)}
	}

	fkRows, err := handle.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return &ValidationError{Message: fmt.Sprintf("SQLite foreign key check failed: %v", err)}
	}
	fkCount := 0
	for fkRows.Next() {
		fkCount++
	}
	_ = fkRows.Close()
	if err := fkRows.Err(); err != nil {
		return &ValidationError{Message: fmt.Sprintf("SQLite foreign key check failed: %v", err)}
	}
	if fkCount > 0 {
		return &ValidationError{Message: fmt.Sprintf("SQLite foreign key check failed (%d violation(s))", fkCount)}
	}

	tables, err := listTables(ctx, handle)
	if err != nil {
		return &ValidationError{Message: fmt.Sprintf("SQLite integrity check failed: %v", err)}
	}
	existing := make(map[string]bool, len(tables))
	for _, t := range tables {
		existing[t] = true
	}
	var missing []string
	for t := range requiredCoreTables {
		if !existing[t] {
			missing = append(missing, t)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return &ValidationError{Message: fmt.Sprintf("Uploaded database is missing required schema tables: %s", strings.Join(missing, ", "))}
	}
	return nil
}

func CreateOnlineBackup(ctx context.Context, mgr *db.DBManager, destPath string) (string, error) {
	if mgr == nil {
		return "", fmt.Errorf("create online backup: nil db manager")
	}
	var outPath string
	var err error
	if destPath == "" {
		outPath, err = mgr.BackupVacuumInto(ctx, "")
	} else if info, statErr := os.Stat(destPath); statErr == nil && info.IsDir() {
		outPath, err = mgr.BackupVacuumInto(ctx, destPath)
	} else {
		dir := filepath.Dir(destPath)
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			slog.Error("online backup failed", "dest", destPath, "error", mkErr)
			return "", mkErr
		}
		var generated string
		generated, err = mgr.BackupVacuumInto(ctx, dir)
		if err == nil {
			if rnErr := os.Rename(generated, destPath); rnErr != nil {
				_ = os.Remove(generated)
				err = fmt.Errorf("move backup into place: %w", rnErr)
			} else {
				outPath = destPath
			}
		}
	}
	if err != nil {
		slog.Error("online backup failed", "dest", destPath, "error", err)
		return "", err
	}
	slog.Info("online backup created", "path", outPath)
	return outPath, nil
}

func RestoreDatabase(ctx context.Context, mgr *db.DBManager, uploadedBytes []byte, backupDir string) (*RestoreResult, error) {
	if mgr == nil {
		return nil, fmt.Errorf("restore database: nil db manager")
	}
	target := mgr.Path()
	if abs, err := filepath.Abs(target); err == nil {
		target = abs
	}

	lock := filelock.New(mgr.Path() + ".etl.lock")
	acquired, err := lock.TryAcquire()
	if err != nil {
		return nil, err
	}
	if !acquired {
		return nil, &filelock.AlreadyRunningError{LockPath: lock.Path}
	}
	defer lock.Release()

	if len(uploadedBytes) < len(SQLiteHeaderMagic) || string(uploadedBytes[:len(SQLiteHeaderMagic)]) != SQLiteHeaderMagic {
		return nil, &ValidationError{Message: "Uploaded file is not a valid SQLite 3 database (invalid file header)"}
	}

	tmpDir, err := os.MkdirTemp("", "pingfin-restore-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	candidatePath := filepath.Join(tmpDir, "candidate.db")
	if err := os.WriteFile(candidatePath, uploadedBytes, 0o644); err != nil {
		return nil, err
	}
	slog.Info("database restore started", "target", target, "bytes", len(uploadedBytes))
	if err := validateSQLiteCandidate(ctx, candidatePath); err != nil {
		slog.Warn("database restore candidate validation failed", "target", target, "error", err)
		return nil, err
	}

	snapshotPath := ""
	if info, err := os.Stat(mgr.Path()); err == nil && info.Size() > 0 {
		snap, err := mgr.BackupVacuumInto(ctx, backupDir)
		if err != nil {
			return nil, err
		}
		snapshotPath = snap
		if handle := mgr.DB(); handle != nil {
			if _, err := handle.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
				return nil, fmt.Errorf("checkpoint before restore: %w", err)
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, err
	}
	staged, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".restore-*.tmp")
	if err != nil {
		return nil, err
	}
	stagedPath := staged.Name()
	_ = staged.Close()
	err = mgr.Swap(func() error {
		if err := sqlutil.CopyFile(candidatePath, stagedPath); err != nil {
			_ = os.Remove(stagedPath)
			return err
		}
		sqlutil.CleanupSQLiteSidecars(target)
		_ = os.Remove(target + "-journal")
		if err := os.Rename(stagedPath, target); err != nil {
			_ = os.Remove(stagedPath)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	handle := mgr.DB()
	if handle == nil {
		return nil, fmt.Errorf("db manager closed after restore")
	}
	var journalMode string
	if err := handle.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		return nil, fmt.Errorf("read journal_mode after restore: %w", err)
	}
	counts, err := collectTableCounts(ctx, handle)
	if err != nil {
		return nil, err
	}
	result := &RestoreResult{
		DBPath:       target,
		SnapshotPath: snapshotPath,
		TableCounts:  counts,
		JournalMode:  strings.ToLower(journalMode),
	}
	slog.Info("database restore completed", "target", target, "tables", len(counts), "journal_mode", result.JournalMode)
	return result, nil
}
