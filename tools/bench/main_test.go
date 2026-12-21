package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"pingfin/internal/db"
)

func TestPercentile(t *testing.T) {
	v := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if got := percentile(v, 50); got != 5 {
		t.Errorf("p50 = %v, want 5", got)
	}
	if got := percentile(v, 95); got != 10 {
		t.Errorf("p95 = %v, want 10", got)
	}
	if got := percentile(v, 99); got != 10 {
		t.Errorf("p99 = %v, want 10", got)
	}
	if got := percentile(nil, 95); got != 0 {
		t.Errorf("empty p95 = %v, want 0", got)
	}
}

func TestParseProcStat(t *testing.T) {
	// comm with parens/spaces must not shift field offsets.
	s := "1234 (ping fin) S 1 2 3 4 5 6 7 8 9 10 111 22 0 0 0 0"
	u, st, err := parseProcStat(s)
	if err != nil {
		t.Fatal(err)
	}
	if u != 111 || st != 22 {
		t.Errorf("utime/stime = %d/%d, want 111/22", u, st)
	}
	if _, _, err := parseProcStat("garbage"); err == nil {
		t.Error("expected error for malformed stat")
	}
}

func TestParseSmapsRollup(t *testing.T) {
	m := parseSmapsRollup("Rss:        1024 kB\nPss:         512 kB\nAnonymous:   256 kB\n")
	if m["Rss"] != 1024 || m["Pss"] != 512 || m["Anonymous"] != 256 {
		t.Errorf("unexpected smaps: %v", m)
	}
}

func TestRepoRootAndVersion(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "cmd", "pingfin", "main.go")); err != nil {
		t.Fatal(err)
	}
	if v := serverVersion(root); v == "" {
		t.Error("serverVersion empty")
	}
}

func TestGenerateScaledFixtureSmall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scaled.db")
	p := scaledParams{
		instruments:  3,
		days:         40,
		transactions: 35,
		bondLots:     2,
		end:          time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
	}
	if err := generateScaledFixture(path, p); err != nil {
		t.Fatal(err)
	}
	mgr, err := db.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	var txCount, priceCount, bondCount int
	dbh := mgr.DB()
	for q, dest := range map[string]*int{
		`SELECT COUNT(*) FROM transactions`:   &txCount,
		`SELECT COUNT(*) FROM market_prices`:  &priceCount,
		`SELECT COUNT(*) FROM bond_purchases`: &bondCount,
	} {
		if err := dbh.QueryRow(q).Scan(dest); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if txCount != 35 || priceCount != 3*40 || bondCount != 2 {
		t.Errorf("counts tx=%d prices=%d bonds=%d, want 35/120/2", txCount, priceCount, bondCount)
	}
}

func TestRenderComparisonWithNilCPU(t *testing.T) {
	base := report{Fixture: "golden", PeakRSSMiB: 83.2, BinaryMiB: 267}
	base.Idle.VmRSSMiB = 77.5
	base.ColdStart.MedianMs = 980
	cur := report{Fixture: "golden", PeakRSSMiB: 30, BinaryMiB: 19.4}
	cur.Idle.VmRSSMiB = 20
	cur.ColdStart.MedianMs = 100
	out := renderComparison(base, cur)
	if out == "" {
		t.Fatal("empty comparison")
	}
}
