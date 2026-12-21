package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/portfolio"
)

func TestLiveQuoteOverlayCurrentDayWebAndCacheInvalidation(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	env := newAnalyticsSeedServerWithClock(t, func() time.Time { return now })
	const todayStr = "2026-12-19"
	perfURL := "/investments/performance.json?currency=PLN&as_of=" + todayStr

	if before := perfLastValue(t, env.get(perfURL)); before != 1200 {
		t.Fatalf("seeded perf value = %v, want 1200", before)
	}
	if got := perfLastValue(t, env.get(perfURL)); got != 1200 {
		t.Fatalf("warm perf value = %v, want 1200", got)
	}
	rec := env.get("/investments?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET /investments before live quote")
	if !strings.Contains(rec.Body.String(), "1 200.00 PLN") {
		t.Fatalf("investments before live quote missing manual valuation body=%s", rec.Body.String())
	}
	rec = env.get("/?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET / before live quote")

	quoteAt := now.Add(-time.Hour)
	prev := int64(140_000_000)
	if _, err := db.WriteLiveQuotes(context.Background(), env.mgr, []db.LiveQuoteInput{{
		InstrumentID: env.instID, PriceMicros: 150_000_000, PrevCloseMicros: &prev,
		Currency: "PLN", Source: "YFINANCE",
		QuotedAt: quoteAt.Format(time.RFC3339), FetchedAt: quoteAt.Format(time.RFC3339),
	}}); err != nil {
		t.Fatalf("WriteLiveQuotes: %v", err)
	}

	if after := perfLastValue(t, env.get(perfURL)); after != 1500 {
		t.Fatalf("perf value after live quote = %v, want 1500", after)
	}

	rec = env.get("/investments?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET /investments after live quote")
	if !strings.Contains(rec.Body.String(), "1 500.00 PLN") {
		t.Fatalf("investments after live quote missing live valuation body=%s", rec.Body.String())
	}

	rec = env.get("/?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET / after live quote")
	if !strings.Contains(rec.Body.String(), "1 500.00 PLN") {
		t.Fatalf("dashboard after live quote missing live valuation body=%s", rec.Body.String())
	}

	histRec := env.get("/dashboard/history.json?currency=PLN&as_of=" + todayStr)
	assertStatus(t, histRec, http.StatusOK, "history.json after live quote")
	var hist struct {
		Series []struct {
			Time        string  `json:"time"`
			Investments float64 `json:"investments"`
		} `json:"series"`
	}
	if err := json.Unmarshal(histRec.Body.Bytes(), &hist); err != nil {
		t.Fatalf("decode history.json: %v body=%s", err, histRec.Body.String())
	}
	if len(hist.Series) == 0 || hist.Series[len(hist.Series)-1].Investments != 1500 {
		t.Fatalf("history series = %+v, want last investments 1500", hist.Series)
	}
}

func TestAnalyticsCacheExpiresLiveQuoteAtStaleness(t *testing.T) {
	current := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	env := newAnalyticsSeedServerWithClock(t, func() time.Time { return current })
	const todayStr = "2026-12-19"
	perfURL := "/investments/performance.json?currency=PLN&as_of=" + todayStr

	if _, err := env.mgr.DB().ExecContext(context.Background(),
		"INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, ?, ?, ?, 'YFINANCE')",
		env.instID, "2026-12-17", 100_000_000, "PLN"); err != nil {
		t.Fatalf("seed market price: %v", err)
	}
	quoteAt := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	if _, err := db.WriteLiveQuotes(context.Background(), env.mgr, []db.LiveQuoteInput{{
		InstrumentID: env.instID, PriceMicros: 150_000_000,
		Currency: "PLN", Source: "YFINANCE",
		QuotedAt: quoteAt.Format(time.RFC3339), FetchedAt: quoteAt.Format(time.RFC3339),
	}}); err != nil {
		t.Fatalf("WriteLiveQuotes: %v", err)
	}

	if liveVal := perfLastValue(t, env.get(perfURL)); liveVal != 1500 {
		t.Fatalf("perf value with fresh live quote = %v, want 1500", liveVal)
	}
	rec := env.get("/?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET / with fresh live quote")
	if !strings.Contains(rec.Body.String(), "1 500.00 PLN") {
		t.Fatalf("dashboard missing live valuation body=%s", rec.Body.String())
	}

	current = quoteAt.Add(portfolio.LiveQuoteMaxAge)
	if boundary := perfLastValue(t, env.get(perfURL)); boundary != 1500 {
		t.Fatalf("perf value at exact staleness boundary = %v, want 1500", boundary)
	}
	rec = env.get("/?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET / at exact staleness boundary")
	if !strings.Contains(rec.Body.String(), "1 500.00 PLN") {
		t.Fatalf("dashboard at exact staleness boundary missing live valuation body=%s", rec.Body.String())
	}

	current = quoteAt.Add(portfolio.LiveQuoteMaxAge + time.Second)
	if staleVal := perfLastValue(t, env.get(perfURL)); staleVal != 1000 {
		t.Fatalf("perf value after live quote expiry = %v, want EOD 1000", staleVal)
	}
	rec = env.get("/?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET / after live quote expiry")
	if !strings.Contains(rec.Body.String(), "1 000.00 PLN") {
		t.Fatalf("dashboard after live quote expiry missing EOD valuation body=%s", rec.Body.String())
	}
	rec = env.get("/investments?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET /investments after live quote expiry")
	if !strings.Contains(rec.Body.String(), "1 000.00 PLN") {
		t.Fatalf("investments after live quote expiry missing EOD valuation body=%s", rec.Body.String())
	}
}

func TestAnalyticsCacheExpiresLiveQuoteAtLocalDateRollover(t *testing.T) {
	loc := time.FixedZone("UTC+5", 5*3600)
	current := time.Date(2026, 12, 19, 10, 0, 0, 0, loc)
	env := newAnalyticsSeedServerWithClock(t, func() time.Time { return current })
	const todayStr = "2026-12-19"
	perfURL := "/investments/performance.json?currency=PLN&as_of=" + todayStr

	if _, err := env.mgr.DB().ExecContext(context.Background(),
		"INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, ?, ?, ?, 'YFINANCE')",
		env.instID, "2026-12-18", 100_000_000, "PLN"); err != nil {
		t.Fatalf("seed market price: %v", err)
	}
	quoteAt := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	if _, err := db.WriteLiveQuotes(context.Background(), env.mgr, []db.LiveQuoteInput{{
		InstrumentID: env.instID, PriceMicros: 150_000_000,
		Currency: "PLN", Source: "YFINANCE",
		QuotedAt: quoteAt.Format(time.RFC3339), FetchedAt: quoteAt.Format(time.RFC3339),
	}}); err != nil {
		t.Fatalf("WriteLiveQuotes: %v", err)
	}

	if liveVal := perfLastValue(t, env.get(perfURL)); liveVal != 1500 {
		t.Fatalf("perf value with fresh live quote = %v, want 1500", liveVal)
	}
	rec := env.get("/?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET / with fresh live quote")
	if !strings.Contains(rec.Body.String(), "1 500.00 PLN") {
		t.Fatalf("dashboard missing live valuation body=%s", rec.Body.String())
	}
	rec = env.get("/investments?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET /investments with fresh live quote")
	if !strings.Contains(rec.Body.String(), "1 500.00 PLN") {
		t.Fatalf("investments missing live valuation body=%s", rec.Body.String())
	}

	current = time.Date(2026, 12, 20, 0, 0, 1, 0, loc)
	if stillFresh := quoteAt.Add(portfolio.LiveQuoteMaxAge); !current.Before(stillFresh) {
		t.Fatalf("test clock must stay within live quote freshness window: now=%v expiry=%v", current, stillFresh)
	}
	if perf := perfLastValue(t, env.get(perfURL)); perf != 1000 {
		t.Fatalf("perf value after local date rollover = %v, want EOD 1000", perf)
	}
	rec = env.get("/?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET / after local date rollover")
	if !strings.Contains(rec.Body.String(), "1 000.00 PLN") {
		t.Fatalf("dashboard after local date rollover missing EOD valuation body=%s", rec.Body.String())
	}
	rec = env.get("/investments?currency=PLN&as_of=" + todayStr)
	assertStatus(t, rec, http.StatusOK, "GET /investments after local date rollover")
	if !strings.Contains(rec.Body.String(), "1 000.00 PLN") {
		t.Fatalf("investments after local date rollover missing EOD valuation body=%s", rec.Body.String())
	}
}
