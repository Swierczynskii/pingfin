package e2e

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/etl"
	"pingfin/internal/testdb"
)

func TestLiveQuoteWritesDoNotTriggerWriteGuard409(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	quoteLock := etl.NewQuoteLock(e.dbPath)
	ok, err := quoteLock.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("acquire quote lock = %v, %v; want true, nil", ok, err)
	}
	defer quoteLock.Release()
	if !etl.IsLiveQuoteLockHeld(e.dbPath) {
		t.Fatal("quote lock not reported held")
	}
	if etl.IsEtlLockHeld(e.dbPath) {
		t.Fatal("quote lock must not hold the ETL write-guard flock")
	}

	var instrumentID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM instruments WHERE ticker = 'AAPL' AND exchange_mic = 'XNYS'").Scan(&instrumentID); err != nil {
		t.Fatalf("lookup seeded instrument: %v", err)
	}
	prevClose := int64(152_000_000)
	errCh := make(chan error, 1)
	go func() {
		for i := 0; i < 30; i++ {
			_, werr := db.WriteLiveQuotes(context.Background(), e.mgr, []db.LiveQuoteInput{{
				InstrumentID:    instrumentID,
				PriceMicros:     int64(153_000_000 + i),
				PrevCloseMicros: &prevClose,
				Currency:        "USD",
				Source:          "YFINANCE",
				QuotedAt:        "2024-06-30T15:30:00Z",
				FetchedAt:       "2024-06-30T15:30:05Z",
			}})
			if werr != nil {
				errCh <- werr
				return
			}
		}
		errCh <- nil
	}()

	for i := 0; i < 15; i++ {
		name := fmt.Sprintf("Quote Concurrent %d", i)
		resp := e.postForm("/accounts", url.Values{
			"name": {name}, "broker": {"XTB"}, "account_type": {"OTHER"}, "currency": {"PLN"},
		})
		if resp.status != 200 {
			t.Fatalf("POST /accounts %d status = %d, want 200\nbody: %.800s", i, resp.status, resp.body)
		}
		e.assertContains(resp, "Account saved")
	}
	if werr := <-errCh; werr != nil {
		t.Fatalf("live quote writer: %v", werr)
	}

	e.assertContains(e.mustGet("/accounts?search=Quote%20Concurrent%2014"), "Quote Concurrent 14")
	if got := e.scalar("SELECT COUNT(*) FROM live_quotes WHERE instrument_id = ?", instrumentID); got != 1 {
		t.Fatalf("live_quotes rows = %d, want 1", got)
	}
	if got := e.scalar("SELECT price_micros FROM live_quotes WHERE instrument_id = ?", instrumentID); got != 153_000_029 {
		t.Errorf("live quote price = %d, want %d", got, 153_000_029)
	}
	if got := e.scalar("SELECT prev_close_micros FROM live_quotes WHERE instrument_id = ?", instrumentID); got != 152_000_000 {
		t.Errorf("live quote prev_close = %d, want %d", got, 152_000_000)
	}
	if got := e.scalar("SELECT COUNT(*) FROM accounts WHERE name LIKE 'Quote Concurrent %'"); got != 15 {
		t.Errorf("concurrent accounts = %d, want 15", got)
	}
}

func TestLiveQuotesAutoMigrateExistingSeededDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	if _, err := testdb.CreateIn(ctx, filepath.Dir(path)); err != nil {
		t.Fatalf("seed database: %v", err)
	}
	legacyPath := filepath.Join(filepath.Dir(path), "pingfin-seed.db")

	legacy, err := db.Open(legacyPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	for _, stmt := range []string{"DROP TABLE live_quotes", "PRAGMA user_version = 2"} {
		if _, err := legacy.DB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	e := newEnvForPath(t, legacyPath)
	if got := e.scalar("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'live_quotes'"); got != 1 {
		t.Fatalf("live_quotes table count after startup = %d, want 1", got)
	}
	if got := e.scalar("PRAGMA user_version"); got != int64(db.SchemaUserVersion) {
		t.Errorf("user_version after startup = %d, want %d", got, db.SchemaUserVersion)
	}
	e.assertContains(e.mustGet("/accounts"), "XTB Domowe")
	e.assertContains(e.mustPostForm("/accounts", url.Values{
		"name": {"Legacy Migrated"}, "broker": {"XTB"}, "account_type": {"OTHER"}, "currency": {"PLN"},
	}), "Account saved")

	var instrumentID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM instruments WHERE ticker = 'PKN' AND exchange_mic = 'XWAR'").Scan(&instrumentID); err != nil {
		t.Fatalf("lookup seeded instrument: %v", err)
	}
	if _, err := db.WriteLiveQuotes(ctx, e.mgr, []db.LiveQuoteInput{{
		InstrumentID: instrumentID,
		PriceMicros:  58_200_000,
		Currency:     "PLN",
		Source:       "YFINANCE",
		QuotedAt:     "2024-06-30T14:00:00Z",
		FetchedAt:    "2024-06-30T14:00:05Z",
	}}); err != nil {
		t.Fatalf("write live quote on migrated database: %v", err)
	}
	if rows, err := e.mgr.Queries().ListLiveQuotes(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("ListLiveQuotes after migration = %d, %v; want 1, nil", len(rows), err)
	}
}
