package testdb

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"pingfin/internal/db"
)

func openSeeded(t *testing.T, path string) *db.DBManager {
	t.Helper()
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("open seeded db: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func count(t *testing.T, mgr *db.DBManager, table string) int {
	t.Helper()
	var n int
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func TestCreateSeedsAllDomains(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, err := CreateIn(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("CreateIn: %v", err)
	}

	mgr := openSeeded(t, path)
	want := map[string]int{
		"accounts":          8,
		"instruments":       10,
		"transactions":      27,
		"cash_balances":     4,
		"manual_prices":     4,
		"bond_purchases":    3,
		"bond_redemptions":  2,
		"bond_period_rates": 3,
		"cpi_monthly":       18,
		"app_settings":      5,
		"fx_rates":          24,
		"market_prices":     54,
		"etl_runs":          3,
	}
	for table, n := range want {
		if got := count(t, mgr, table); got != n {
			t.Errorf("%s rows = %d, want %d", table, got, n)
		}
	}

	// Foreign keys must be satisfied and the file must be self-contained
	// (WAL checkpointed) so tests can copy it around.
	var violations int
	rows, err := mgr.DB().Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	for rows.Next() {
		violations++
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close fk rows: %v", err)
	}
	if violations != 0 {
		t.Errorf("foreign_key_check reported %d violations", violations)
	}
	var integrity string
	if err := mgr.DB().QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if integrity != "ok" {
		t.Errorf("integrity_check = %q", integrity)
	}
	if _, err := os.Stat(path + "-wal"); err == nil {
		info, serr := os.Stat(path + "-wal")
		if serr == nil && info.Size() > 0 {
			t.Errorf("expected checkpointed WAL, still %d bytes", info.Size())
		}
	}

	var invertedOHLC int
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM market_prices WHERE high_micros < low_micros OR high_micros < close_micros OR low_micros > close_micros").Scan(&invertedOHLC); err != nil {
		t.Fatalf("check OHLC invariants: %v", err)
	}
	if invertedOHLC != 0 {
		t.Errorf("found %d market_prices rows with inverted OHLC", invertedOHLC)
	}
	var provider string
	if err := mgr.DB().QueryRow("SELECT value FROM app_settings WHERE key = 'market_data_provider'").Scan(&provider); err != nil {
		t.Fatalf("read market_data_provider: %v", err)
	}
	if !slices.Contains(db.ValidProviderModes, provider) {
		t.Errorf("seeded market_data_provider = %q, want one of %v", provider, db.ValidProviderModes)
	}
}

func TestCreateIsDeterministic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	a, err := createIn(ctx, dir, "a.db")
	if err != nil {
		t.Fatalf("create a: %v", err)
	}
	b, err := createIn(ctx, dir, "b.db")
	if err != nil {
		t.Fatalf("create b: %v", err)
	}

	mgrA, mgrB := openSeeded(t, a), openSeeded(t, b)
	tables := []string{"accounts", "instruments", "transactions", "market_prices", "fx_rates", "bond_purchases", "cpi_monthly", "etl_runs"}
	for _, table := range tables {
		sumA := tableDigest(t, mgrA, table)
		sumB := tableDigest(t, mgrB, table)
		if sumA != sumB {
			t.Errorf("%s digest differs between identical seeds", table)
		}
	}
}

func TestCreateReplacesExistingData(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, err := CreateIn(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("CreateIn: %v", err)
	}
	mgr := openSeeded(t, path)
	if _, err := mgr.DB().Exec("INSERT INTO accounts (name, broker, account_type) VALUES ('scratch', 'x', 'OTHER')"); err != nil {
		t.Fatalf("insert scratch: %v", err)
	}
	if got := count(t, mgr, "accounts"); got != 9 {
		t.Fatalf("accounts before reseed = %d, want 9", got)
	}
	// Close before reseeding the same path (Create removes the files).
	if err := mgr.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := Create(ctx, path); err != nil {
		t.Fatalf("Create reseed: %v", err)
	}
	mgr = openSeeded(t, path)
	if got := count(t, mgr, "accounts"); got != 8 {
		t.Errorf("accounts after reseed = %d, want 8", got)
	}
}

func TestCreateRejectsEmptyPath(t *testing.T) {
	t.Parallel()
	if err := Create(context.Background(), ""); err == nil {
		t.Fatal("Create(\"\") = nil, want error")
	}
}

// tableDigest hashes every row of table in rowid order.
func tableDigest(t *testing.T, mgr *db.DBManager, table string) string {
	t.Helper()
	rows, err := mgr.DB().Query("SELECT * FROM " + table + " ORDER BY rowid")
	if err != nil {
		t.Fatalf("select %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns %s: %v", table, err)
	}
	h := sha256.New()
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		_, _ = fmt.Fprintf(h, "%v\n", vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s: %v", table, err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestCreateInUsesCallerDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path, err := CreateIn(context.Background(), dir)
	if err != nil {
		t.Fatalf("CreateIn: %v", err)
	}
	if filepath.Dir(path) != dir {
		t.Errorf("CreateIn path = %q, want parent %q", path, dir)
	}
}
