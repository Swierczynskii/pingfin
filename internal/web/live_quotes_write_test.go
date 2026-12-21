package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/etl"
)

func TestLiveQuoteWritesDoNotTriggerWriteGuard409(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	inst, err := db.CreateInstrument(ctx, mgr.Queries(), db.InstrumentInput{
		ExchangeMIC: "XNYS", Ticker: "AAPL", Name: "Apple Inc.",
		AssetClass: "EQUITY", Currency: "USD", PreferredProvider: "AUTO",
	})
	if err != nil {
		t.Fatalf("CreateInstrument: %v", err)
	}

	quoteLock := etl.NewQuoteLock(mgr.Path())
	ok, err := quoteLock.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("quote lock TryAcquire = %v, %v", ok, err)
	}
	defer quoteLock.Release()
	if etl.IsEtlLockHeld(mgr.Path()) {
		t.Fatal("quote poller must not hold the ETL write-guard flock")
	}

	var quoteWrites atomic.Int64
	writerErr := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			price := int64(2_000_000 + i)
			_, werr := db.WriteLiveQuotes(ctx, mgr, []db.LiveQuoteInput{{
				InstrumentID: inst.ID, PriceMicros: price, Currency: "USD", Source: "YFINANCE",
				QuotedAt: "2026-12-18T15:30:00Z", FetchedAt: "2026-12-18T15:30:05Z",
			}})
			if werr != nil {
				writerErr <- werr
				return
			}
			quoteWrites.Add(1)
		}
	}()

	var reqSeq atomic.Int64
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqSeq.Add(1)
		_, cerr := db.CreateAccount(r.Context(), mgr.Queries(), db.AccountInput{
			Name: fmt.Sprintf("Live-%d", n), Broker: "XTB",
			AccountType: "BROKERAGE", Currency: "PLN",
		})
		if cerr != nil {
			http.Error(w, cerr.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	translator := mustTranslator(t)
	templates, err := NewTemplates(translator, "test")
	if err != nil {
		t.Fatalf("NewTemplates: %v", err)
	}
	guard := EtlWriteGuardMiddleware(mux, WriteGuardOptions{
		DBPath:     mgr.Path(),
		Translator: translator,
		Templates:  templates,
	})

	for i := 0; i < 25; i++ {
		req := httptest.NewRequest(http.MethodPost, "/transactions", nil)
		req.Host = "127.0.0.1:3000"
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("CRUD request %d while quotes are written: status = %d body=%q, want 200", i, rec.Code, rec.Body.String())
		}
	}
	wg.Wait()
	select {
	case werr := <-writerErr:
		t.Fatalf("live quote writer: %v", werr)
	default:
	}
	if got := quoteWrites.Load(); got != 40 {
		t.Fatalf("quote writes = %d, want 40", got)
	}
	rows, err := mgr.Queries().ListLiveQuotes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].PriceMicros != 2_000_039 {
		t.Fatalf("live quote rows = %+v", rows)
	}
	accounts, err := db.ListAccounts(ctx, mgr.Queries(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 25 {
		t.Fatalf("accounts created = %d, want 25", len(accounts))
	}
}
