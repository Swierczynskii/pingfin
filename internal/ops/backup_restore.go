// Online SQLite backup, validated restore, and full user-data export.
// Port of the Python prototype's ops/backup_restore.py (ADR 2).
package ops

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/etl"
)

// SQLiteHeaderMagic is the 16-byte header every SQLite 3 file starts with.
const SQLiteHeaderMagic = "SQLite format 3\x00"

// RedactedValue replaces secret app_settings values in exports.
const RedactedValue = "[REDACTED]"

// UserOwnedTables is the verbatim Python USER_OWNED_TABLES tuple.
var UserOwnedTables = []string{
	"accounts",
	"instruments",
	"transactions",
	"cash_balances",
	"manual_prices",
	"bond_purchases",
	"bond_redemptions",
	"bond_period_rates",
	"cpi_monthly",
	"app_settings",
}

var requiredCoreTables = map[string]bool{
	"accounts":       true,
	"instruments":    true,
	"transactions":   true,
	"bond_purchases": true,
	"cpi_monthly":    true,
	"app_settings":   true,
	"etl_runs":       true,
}

var secretKeyMarkers = []string{"key", "secret", "token", "password", "passphrase", "credential"}

// ValidationError reports an uploaded SQLite database that failed validation.
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// RestoreResult summarizes a validated restore (Python RestoreResult).
type RestoreResult struct {
	DBPath       string
	SnapshotPath string // "" when no pre-restore snapshot was taken
	TableCounts  map[string]int
	JournalMode  string
}

func isSecretSetting(key string, isSecret bool) bool {
	if isSecret {
		return true
	}
	lowered := strings.ToLower(key)
	for _, marker := range secretKeyMarkers {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

func quoteIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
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
		if err := handle.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s", quoteIdentifier(table))).Scan(&n); err != nil {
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

func cleanupSQLiteSidecars(dbPath string) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(dbPath + suffix)
	}
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// CreateOnlineBackup creates a consistent backup via VACUUM INTO on mgr.
// Empty or directory destPath yields a timestamped file (Python parity).
func CreateOnlineBackup(ctx context.Context, mgr *db.DBManager, destPath string) (string, error) {
	if mgr == nil {
		return "", fmt.Errorf("create online backup: nil db manager")
	}
	if destPath == "" {
		return mgr.BackupVacuumInto(ctx, "")
	}
	if info, err := os.Stat(destPath); err == nil && info.IsDir() {
		return mgr.BackupVacuumInto(ctx, destPath)
	}
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	generated, err := mgr.BackupVacuumInto(ctx, dir)
	if err != nil {
		return "", err
	}
	if err := os.Rename(generated, destPath); err != nil {
		_ = os.Remove(generated)
		return "", fmt.Errorf("move backup into place: %w", err)
	}
	return destPath, nil
}

// RestoreDatabase validates uploadedBytes and atomically replaces the
// manager's database file under the ETL lock, then mgr.Swap() reopens the
// live pool on the restored file (never leaving the old inode behind).
func RestoreDatabase(ctx context.Context, mgr *db.DBManager, uploadedBytes []byte, backupDir string) (*RestoreResult, error) {
	if mgr == nil {
		return nil, fmt.Errorf("restore database: nil db manager")
	}
	target := mgr.Path()
	if abs, err := filepath.Abs(target); err == nil {
		target = abs
	}

	lock := etl.NewEtlLock(mgr.Path())
	if err := lock.Acquire(); err != nil {
		return nil, err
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
	if err := validateSQLiteCandidate(ctx, candidatePath); err != nil {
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
	// Swap closes the live pool before replaceFn runs, guaranteeing no open
	// handle survives on the old inode.
	err = mgr.Swap(func() error {
		if err := copyFile(candidatePath, stagedPath); err != nil {
			_ = os.Remove(stagedPath)
			return err
		}
		cleanupSQLiteSidecars(target)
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
	return &RestoreResult{
		DBPath:       target,
		SnapshotPath: snapshotPath,
		TableCounts:  counts,
		JournalMode:  strings.ToLower(journalMode),
	}, nil
}

// orderedRow preserves column order for JSON/CSV export.
type orderedRow struct {
	keys []string
	vals []any
}

func (r orderedRow) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range r.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		keyJSON, _ := json.Marshal(k)
		buf.Write(keyJSON)
		buf.WriteByte(':')
		valJSON, err := json.Marshal(r.vals[i])
		if err != nil {
			return nil, err
		}
		buf.Write(valJSON)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func normalizeValue(v any) any {
	switch value := v.(type) {
	case []byte:
		return string(value)
	default:
		return v
	}
}

func fetchUserTableRows(ctx context.Context, handle *sql.DB, table string) ([]string, []orderedRow, error) {
	rows, err := handle.QueryContext(ctx, fmt.Sprintf("SELECT * FROM %s ORDER BY 1", quoteIdentifier(table)))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	keyIdx, secretIdx := -1, -1
	for i, c := range columns {
		if c == "key" {
			keyIdx = i
		}
		if c == "is_secret" {
			secretIdx = i
		}
	}
	var out []orderedRow
	for rows.Next() {
		raw := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		vals := make([]any, len(columns))
		for i, v := range raw {
			vals[i] = normalizeValue(v)
		}
		if table == "app_settings" {
			key := ""
			if keyIdx >= 0 {
				if s, ok := vals[keyIdx].(string); ok {
					key = s
				} else if vals[keyIdx] != nil {
					key = fmt.Sprint(vals[keyIdx])
				}
			}
			isSecret := false
			if secretIdx >= 0 {
				switch v := vals[secretIdx].(type) {
				case int64:
					isSecret = v != 0
				case string:
					isSecret = v == "1" || strings.EqualFold(v, "true")
				}
			}
			if isSecretSetting(key, isSecret) {
				for i, c := range columns {
					if c == "value" {
						vals[i] = RedactedValue
					}
				}
			}
		}
		out = append(out, orderedRow{keys: columns, vals: vals})
	}
	if out == nil {
		out = []orderedRow{}
	}
	return columns, out, rows.Err()
}

func collectUserExport(ctx context.Context, handle *sql.DB) (map[string][]string, map[string][]orderedRow, error) {
	tables, err := listTables(ctx, handle)
	if err != nil {
		return nil, nil, err
	}
	existing := make(map[string]bool, len(tables))
	for _, t := range tables {
		existing[t] = true
	}
	columnsByTable := make(map[string][]string, len(UserOwnedTables))
	rowsByTable := make(map[string][]orderedRow, len(UserOwnedTables))
	for _, table := range UserOwnedTables {
		if !existing[table] {
			return nil, nil, &ValidationError{Message: fmt.Sprintf("Database is missing user table '%s'", table)}
		}
		cols, rows, err := fetchUserTableRows(ctx, handle, table)
		if err != nil {
			return nil, nil, err
		}
		columnsByTable[table] = cols
		rowsByTable[table] = rows
	}
	return columnsByTable, rowsByTable, nil
}

// ExportUserDataJSON exports user tables as formatted JSON with secrets redacted.
func ExportUserDataJSON(ctx context.Context, handle *sql.DB) (string, error) {
	if handle == nil {
		return "", fmt.Errorf("export user data: nil db handle")
	}
	_, rowsByTable, err := collectUserExport(ctx, handle)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	buf.WriteString("{\n  \"exported_at\": ")
	stamp, _ := json.Marshal(time.Now().UTC().Format("2006-01-02T15:04:05Z"))
	buf.Write(stamp)
	buf.WriteString(",\n  \"tables\": {")
	for i, table := range UserOwnedTables {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString("\n    ")
		nameJSON, _ := json.Marshal(table)
		buf.Write(nameJSON)
		buf.WriteString(": ")
		rowsJSON, err := json.MarshalIndent(rowsByTable[table], "    ", "  ")
		if err != nil {
			return "", err
		}
		buf.Write(rowsJSON)
	}
	buf.WriteString("\n  }\n}")
	return buf.String(), nil
}

// ExportUserDataZipCSV exports user tables as a ZIP of CSVs with secrets redacted.
func ExportUserDataZipCSV(ctx context.Context, handle *sql.DB) ([]byte, error) {
	if handle == nil {
		return nil, fmt.Errorf("export user data: nil db handle")
	}
	columnsByTable, rowsByTable, err := collectUserExport(ctx, handle)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, table := range UserOwnedTables {
		var csvBuf bytes.Buffer
		w := csv.NewWriter(&csvBuf) // default \n line terminator (UseCRLF=false)
		if err := w.Write(columnsByTable[table]); err != nil {
			return nil, err
		}
		for _, row := range rowsByTable[table] {
			record := make([]string, len(row.vals))
			for i, v := range row.vals {
				if v == nil {
					record[i] = ""
				} else {
					record[i] = fmt.Sprint(v)
				}
			}
			if err := w.Write(record); err != nil {
				return nil, err
			}
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, err
		}
		fw, err := zw.Create(table + ".csv")
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(csvBuf.Bytes()); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
