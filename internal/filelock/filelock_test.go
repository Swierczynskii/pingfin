package filelock

import (
	"path/filepath"
	"testing"
)

func TestFileLockLifecycle(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test.lock")
	if IsHeld(p) {
		t.Fatal("expected unlocked initially")
	}
	l1 := New(p)
	ok, err := l1.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("TryAcquire l1 = %v, %v", ok, err)
	}
	if !IsHeld(p) {
		t.Fatal("expected lock held")
	}
	l2 := New(p)
	ok2, err := l2.TryAcquire()
	if err != nil || ok2 {
		t.Fatalf("expected l2 contention, got %v, %v", ok2, err)
	}
	l1.Release()
	if IsHeld(p) {
		t.Fatal("expected lock released")
	}
}
