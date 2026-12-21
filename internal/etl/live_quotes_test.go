package etl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestQuoteLockSingleFlightAndIsolationFromEtlLock(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	if IsLiveQuoteLockHeld(dbPath) {
		t.Fatal("quote lock reported held before any lock file exists")
	}
	first := NewQuoteLock(dbPath)
	ok, err := first.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("first TryAcquire = %v, %v; want true, nil", ok, err)
	}
	defer first.Release()
	if !IsLiveQuoteLockHeld(dbPath) {
		t.Fatal("quote lock not reported held after acquire")
	}
	if IsEtlLockHeld(dbPath) {
		t.Fatal("quote lock must not register as the ETL flock")
	}
	if info, err := os.Stat(LiveQuoteLockPath(dbPath)); err != nil || info.IsDir() {
		t.Fatalf("lock file missing: info=%v err=%v", info, err)
	}

	second := NewQuoteLock(dbPath)
	ok, err = second.TryAcquire()
	if err != nil {
		t.Fatalf("second TryAcquire error: %v", err)
	}
	if ok {
		second.Release()
		t.Fatal("second TryAcquire succeeded while lock held")
	}

	etlLock := NewEtlLock(dbPath)
	if err := etlLock.Acquire(); err != nil {
		t.Fatalf("ETL lock acquire while quote lock held: %v", err)
	}
	if !IsEtlLockHeld(dbPath) {
		t.Fatal("ETL lock not held")
	}
	etlLock.Release()

	first.Release()
	if IsLiveQuoteLockHeld(dbPath) {
		t.Fatal("quote lock still held after release")
	}
	ok, err = second.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("reacquire = %v, %v; want true, nil", ok, err)
	}
	second.Release()
}

func TestQuoteLockReacquireSameHandle(t *testing.T) {
	lock := NewQuoteLock(filepath.Join(t.TempDir(), "pingfin.db"))
	ok, err := lock.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("TryAcquire = %v, %v", ok, err)
	}
	ok, err = lock.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("second TryAcquire on same handle = %v, %v; want true, nil", ok, err)
	}
	lock.Release()
	lock.Release()
}
