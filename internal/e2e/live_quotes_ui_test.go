package e2e

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/etl"
)

func (e *env) setAppSetting(key, value string) {
	e.t.Helper()
	if _, err := e.mgr.DB().Exec(
		"INSERT INTO app_settings (\"key\", value, is_secret, updated_at) VALUES (?, ?, 0, '2026-12-19T09:00:00Z') ON CONFLICT(\"key\") DO UPDATE SET value = excluded.value",
		key, value); err != nil {
		e.t.Fatalf("set setting %s=%s: %v", key, value, err)
	}
	e.mgr.NotifyWrite()
}

func (e *env) writeLiveQuote(instrumentID, priceMicros int64, quotedAt time.Time) {
	e.t.Helper()
	if _, err := db.WriteLiveQuotes(context.Background(), e.mgr, []db.LiveQuoteInput{{
		InstrumentID: instrumentID,
		PriceMicros:  priceMicros,
		Currency:     "PLN",
		Source:       "YFINANCE",
		QuotedAt:     quotedAt.UTC().Format(time.RFC3339),
		FetchedAt:    quotedAt.UTC().Format(time.RFC3339),
	}}); err != nil {
		e.t.Fatalf("WriteLiveQuotes: %v", err)
	}
}

func TestLiveQuoteFreshnessBadgeRefreshAndPolling(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	e := newEnvWithClock(t, func() time.Time { return now })
	today := now.Format("2006-01-02")

	page := e.mustGet("/?as_of=" + asOf)
	e.assertContains(page, "EOD 2024-06-30")
	e.assertContains(page, "Refresh quotes")
	e.assertNotContains(page, "every 60s")

	e.setAppSetting("live_quotes_enabled", "1")

	histDash := e.mustGet("/?as_of=" + asOf)
	e.assertContains(histDash, "EOD 2024-06-30")
	e.assertNotContains(histDash, "quote-freshness-pill--live")
	e.assertNotContains(histDash, "every 60s")

	histInv := e.mustGet("/investments?as_of=" + asOf)
	e.assertContains(histInv, "EOD 2024-06-30")
	e.assertNotContains(histInv, "quote-freshness-pill--live")
	e.assertNotContains(histInv, "every 60s")

	dashToday := e.mustGet("/?currency=PLN&as_of=" + today)
	e.assertContains(dashToday, `hx-trigger='every 60s [document.visibilityState === "visible"]'`)
	e.assertContains(dashToday, `hx-target="#dashboard-content"`)
	e.assertContains(dashToday, `class="dashboard-toolbar" hx-get="/?currency=PLN&amp;as_of=`+today+`"`)
	e.assertContains(dashToday, "EOD 2024-06-30")

	dashUSD := e.mustGet("/?currency=USD&as_of=" + today)
	e.assertContains(dashUSD, `class="dashboard-toolbar" hx-get="/?currency=USD&amp;as_of=`+today+`"`)
	dashUSDSwap := e.do(http.MethodGet, "/?currency=USD&as_of="+today, map[string]string{"HX-Request": "true"}, nil)
	e.mustStatus(dashUSDSwap, http.StatusOK)
	e.assertContains(dashUSDSwap, `class="dashboard-toolbar" hx-get="/?currency=USD&amp;as_of=`+today+`"`)

	invToday := e.mustGet("/investments?currency=PLN&as_of=" + today)
	e.assertContains(invToday, `hx-trigger='every 60s [document.visibilityState === "visible"]'`)
	e.assertContains(invToday, `hx-target="#investments-workspace"`)
	e.assertContains(invToday, `class="investments-toolbar" hx-get="/investments?currency=PLN&amp;as_of=`+today+`"`)
	e.assertContains(invToday, "EOD 2024-06-30")
	e.assertContains(invToday, "Refresh quotes")

	invFilterQS := "currency=USD&tax_wrapper=IKZE&group_by=account&as_of=" + today
	invFiltered := e.mustGet("/investments?" + invFilterQS)
	e.assertContains(invFiltered, `class="investments-toolbar" hx-get="/investments?currency=USD&amp;tax_wrapper=IKZE&amp;group_by=account&amp;as_of=`+today+`"`)
	invFilterSwap := e.do(http.MethodGet, "/investments?"+invFilterQS, map[string]string{"HX-Request": "true"}, nil)
	e.mustStatus(invFilterSwap, http.StatusOK)
	e.assertContains(invFilterSwap, `class="investments-toolbar" hx-get="/investments?currency=USD&amp;tax_wrapper=IKZE&amp;group_by=account&amp;as_of=`+today+`"`)

	e.writeLiveQuote(1, 777_000_000, now.Add(-3*time.Minute))

	histAfter := e.mustGet("/?as_of=" + asOf)
	e.assertContains(histAfter, "EOD 2024-06-30")
	e.assertNotContains(histAfter, "quote-freshness-pill--live")
	e.assertNotContains(histAfter, "every 60s")

	histInvAfter := e.mustGet("/investments?as_of=" + asOf)
	e.assertContains(histInvAfter, "EOD 2024-06-30")
	e.assertNotContains(histInvAfter, "quote-freshness-pill--live")
	e.assertNotContains(histInvAfter, "every 60s")

	dash := e.mustGet("/?as_of=" + today)
	e.assertContains(dash, "quote-freshness-pill--live")
	e.assertContains(dash, "<strong>Live</strong>")
	e.assertContains(dash, "updated 3 min ago")

	invLive := e.mustGet("/investments?as_of=" + today)
	e.assertContains(invLive, "quote-freshness-pill--live")
	e.assertContains(invLive, "<strong>Live</strong>")
	e.assertContains(invLive, "updated 3 min ago")
	e.assertContains(invLive, "777.00 PLN")

	form := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
		"stooq_base_url":       {"https://stooq.com/q/d/l/?s={symbol}&i=d"},
	}
	e.mustPostForm("/settings/market-data", form)

	plDash := e.mustGet("/?as_of=" + today)
	e.assertContains(plDash, "<strong>Na żywo</strong>")
	e.assertContains(plDash, "zaktualizowano 3 min temu")
	e.assertContains(plDash, "Odśwież notowania")

	plInv := e.mustGet("/investments?as_of=" + today)
	e.assertContains(plInv, "<strong>Na żywo</strong>")
	e.assertContains(plInv, "zaktualizowano 3 min temu")
	e.assertContains(plInv, "Odśwież notowania")

	plHist := e.mustGet("/?as_of=" + asOf)
	e.assertContains(plHist, "Zamknięcie 2024-06-30")
	e.assertNotContains(plHist, "quote-freshness-pill--live")
	e.assertNotContains(plHist, "every 60s")

	plHistInv := e.mustGet("/investments?as_of=" + asOf)
	e.assertContains(plHistInv, "Zamknięcie 2024-06-30")
	e.assertNotContains(plHistInv, "quote-freshness-pill--live")
	e.assertNotContains(plHistInv, "every 60s")
}

func TestRefreshQuotesEndpointUpdatesValuationsWithoutBlockingMutations(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	e := newEnvWithClock(t, func() time.Time { return now })
	today := now.Format("2006-01-02")
	e.setAppSetting("live_quotes_enabled", "1")

	started := make(chan struct{})
	release := make(chan struct{})
	e.setQuoteRefresher(func(ctx context.Context, mgr *db.DBManager) (etl.LiveQuotesSyncSummary, error) {
		close(started)
		<-release
		n, err := db.WriteLiveQuotes(ctx, mgr, []db.LiveQuoteInput{{
			InstrumentID: 1,
			PriceMicros:  777_000_000,
			Currency:     "PLN",
			Source:       "YFINANCE",
			QuotedAt:     now.Add(-time.Minute).UTC().Format(time.RFC3339),
			FetchedAt:    now.Add(-time.Minute).UTC().Format(time.RFC3339),
		}})
		return etl.LiveQuotesSyncSummary{RowsWritten: n, InstrumentsFetched: 1}, err
	})

	type result struct {
		resp *response
		err  error
	}
	done := make(chan result, 1)
	headers := e.sameOriginHeaders()
	headers["HX-Request"] = "true"
	headers["HX-Current-URL"] = e.base + "/?currency=PLN&as_of=" + today
	go func() {
		req, err := http.NewRequest(http.MethodPost, e.base+"/etl/quotes/refresh", nil)
		if err != nil {
			done <- result{err: err}
			return
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := e.client.Do(req)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		done <- result{resp: &response{status: resp.StatusCode, header: resp.Header, body: body}}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("quote refresher did not start")
	}
	if etl.IsEtlLockHeld(e.dbPath) {
		t.Fatal("quote refresh must not acquire the ETL flock")
	}
	account := e.postForm("/accounts", url.Values{
		"name": {"Refresh Concurrent"}, "broker": {"XTB"}, "account_type": {"OTHER"}, "currency": {"PLN"},
	})
	e.mustStatus(account, http.StatusOK)
	e.assertContains(account, "Account saved")
	close(release)

	res := <-done
	if res.err != nil {
		t.Fatalf("refresh request: %v", res.err)
	}
	e.mustStatus(res.resp, http.StatusOK)
	if strings.Contains(res.resp.text(), "<!DOCTYPE html>") {
		t.Fatal("refresh must return an HTMX partial")
	}
	e.assertContains(res.resp, "quote-freshness-pill--live")
	e.assertContains(res.resp, "<strong>Live</strong>")
	e.assertContains(res.resp, "updated 1 min ago")
	invAfter := e.mustGet("/investments?as_of=" + today)
	e.assertContains(invAfter, "quote-freshness-pill--live")
	e.assertContains(invAfter, "777.00 PLN")
	if got := e.scalar("SELECT COUNT(*) FROM accounts WHERE name = 'Refresh Concurrent'"); got != 1 {
		t.Fatalf("concurrent account rows = %d, want 1", got)
	}

	e.setQuoteRefresher(func(ctx context.Context, mgr *db.DBManager) (etl.LiveQuotesSyncSummary, error) {
		return etl.LiveQuotesSyncSummary{SkippedLocked: true}, nil
	})
	dashRefresh := e.do(http.MethodPost, "/etl/quotes/refresh", map[string]string{
		"Origin":         e.base,
		"Sec-Fetch-Site": "same-origin",
		"HX-Request":     "true",
		"HX-Current-URL": e.base + "/?currency=USD&as_of=" + today,
	}, nil)
	e.mustStatus(dashRefresh, http.StatusOK)
	e.assertContains(dashRefresh, `class="dashboard-toolbar" hx-get="/?currency=USD&amp;as_of=`+today+`"`)

	etlLock := e.acquireEtlLock()
	refreshWhileLocked := e.do(http.MethodPost, "/etl/quotes/refresh", map[string]string{
		"Origin":         e.base,
		"Sec-Fetch-Site": "same-origin",
		"HX-Request":     "true",
		"HX-Current-URL": e.base + "/investments?currency=USD&group_by=account&as_of=" + today,
	}, nil)
	e.mustStatus(refreshWhileLocked, http.StatusOK)
	if strings.Contains(refreshWhileLocked.text(), "<!DOCTYPE html>") {
		t.Fatal("locked refresh must return an investments partial")
	}
	e.assertContains(refreshWhileLocked, "quote-freshness-pill--live")
	e.assertContains(refreshWhileLocked, `class="investments-toolbar" hx-get="/investments?currency=USD&amp;group_by=account&amp;as_of=`+today+`"`)
	etlLock.Release()

	blocked := e.postForm("/accounts", url.Values{
		"name": {"Blocked After Release"}, "broker": {"XTB"}, "account_type": {"OTHER"}, "currency": {"PLN"},
	})
	e.mustStatus(blocked, http.StatusOK)

	quoteLock := etl.NewQuoteLock(e.dbPath)
	ok, err := quoteLock.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("acquire quote lock = %v, %v", ok, err)
	}
	defer quoteLock.Release()
	e.setQuoteRefresher(nil)
	skipped := e.do(http.MethodPost, "/etl/quotes/refresh", map[string]string{
		"Origin":         e.base,
		"Sec-Fetch-Site": "same-origin",
	}, nil)
	e.mustStatus(skipped, http.StatusOK)
	var payload struct {
		Status  string `json:"status"`
		Summary struct {
			SkippedLocked bool `json:"skipped_locked"`
		} `json:"summary"`
	}
	skipped.json(t, &payload)
	if !payload.Summary.SkippedLocked {
		t.Fatalf("locked refresh summary skipped_locked = false body=%s", skipped.text())
	}
	if got := e.scalar("SELECT COUNT(*) FROM live_quotes"); got != 1 {
		t.Fatalf("live_quotes rows = %d, want 1", got)
	}
	if got := e.scalar("SELECT price_micros FROM live_quotes WHERE instrument_id = 1"); got != 777_000_000 {
		t.Fatalf("live quote price = %d, want 777000000", got)
	}

	skippedHTMX := e.do(http.MethodPost, "/etl/quotes/refresh", map[string]string{
		"Origin":         e.base,
		"Sec-Fetch-Site": "same-origin",
		"HX-Request":     "true",
		"HX-Current-URL": e.base + "/?currency=PLN&as_of=" + today,
	}, nil)
	e.mustStatus(skippedHTMX, http.StatusOK)
	e.assertContains(skippedHTMX, "quote-freshness-pill--live")
}
