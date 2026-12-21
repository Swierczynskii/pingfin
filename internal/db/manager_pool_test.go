package db

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"pingfin/internal/db/sqlcdb"
)

// pin-9293: the read-only pool must see committed writes from the RW
// pool, reject its own writes, and have its WAL pragmas enforced.
func TestReadPoolSeesWritesAndRejectsWrites(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "PoolAcc", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"}); err != nil {
		t.Fatalf("CreateAccount via RW pool: %v", err)
	}
	rows, err := ListAccounts(ctx, mgr.ReadQueries(), false)
	if err != nil {
		t.Fatalf("ListAccounts via RO pool: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "PoolAcc" {
		t.Fatalf("RO pool rows = %+v, want [PoolAcc]", rows)
	}
	if _, err := CreateAccount(ctx, mgr.ReadQueries(), AccountInput{Name: "Nope", Broker: "XTB", AccountType: "BROKERAGE", Currency: "PLN"}); err == nil {
		t.Fatal("expected write through RO pool to fail")
	}
	var qo int64
	if err := mgr.ReadDB().QueryRowContext(ctx, "PRAGMA query_only").Scan(&qo); err != nil {
		t.Fatalf("PRAGMA query_only on RO pool: %v", err)
	}
	if qo != 1 {
		t.Errorf("query_only = %d, want 1 on RO pool", qo)
	}
	if mgr.ReadDB() == mgr.DB() {
		t.Error("file-backed RW manager must expose a distinct RO pool")
	}
	if stats := mgr.ReadDB().Stats(); stats.MaxOpenConnections != readPoolMaxOpen {
		t.Errorf("RO pool MaxOpenConns = %d, want %d", stats.MaxOpenConnections, readPoolMaxOpen)
	}
	if stats := mgr.DB().Stats(); stats.MaxOpenConnections != 1 {
		t.Errorf("RW pool MaxOpenConns = %d, want 1", stats.MaxOpenConnections)
	}
}

// :memory: cannot split pools (a second connection is a different
// database), so reads must fall back to the sole RW pool and see data.
func TestMemoryManagerReadFallback(t *testing.T) {
	mgr, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	// Raw table (ApplySchema asserts WAL, which :memory: cannot report):
	// the point is that ReadDB sees the RW pool's in-memory namespace,
	// which a split mode=ro pool never could.
	if _, err := mgr.DB().ExecContext(ctx, "CREATE TABLE mem_probe (name TEXT)"); err != nil {
		t.Fatalf("create probe table: %v", err)
	}
	if _, err := mgr.DB().ExecContext(ctx, "INSERT INTO mem_probe VALUES ('MemAcc')"); err != nil {
		t.Fatalf("insert probe row: %v", err)
	}
	if mgr.ReadDB() != mgr.DB() || mgr.ReadQueries() != mgr.Queries() {
		t.Fatal("memory manager reads must fall back to the RW pool")
	}
	var name string
	if err := mgr.ReadDB().QueryRowContext(ctx, "SELECT name FROM mem_probe").Scan(&name); err != nil || name != "MemAcc" {
		t.Fatalf("memory read = %q err=%v, want MemAcc", name, err)
	}
	// OpenReadOnly also serves reads from its sole pool.
	ro, err := OpenReadOnly(":memory:")
	if err != nil {
		t.Fatalf("OpenReadOnly(:memory:): %v", err)
	}
	defer func() { _ = ro.Close() }()
	if ro.ReadDB() != ro.DB() {
		t.Error("read-only manager reads must fall back to its sole pool")
	}
}

// Swap must replace both pools: retained pre-swap handles fail closed,
// fresh accessors serve the swapped-in file on both pools.
func TestSwapReplacesBothPools(t *testing.T) {
	mgr, path := newTestManager(t)
	ctx := context.Background()
	if _, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "Before", Broker: "XTB", AccountType: "CASH", Currency: "PLN"}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	oldRead := mgr.ReadDB()
	oldWrite := mgr.DB()
	backup, err := mgr.BackupVacuumInto(ctx, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatalf("BackupVacuumInto: %v", err)
	}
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
	var one int
	if err := oldRead.QueryRowContext(ctx, "SELECT 1").Scan(&one); err == nil {
		t.Error("pre-swap RO handle still serves queries after Swap")
	}
	if err := oldWrite.QueryRowContext(ctx, "SELECT 1").Scan(&one); err == nil {
		t.Error("pre-swap RW handle still serves queries after Swap")
	}
	rows, err := ListAccounts(ctx, mgr.ReadQueries(), false)
	if err != nil || len(rows) != 1 || rows[0].Name != "Before" {
		t.Fatalf("post-swap RO rows = %+v err=%v, want [Before]", rows, err)
	}
	// Failed swap reopens the previous file on BOTH pools.
	if err := mgr.Swap(func() error { return errors.New("boom") }); err == nil {
		t.Fatal("expected swap error")
	}
	rows, err = ListAccounts(ctx, mgr.ReadQueries(), false)
	if err != nil || len(rows) != 1 || rows[0].Name != "Before" {
		t.Fatalf("post-failed-swap RO rows = %+v err=%v, want [Before]", rows, err)
	}
}

// Hammer both pools and all accessors while Swap runs; exercised
// under -race by CI. A retained-handle query may legitimately fail
// with "database is closed" across a swap boundary; accessor-fresh
// queries via WithQueries/WithReadQueries must never race or tear.
func TestSwapRaceWithConcurrentReaders(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := CreateAccount(ctx, mgr.Queries(), AccountInput{Name: "RaceAcc", Broker: "XTB", AccountType: "CASH", Currency: "PLN"}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	worker := func(read bool) {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			var err error
			if read {
				err = mgr.WithReadQueries(func(q *sqlcdb.Queries) error {
					_, err := ListAccounts(ctx, q, false)
					return err
				})
			} else {
				err = mgr.WithQueries(func(q *sqlcdb.Queries) error {
					_, err := ListAccounts(ctx, q, false)
					return err
				})
			}
			if err != nil {
				t.Errorf("concurrent read during swap: %v", err)
				return
			}
			_ = mgr.ReadDB()
			_ = mgr.DB()
			_ = mgr.Queries()
			_ = mgr.ReadQueries()
			_ = mgr.CachedUILanguage(ctx)
			if _, err := mgr.DataVersion(ctx); err != nil {
				t.Errorf("DataVersion during swap: %v", err)
				return
			}
		}
	}
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go worker(i%2 == 0)
		go worker(i%2 == 1)
	}
	for i := 0; i < 5; i++ {
		if err := mgr.Swap(func() error { return nil }); err != nil {
			t.Fatalf("Swap %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	rows, err := ListAccounts(ctx, mgr.ReadQueries(), false)
	if err != nil || len(rows) != 1 || rows[0].Name != "RaceAcc" {
		t.Fatalf("post-race RO rows = %+v err=%v, want [RaceAcc]", rows, err)
	}
}
