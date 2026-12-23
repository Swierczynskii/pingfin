package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewMigrationForeignKeyCheckScopedToMigratedTable(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	handle := mgr.DB()
	if _, err := handle.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, `
		CREATE TABLE orphan_probe (
			id INTEGER PRIMARY KEY,
			account_id INTEGER NOT NULL REFERENCES accounts(id)
		) STRICT;
		INSERT INTO orphan_probe (id, account_id) VALUES (1, 999999);
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, "DROP TABLE etl_runs"); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range splitSQLStatements(preCPIEtlRunsDDL) {
		if _, err := handle.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("create legacy etl_runs: %v", err)
		}
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA user_version = 5"); err != nil {
		t.Fatal(err)
	}
	report, err := ApplySchemaWithOptions(ctx, handle, EmbeddedSchema(), ApplySchemaOptions{Backup: false})
	if err != nil {
		t.Fatalf("migration blocked by unrelated orphan: %v", err)
	}
	if !report.Applied {
		t.Fatal("expected migration to apply")
	}
	var fk int
	if err := handle.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys after migration = %d err=%v", fk, err)
	}
}

func TestReviewMigrationBackupDefaultsBesideDB(t *testing.T) {
	dbDir := t.TempDir()
	otherDir := t.TempDir()
	path := filepath.Join(dbDir, "review.db")
	mgr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	handle := mgr.DB()
	for _, stmt := range splitSQLStatements(preCPIEtlRunsDDL) {
		if _, err := handle.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("create legacy etl_runs: %v", err)
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(otherDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	report, err := ApplySchemaWithOptions(ctx, handle, EmbeddedSchema(), ApplySchemaOptions{Backup: true})
	if err != nil {
		t.Fatalf("ApplySchemaWithOptions: %v", err)
	}
	wantPrefix := filepath.Join(dbDir, "backups") + string(filepath.Separator)
	if !strings.HasPrefix(report.BackupPath, wantPrefix) {
		t.Errorf("backup path = %q, want under %q", report.BackupPath, wantPrefix)
	}
	if _, err := os.Stat(report.BackupPath); err != nil {
		t.Errorf("backup missing: %v", err)
	}
}

func TestReviewCustomProfilesJSONValidation(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	bad := []string{
		`[{"id":"x"}]`,
		`[null]`,
		`["x"]`,
		`[{"id":"x","name":"n","source_slug":"S","broker_name":"b","format":"csv","detect":{},"columns":{},"date_layouts":[]}]`,
		`[{"id":"dup","name":"n","source_slug":"S","broker_name":"b","format":"csv","default_tx_type":"DEPOSIT","detect":{"required_headers":["Date"]},"columns":{"trade_date":["Date"]},"date_layouts":["2006-01-02"]},{"id":"dup","name":"n2","source_slug":"S","broker_name":"b","format":"csv","default_tx_type":"DEPOSIT","detect":{"required_headers":["Date"]},"columns":{"trade_date":["Date"]},"date_layouts":["2006-01-02"]}]`,
		`[{"id":"Bad-ID","name":"n","source_slug":"S","broker_name":"b","format":"csv","default_tx_type":"DEPOSIT","detect":{"required_headers":["Date"]},"columns":{"trade_date":["Date"]},"date_layouts":["2006-01-02"]}]`,
	}
	for _, payload := range bad {
		if err := SaveCustomImportProfilesJSON(ctx, mgr, []byte(payload)); err == nil {
			t.Errorf("invalid payload accepted: %s", payload)
		}
	}
}

func TestReviewWriteDSNUsesImmediateTransactions(t *testing.T) {
	dsn, err := BuildDSN("/tmp/review-write.db", false, DefaultBusyTimeoutMS)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dsn, "_txlock=immediate") {
		t.Errorf("write DSN missing immediate tx lock: %s", dsn)
	}
	readDSN, err := BuildDSN("/tmp/review-read.db", true, DefaultBusyTimeoutMS)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readDSN, "_txlock=immediate") {
		t.Errorf("read-only DSN should not set immediate tx lock: %s", readDSN)
	}
}
