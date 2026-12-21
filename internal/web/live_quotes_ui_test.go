package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/etl"
)

func setLiveQuotesSetting(t *testing.T, mgr *db.DBManager, key, value string) {
	t.Helper()
	if _, err := mgr.DB().ExecContext(context.Background(),
		"INSERT INTO app_settings (\"key\", value, is_secret, updated_at) VALUES (?, ?, 0, '2026-12-19T09:00:00Z') ON CONFLICT(\"key\") DO UPDATE SET value = excluded.value",
		key, value); err != nil {
		t.Fatalf("set setting %s=%s: %v", key, value, err)
	}
	mgr.NotifyWrite()
}

func htmxHeaders(extra map[string]string) map[string]string {
	out := map[string]string{
		"Sec-Fetch-Site": "same-origin",
		"Origin":         "http://127.0.0.1:3000",
		"HX-Request":     "true",
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestQuoteFreshnessBadgeLiveEODHistoricalAndPolling(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	env := newAnalyticsSeedServerWithClock(t, func() time.Time { return now })
	const today = "2026-12-19"

	rec := env.get("/?currency=PLN&as_of=" + today)
	assertStatus(t, rec, http.StatusOK, "dashboard disabled")
	body := rec.Body.String()
	if !strings.Contains(body, "EOD 2026-06-14") {
		t.Fatalf("disabled dashboard missing EOD badge")
	}
	if !strings.Contains(body, "Refresh quotes") {
		t.Fatalf("disabled dashboard missing refresh button")
	}
	if strings.Contains(body, "every 60s") {
		t.Fatalf("disabled dashboard must not poll")
	}

	setLiveQuotesSetting(t, env.mgr, db.KeyLiveQuotesEnabled, "1")
	rec = env.get("/?currency=PLN&as_of=" + today)
	assertStatus(t, rec, http.StatusOK, "dashboard enabled")
	body = rec.Body.String()
	if !strings.Contains(body, `hx-trigger='every 60s [document.visibilityState === "visible"]'`) {
		t.Fatalf("enabled dashboard missing visible-tab polling trigger")
	}
	if !strings.Contains(body, `hx-target="#dashboard-content"`) {
		t.Fatalf("enabled dashboard missing polling target")
	}
	if !strings.Contains(body, "EOD 2026-06-14") {
		t.Fatalf("enabled dashboard without live quote missing EOD badge")
	}

	quoteAt := now.Add(-3 * time.Minute)
	if _, err := db.WriteLiveQuotes(context.Background(), env.mgr, []db.LiveQuoteInput{{
		InstrumentID: env.instID, PriceMicros: 150_000_000,
		Currency: "PLN", Source: "YFINANCE",
		QuotedAt: quoteAt.Format(time.RFC3339), FetchedAt: quoteAt.Format(time.RFC3339),
	}}); err != nil {
		t.Fatalf("WriteLiveQuotes: %v", err)
	}

	rec = env.get("/?currency=PLN&as_of=" + today)
	assertStatus(t, rec, http.StatusOK, "dashboard live")
	body = rec.Body.String()
	for _, want := range []string{
		"quote-freshness-pill--live",
		"<strong>Live</strong>",
		"updated 3 min ago",
		`datetime="2026-12-19T09:57:00Z"`,
		"Quoted at 2026-12-19 09:57 UTC",
		"1 500.00 PLN",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("live dashboard missing %q", want)
		}
	}

	rec = env.get("/investments?currency=PLN&as_of=" + today)
	assertStatus(t, rec, http.StatusOK, "investments live")
	body = rec.Body.String()
	for _, want := range []string{
		"quote-freshness-pill--live",
		"<strong>Live</strong>",
		"updated 3 min ago",
		`hx-trigger='every 60s [document.visibilityState === "visible"]'`,
		`hx-target="#investments-workspace"`,
		"Refresh quotes",
		"1 500.00 PLN",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("live investments missing %q", want)
		}
	}

	rec = env.get("/?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "dashboard historical")
	body = rec.Body.String()
	if !strings.Contains(body, "EOD 2026-06-14") || strings.Contains(body, "quote-freshness-pill--live") {
		t.Fatalf("historical dashboard must show EOD, not live")
	}
	if strings.Contains(body, "every 60s") {
		t.Fatalf("historical dashboard must not poll")
	}
	rec = env.get("/investments?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "investments historical")
	body = rec.Body.String()
	if !strings.Contains(body, "EOD 2026-06-14") || strings.Contains(body, "quote-freshness-pill--live") {
		t.Fatalf("historical investments must show EOD, not live")
	}
	if strings.Contains(body, "every 60s") {
		t.Fatalf("historical investments must not poll")
	}

	setLiveQuotesSetting(t, env.mgr, db.KeyUILanguage, "pl")
	rec = env.get("/?currency=PLN&as_of=" + today)
	assertStatus(t, rec, http.StatusOK, "dashboard live pl")
	body = rec.Body.String()
	for _, want := range []string{
		"<strong>Na żywo</strong>",
		"zaktualizowano 3 min temu",
		"Odśwież notowania",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("PL live dashboard missing %q", want)
		}
	}
	rec = env.get("/investments?currency=PLN&as_of=" + today)
	assertStatus(t, rec, http.StatusOK, "investments live pl")
	body = rec.Body.String()
	for _, want := range []string{"<strong>Na żywo</strong>", "zaktualizowano 3 min temu", "Odśwież notowania"} {
		if !strings.Contains(body, want) {
			t.Fatalf("PL live investments missing %q", want)
		}
	}
	rec = env.get("/?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "dashboard historical pl")
	body = rec.Body.String()
	if !strings.Contains(body, "Zamknięcie 2026-06-14") {
		t.Fatalf("PL historical dashboard missing translated EOD badge")
	}
	if strings.Contains(body, "quote-freshness-pill--live") || strings.Contains(body, "every 60s") {
		t.Fatalf("PL historical dashboard must show EOD without polling")
	}
	rec = env.get("/investments?currency=PLN&as_of=2026-06-15")
	assertStatus(t, rec, http.StatusOK, "investments historical pl")
	body = rec.Body.String()
	if !strings.Contains(body, "Zamknięcie 2026-06-14") {
		t.Fatalf("PL historical investments missing translated EOD badge")
	}
	if strings.Contains(body, "quote-freshness-pill--live") || strings.Contains(body, "every 60s") {
		t.Fatalf("PL historical investments must show EOD without polling")
	}
}

func TestQuoteFreshnessEODIgnoresClosedPositionLiveQuote(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	env := newAnalyticsSeedServerWithClock(t, func() time.Time { return now })
	const today = "2026-12-19"
	setLiveQuotesSetting(t, env.mgr, db.KeyLiveQuotesEnabled, "1")
	ctx := context.Background()
	q := env.mgr.Queries()
	inst, err := db.CreateInstrument(ctx, q, db.InstrumentInput{
		ExchangeMIC: "XNYS", Ticker: "SOLD", Name: "Sold Co",
		AssetClass: "EQUITY", Currency: "PLN", PreferredProvider: "AUTO",
	})
	if err != nil {
		t.Fatalf("CreateInstrument: %v", err)
	}
	if _, err := db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: env.acctID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-01-10",
		Quantity: dashDec(t, "10"), GrossAmount: dashDec(t, "1000.00"), NetAmount: dashDecPtr(t, "1000.00"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("CreateTransaction buy: %v", err)
	}
	if _, err := db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: env.acctID, InstrumentID: &inst.ID, TxType: "SELL", TradeDate: "2026-02-10",
		Quantity: dashDec(t, "10"), GrossAmount: dashDec(t, "1200.00"), NetAmount: dashDecPtr(t, "1200.00"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("CreateTransaction sell: %v", err)
	}
	quoteAt := now.Add(-5 * time.Minute)
	if _, err := db.WriteLiveQuotes(ctx, env.mgr, []db.LiveQuoteInput{{
		InstrumentID: inst.ID, PriceMicros: 999_000_000,
		Currency: "PLN", Source: "YFINANCE",
		QuotedAt: quoteAt.Format(time.RFC3339), FetchedAt: quoteAt.Format(time.RFC3339),
	}}); err != nil {
		t.Fatalf("WriteLiveQuotes: %v", err)
	}
	for _, target := range []string{"/?currency=PLN&as_of=" + today, "/investments?currency=PLN&as_of=" + today} {
		rec := env.get(target)
		assertStatus(t, rec, http.StatusOK, target)
		body := rec.Body.String()
		if !strings.Contains(body, "EOD 2026-06-14") {
			t.Fatalf("%s missing open-position EOD date", target)
		}
		if strings.Contains(body, "EOD 2026-12-19") || strings.Contains(body, "quote-freshness-pill--live") {
			t.Fatalf("%s EOD badge leaked closed-position live quote", target)
		}
	}
}

func TestEtlQuotesRefreshEndpointHTMXAndExemption(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	env := newAnalyticsSeedServerWithClock(t, func() time.Time { return now })
	const today = "2026-12-19"

	calls := 0
	env.server.liveQuoteRefresher = func(ctx context.Context, mgr *db.DBManager) (etl.LiveQuotesSyncSummary, error) {
		calls++
		quoteAt := now.Add(-2 * time.Minute)
		n, err := db.WriteLiveQuotes(ctx, mgr, []db.LiveQuoteInput{{
			InstrumentID: env.instID, PriceMicros: 150_000_000,
			Currency: "PLN", Source: "YFINANCE",
			QuotedAt: quoteAt.Format(time.RFC3339), FetchedAt: quoteAt.Format(time.RFC3339),
		}})
		return etl.LiveQuotesSyncSummary{RowsWritten: n, InstrumentsFetched: 1}, err
	}

	lock := etl.NewEtlLock(env.path)
	if err := lock.Acquire(); err != nil {
		t.Fatalf("acquire ETL lock: %v", err)
	}
	defer lock.Release()

	headers := htmxHeaders(map[string]string{
		"HX-Current-URL": "http://127.0.0.1:3000/?currency=PLN&as_of=" + today,
	})
	rec := doRequest(env.handler, http.MethodPost, "/etl/quotes/refresh", headers, nil)
	assertStatus(t, rec, http.StatusOK, "refresh dashboard")
	if calls != 1 {
		t.Fatalf("refresher calls = %d, want 1", calls)
	}
	body := rec.Body.String()
	if strings.Contains(body, "<!DOCTYPE html>") {
		t.Fatalf("refresh must return partial for HTMX")
	}
	for _, want := range []string{
		"quote-freshness-pill--live",
		"<strong>Live</strong>",
		"updated 2 min ago",
		"1 500.00 PLN",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("refresh dashboard missing %q", want)
		}
	}

	headers = htmxHeaders(map[string]string{
		"HX-Current-URL": "http://127.0.0.1:3000/investments?currency=PLN&as_of=" + today,
	})
	rec = doRequest(env.handler, http.MethodPost, "/etl/quotes/refresh", headers, nil)
	assertStatus(t, rec, http.StatusOK, "refresh investments")
	if calls != 2 {
		t.Fatalf("refresher calls = %d, want 2", calls)
	}
	body = rec.Body.String()
	if strings.Contains(body, "<!DOCTYPE html>") {
		t.Fatalf("refresh investments must return partial")
	}
	if !strings.Contains(body, "quote-freshness-pill--live") || !strings.Contains(body, "1 500.00 PLN") {
		t.Fatalf("refresh investments missing live badge or valuation")
	}

	rec = doRequest(env.handler, http.MethodPost, "/etl/quotes/refresh", map[string]string{
		"Sec-Fetch-Site": "same-origin",
		"Origin":         "http://127.0.0.1:3000",
	}, nil)
	assertStatus(t, rec, http.StatusOK, "refresh non-htmx")
	if calls != 3 {
		t.Fatalf("refresher calls = %d, want 3", calls)
	}
	if !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("non-HTMX refresh body = %s", rec.Body.String())
	}
}
