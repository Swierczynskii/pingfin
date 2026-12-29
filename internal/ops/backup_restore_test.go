package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/filelock"
)

func seedOpsDB(t *testing.T, path, account string) *db.DBManager {
	t.Helper()
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, `INSERT INTO accounts (name, broker, account_type) VALUES (?, 'DM', 'BROKERAGE')`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.DB().ExecContext(ctx, `INSERT INTO app_settings ("key","value",is_secret,updated_at) VALUES ('provider_api_key','shh-secret',1,'2026-01-01T00:00:00Z'), ('webhook_secret','wh-secret',0,'2026-01-01T00:00:00Z'), ('base_currency','PLN',0,'2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	return mgr
}

func TestOpsBackupExportRestoreRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	livePath := filepath.Join(dir, "live.db")
	live := seedOpsDB(t, livePath, "Original")
	defer func() { _ = live.Close() }()

	dest := filepath.Join(dir, "snap.db")
	if _, err := CreateOnlineBackup(ctx, live, dest); err != nil {
		t.Fatalf("backup: %v", err)
	}
	data, _ := os.ReadFile(dest)
	if !strings.HasPrefix(string(data), SQLiteHeaderMagic) {
		t.Fatalf("backup magic missing")
	}

	jsonStr, err := ExportUserDataJSON(ctx, live.DB())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"shh-secret", "wh-secret"} {
		if strings.Contains(jsonStr, s) {
			t.Errorf("json leaked %q", s)
		}
	}
	if !strings.Contains(jsonStr, RedactedValue) || !strings.Contains(jsonStr, `"base_currency"`) {
		t.Errorf("json missing redacted/base: %s", jsonStr)
	}
	zipBytes, err := ExportUserDataZipCSV(ctx, live.DB())
	if err != nil || len(zipBytes) == 0 || strings.Contains(string(zipBytes), "shh-secret") {
		t.Fatalf("zip export err=%v len=%d", err, len(zipBytes))
	}

	srcMgr := seedOpsDB(t, filepath.Join(dir, "src.db"), "Restored")
	srcBackup := filepath.Join(dir, "src-backup.db")
	if _, err := CreateOnlineBackup(ctx, srcMgr, srcBackup); err != nil {
		t.Fatal(err)
	}
	_ = srcMgr.Close()
	srcBytes, _ := os.ReadFile(srcBackup)
	result, err := RestoreDatabase(ctx, live, srcBytes, filepath.Join(dir, "snaps"))
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if result.JournalMode != "wal" || result.SnapshotPath == "" {
		t.Fatalf("result = %+v", result)
	}
	var name string
	if err := live.DB().QueryRowContext(ctx, "SELECT name FROM accounts").Scan(&name); err != nil || name != "Restored" {
		t.Fatalf("after restore account=%q err=%v", name, err)
	}
	if _, err := os.Stat(result.SnapshotPath); err != nil {
		t.Fatalf("snapshot missing: %v", err)
	}
}

func TestOpsRestoreValidationAndLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mgr := seedOpsDB(t, filepath.Join(t.TempDir(), "live.db"), "Kept")
	defer func() { _ = mgr.Close() }()

	if _, err := RestoreDatabase(ctx, mgr, []byte("nope"), ""); err == nil || !errors.As(err, new(*ValidationError)) {
		t.Fatalf("bad magic err = %v", err)
	}

	lock := filelock.New(mgr.Path() + ".etl.lock")
	acquired, err := lock.TryAcquire()
	if err != nil || !acquired {
		t.Fatalf("lock acquire acquired=%v err=%v", acquired, err)
	}
	defer lock.Release()
	good := filepath.Join(t.TempDir(), "good.db")
	gMgr := seedOpsDB(t, good, "Other")
	_ = gMgr.Close()
	bytesGood, _ := os.ReadFile(good)
	if _, err := RestoreDatabase(ctx, mgr, bytesGood, ""); !filelock.IsAlreadyRunning(err) {
		t.Fatalf("locked restore err = %v", err)
	}
}
