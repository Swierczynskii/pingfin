package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/db"
)

func TestRunCreatesSeededDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "seed.db")
	var out bytes.Buffer
	if err := run(context.Background(), []string{path}, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("seeded db missing: %v", err)
	}
	if !strings.Contains(out.String(), path) {
		t.Errorf("stdout = %q, want mention of %s", out.String(), path)
	}
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("open seeded db: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	var cryptoCount int
	if err := mgr.DB().QueryRow(`SELECT COUNT(*) FROM instruments WHERE asset_class = 'CRYPTO'`).Scan(&cryptoCount); err != nil {
		t.Fatalf("count crypto instruments: %v", err)
	}
	if cryptoCount != 2 {
		t.Errorf("crypto instruments = %d, want 2", cryptoCount)
	}
	var benchCount int
	if err := mgr.DB().QueryRow(`SELECT COUNT(*) FROM benchmark_prices`).Scan(&benchCount); err != nil {
		t.Fatalf("count benchmark prices: %v", err)
	}
	if benchCount != 0 {
		t.Errorf("benchmark_prices = %d, want 0", benchCount)
	}
}

func TestRunIfMissingKeepsExisting(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "seed.db")
	if err := os.WriteFile(path, []byte("placeholder"), 0o600); err != nil {
		t.Fatalf("write placeholder: %v", err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"--if-missing", path}, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "placeholder" {
		t.Errorf("existing database was overwritten despite --if-missing")
	}
	if !strings.Contains(out.String(), "already exists") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestRunRejectsExtraArgs(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := run(context.Background(), []string{"a.db", "b.db"}, &out); err == nil {
		t.Fatal("run with two paths = nil, want error")
	}
}
