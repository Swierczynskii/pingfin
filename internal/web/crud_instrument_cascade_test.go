package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
)

func seedInstrumentCascadeDeps(t *testing.T, env *crudTestEnv, accountID, instrumentID int64, manualPrices int) int64 {
	t.Helper()
	ctx := context.Background()
	tx, err := db.CreateTransaction(ctx, env.mgr.Queries(), db.TransactionInput{
		AccountID: accountID, InstrumentID: &instrumentID, TxType: "BUY", TradeDate: "2026-02-01",
		Quantity: decimal.NewFromInt(10), Price: decimal.NewFromInt(100),
		GrossAmount: decimal.NewFromInt(1000), Currency: "PLN", Notes: "cascade instrument dep",
	})
	if err != nil {
		t.Fatalf("seed instrument transaction: %v", err)
	}
	for i := 0; i < manualPrices; i++ {
		if _, err := db.CreateManualPrice(ctx, env.mgr.Queries(), db.ManualPriceInput{
			InstrumentID: instrumentID, PriceDate: fmt.Sprintf("2026-02-%02d", i+1),
			Price: decimal.NewFromFloat(101.5), Currency: "PLN", Notes: "cascade price",
		}); err != nil {
			t.Fatalf("seed instrument manual price: %v", err)
		}
	}
	stmts := []string{
		`INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2026-02-10', 101500000, 'PLN', 'YFINANCE')`,
		`INSERT INTO market_dividends (instrument_id, ex_date, amount_micros, currency, source) VALUES (?, '2026-02-11', 250000, 'PLN', 'YFINANCE')`,
		`INSERT INTO market_splits (instrument_id, split_date, ratio_e6, source) VALUES (?, '2026-02-12', 2000000, 'YFINANCE')`,
		`INSERT INTO live_quotes (instrument_id, price_micros, currency, source, quoted_at, fetched_at) VALUES (?, 102000000, 'PLN', 'YFINANCE', '2026-02-13T10:00:00Z', '2026-02-13T10:00:01Z')`,
		`INSERT INTO instrument_fundamentals (instrument_id, source, fetched_at) VALUES (?, 'YFINANCE', '2026-02-13T10:00:00Z')`,
	}
	for _, stmt := range stmts {
		if _, err := env.mgr.DB().ExecContext(ctx, stmt, instrumentID); err != nil {
			t.Fatalf("seed instrument market dep: %v", err)
		}
	}
	return tx.ID
}

func assertInstrumentDepsGone(t *testing.T, env *crudTestEnv, instrumentID int64) {
	t.Helper()
	for _, table := range []string{
		"transactions", "manual_prices", "market_prices", "market_dividends",
		"market_splits", "live_quotes", "instrument_fundamentals",
	} {
		if n := countDB(t, env, "SELECT COUNT(*) FROM "+table+" WHERE instrument_id = ?", instrumentID); n != 0 {
			t.Errorf("%s rows after cascade = %d, want 0", table, n)
		}
	}
}

func TestCRUDInstrumentCascadeDeletePromptAndConfirmationFlow(t *testing.T) {
	env := newCrudTestEnv(t)
	acc := env.mustAccount(t, "Cascade Instrument Account")
	inst := env.mustInstrument(t, "CDR")
	txID := seedInstrumentCascadeDeps(t, env, acc.ID, inst.ID, 2)

	instNoManual := env.mustInstrument(t, "PKO")
	seedInstrumentCascadeDeps(t, env, acc.ID, instNoManual.ID, 0)
	recNoManual := env.del(fmt.Sprintf("/instruments/%d", instNoManual.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, recNoManual, http.StatusConflict, "non-cascade instrument delete conflict without manual prices")
	assertContains(t, recNoManual, "Transactions: 1")
	assertNotContains(t, recNoManual, "Manual prices:")

	rec := env.del(fmt.Sprintf("/instruments/%d?page=1&per_page=10", inst.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusConflict, "non-cascade instrument delete conflict")
	assertContains(t, rec, "Instrument has linked records",
		fmt.Sprintf(`data-cascade-confirm="%d"`, inst.ID),
		fmt.Sprintf(`hx-post="/instruments/%d/delete?page=1&amp;per_page=10"`, inst.ID),
		`name="cascade" value="true"`,
		"Delete instrument and all linked records",
		"CDR (XWAR)",
		"Transactions: 1",
		"Manual prices: 2",
		"Associated market prices, dividends, splits, live quotes, and fundamentals will also be removed.",
		`href="/instruments?page=1&amp;per_page=10"`)
	assertNotContains(t, rec, "Cannot delete this instrument", "banner-error")
	body := rec.Body.String()
	panelIdx := strings.Index(body, `id="instruments-form-panel"`)
	if panelIdx < 0 {
		t.Fatalf("expected instruments form panel in response:\n%s", body)
	}
	endIdx := min(panelIdx+180, len(body))
	if strings.Contains(body[panelIdx:endIdx], " open") {
		t.Fatalf("expected instruments form panel collapsed during cascade prompt:\n%s", body[panelIdx:endIdx])
	}
	if got, err := db.GetInstrument(context.Background(), env.mgr.Queries(), inst.ID); err != nil || got == nil {
		t.Fatalf("instrument should remain after refused delete: %v %v", got, err)
	}

	rec = env.post(t, fmt.Sprintf("/instruments/%d/delete", inst.ID), url.Values{}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusConflict, "non-cascade POST instrument delete conflict")
	assertContains(t, rec, "Instrument has linked records", "Delete instrument and all linked records")
	assertNotContains(t, rec, "Cannot delete this instrument", "banner-error")

	rec = env.post(t, fmt.Sprintf("/instruments/%d/delete?page=1&per_page=10", inst.ID), url.Values{"cascade": {"true"}}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "cascade POST instrument delete")
	assertContains(t, rec, "Instrument deleted", "Removed &#34;CDR (XWAR)&#34;.")
	if got, err := db.GetInstrument(context.Background(), env.mgr.Queries(), inst.ID); err != nil || got != nil {
		t.Fatalf("instrument after cascade delete = %v err=%v", got, err)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM transactions WHERE id = ?", txID); n != 0 {
		t.Errorf("transaction row after cascade = %d, want 0", n)
	}
	assertInstrumentDepsGone(t, env, inst.ID)
}

func TestCRUDInstrumentDeleteWithoutTransactionsSkipsPrompt(t *testing.T) {
	env := newCrudTestEnv(t)
	inst := env.mustInstrument(t, "MPX")
	ctx := context.Background()
	if _, err := db.CreateManualPrice(ctx, env.mgr.Queries(), db.ManualPriceInput{
		InstrumentID: inst.ID, PriceDate: "2026-02-01", Price: decimal.NewFromInt(50), Currency: "PLN",
	}); err != nil {
		t.Fatalf("seed manual price: %v", err)
	}
	if _, err := env.mgr.DB().ExecContext(ctx,
		`INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2026-02-01', 50000000, 'PLN', 'YFINANCE')`, inst.ID); err != nil {
		t.Fatalf("seed market price: %v", err)
	}

	rec := env.del(fmt.Sprintf("/instruments/%d", inst.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "direct instrument delete with cascading dependents")
	assertContains(t, rec, "Instrument deleted", "Removed &#34;MPX (XWAR)&#34;.")
	if got, err := db.GetInstrument(ctx, env.mgr.Queries(), inst.ID); err != nil || got != nil {
		t.Fatalf("instrument after direct delete = %v err=%v", got, err)
	}
	assertInstrumentDepsGone(t, env, inst.ID)
}

func TestCRUDInstrumentCascadeDeleteViaDeleteQueryParamAndLocale(t *testing.T) {
	env := newCrudTestEnv(t)
	ctx := context.Background()
	if _, err := db.SaveUILanguage(ctx, env.mgr, "pl"); err != nil {
		t.Fatalf("SaveUILanguage: %v", err)
	}
	acc := env.mustAccount(t, "Konto instrumentu")
	inst := env.mustInstrument(t, "KTY")
	seedInstrumentCascadeDeps(t, env, acc.ID, inst.ID, 1)

	rec := env.del(fmt.Sprintf("/instruments/%d?cascade=not-a-bool", inst.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusConflict, "invalid cascade flag falls back to non-cascade")
	assertContains(t, rec, "Instrument ma powiązane rekordy",
		"Usuń instrument i wszystkie powiązane rekordy",
		"Usunięcie instrumentu &#39;KTY (XWAR)&#39;",
		"Transakcje: 1",
		"Ręczne ceny: 1",
		"Powiązane ceny rynkowe, dywidendy, splity, notowania na żywo i dane fundamentalne również zostaną usunięte.")
	assertNotContains(t, rec, "Cannot delete this instrument", "Instrument has linked records", "banner-error")

	rec = env.del(fmt.Sprintf("/instruments/%d?cascade=1", inst.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "cascade DELETE instrument")
	assertContains(t, rec, "Usunięto: Instrument", "Usunięto „KTY (XWAR)”.")
	if got, err := db.GetInstrument(ctx, env.mgr.Queries(), inst.ID); err != nil || got != nil {
		t.Fatalf("instrument after cascade DELETE = %v err=%v", got, err)
	}
	assertInstrumentDepsGone(t, env, inst.ID)
}

func TestCRUDInstrumentConflictFallbackIsLocalized(t *testing.T) {
	for _, tc := range []struct {
		lang string
		want string
	}{
		{"en", "Cannot delete this instrument because it is referenced by existing transactions."},
		{"pl", "Nie można usunąć tego instrumentu, ponieważ odwołują się do niego istniejące transakcje."},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			env := newCrudTestEnv(t)
			ctx := context.Background()
			if tc.lang == "pl" {
				if _, err := db.SaveUILanguage(ctx, env.mgr, "pl"); err != nil {
					t.Fatalf("SaveUILanguage: %v", err)
				}
			}
			inst := env.mustInstrument(t, "BLK")
			if _, err := env.mgr.DB().ExecContext(ctx,
				`CREATE TRIGGER block_instrument_delete BEFORE DELETE ON instruments BEGIN SELECT RAISE(ABORT, 'FOREIGN KEY constraint failed'); END`); err != nil {
				t.Fatalf("create blocking trigger: %v", err)
			}
			rec := env.del(fmt.Sprintf("/instruments/%d", inst.ID), bondsCRUDHTMXHeaders)
			assertStatus(t, rec, http.StatusConflict, "instrument conflict fallback")
			assertContains(t, rec, tc.want, "banner-error")
			if tc.lang == "pl" {
				assertNotContains(t, rec, "Cannot delete this instrument")
			}
			assertNotContains(t, rec, "data-cascade-confirm")
		})
	}
}
