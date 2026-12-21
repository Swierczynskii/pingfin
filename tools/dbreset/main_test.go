package main

import (
	"os"
	"path/filepath"
	"testing"

	"pingfin/internal/db"
)

func TestRunResetsDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	if err := os.WriteFile(path, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{path}); err != nil {
		t.Fatalf("run: %v", err)
	}
	mgr, err := db.OpenReadOnly(path)
	if err != nil {
		t.Fatalf("open reset db: %v", err)
	}
	defer func() { _ = mgr.Close() }()
}
