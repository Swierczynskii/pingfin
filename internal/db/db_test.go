package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

func newTestManager(t *testing.T) (*DBManager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, report, err := OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	if report.JournalMode != "wal" {
		t.Fatalf("journal mode = %q, want wal", report.JournalMode)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr, path
}

func pragmaInt(t *testing.T, handle *sql.DB, name string) int64 {
	t.Helper()
	var v int64
	if err := handle.QueryRow("PRAGMA " + name).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return v
}

func TestPragmasEnforced(t *testing.T) {
	mgr, _ := newTestManager(t)
	handle := mgr.DB()
	if got := pragmaInt(t, handle, "foreign_keys"); got != 1 {
		t.Errorf("foreign_keys = %d, want 1", got)
	}
	if got := pragmaInt(t, handle, "busy_timeout"); got != DefaultBusyTimeoutMS {
		t.Errorf("busy_timeout = %d, want %d", got, DefaultBusyTimeoutMS)
	}
	// synchronous NORMAL == 1.
	if got := pragmaInt(t, handle, "synchronous"); got != 1 {
		t.Errorf("synchronous = %d, want 1 (NORMAL)", got)
	}
	var mode string
	if err := handle.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
}

func TestNegativeBusyTimeoutRejected(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "x.db"), WithBusyTimeoutMS(-1)); err == nil {
		t.Fatal("expected error for negative busy_timeout")
	}
}

func TestSwapReopensAndKeepsServing(t *testing.T) {
	mgr, path := newTestManager(t)
	ctx := context.Background()
	acc, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "SwapAcc", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	backupDir := filepath.Join(t.TempDir(), "backups")
	backup, err := mgr.BackupVacuumInto(ctx, backupDir)
	if err != nil {
		t.Fatalf("BackupVacuumInto: %v", err)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}
	// Swap: replace db file with the backup bytes.
	err = mgr.Swap(func() error {
		data, err := os.ReadFile(backup)
		if err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	})
	if err != nil {
		t.Fatalf("Swap: %v", err)
	}
	got, err := GetAccount(ctx, mgr.Queries(), acc.ID)
	if err != nil {
		t.Fatalf("GetAccount after swap: %v", err)
	}
	if got == nil || got.Name != "SwapAcc" {
		t.Fatalf("after swap got %+v, want SwapAcc", got)
	}
	// WAL is re-established on the swapped-in file.
	var mode string
	if err := mgr.DB().QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode after swap = %q, want wal", mode)
	}
}

func TestSwapErrorReopensOldPool(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "KeepMe", Broker: "B", AccountType: "CASH", Currency: "PLN"}); err != nil {
		t.Fatal(err)
	}
	err := mgr.Swap(func() error { return os.ErrPermission })
	if err == nil {
		t.Fatal("expected swap error")
	}
	accounts, err := ListAccounts(ctx, mgr.Queries(), false)
	if err != nil {
		t.Fatalf("ListAccounts after failed swap: %v", err)
	}
	if len(accounts) != 1 || accounts[0].Name != "KeepMe" {
		t.Fatalf("accounts after failed swap = %+v", accounts)
	}
}

func TestReadOnlyRejectsWrites(t *testing.T) {
	_, path := newTestManager(t)
	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer func() { _ = ro.Close() }()
	if _, err := CreateAccount(context.Background(), ro.Queries(), AccountInput{Name: "RO", Broker: "B", AccountType: "CASH", Currency: "PLN"}); err == nil {
		t.Fatal("expected write on read-only db to fail")
	}
}

// decimalDec is a test helper for exact decimal literals.
func decimalDec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

var _ = sqlcdb.New
