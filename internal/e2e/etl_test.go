package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"pingfin/internal/etl"
)

// TestETLTriggerAndStatusPolling covers the UI ETL flow: trigger a job
// (mocked runner), then poll /etl/status and see the finished run.
func TestETLTriggerAndStatusPolling(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	e.setEtlRunner(func(dbPath, jobType, source string) (int, error) {
		_, err := e.mgr.DB().Exec(`INSERT INTO etl_runs
			(job_type, status, trigger_source, current_source, started_at, finished_at, pid, rows_written, summary_json)
			VALUES (?, 'succeeded', ?, 'PRICES', '2024-07-01T00:00:00Z', '2024-07-01T00:00:05Z', 4242, 7, '{"rows_written":7}')`,
			jobType, source)
		return 4242, err
	})

	triggered := e.postForm("/etl/trigger", nil)
	if triggered.status != http.StatusAccepted {
		t.Fatalf("trigger status = %d, want 202\nbody: %s", triggered.status, triggered.text())
	}
	calls := e.etlCalls()
	if len(calls) != 1 {
		t.Fatalf("etl runner calls = %d, want 1", len(calls))
	}
	if calls[0].Job != etl.JobAll || calls[0].Source != etl.TriggerUI || calls[0].DBPath != e.dbPath {
		t.Errorf("runner call = %+v, want %s/%s/%s", calls[0], etl.JobAll, etl.TriggerUI, e.dbPath)
	}

	status := e.mustGet("/etl/status")
	e.assertContains(status, "Market data sync completed")
	e.assertContains(status, "7")

	invalid := e.postForm("/etl/trigger", urlValues("job_type", "NOPE"))
	e.mustStatus(invalid, http.StatusBadRequest)
	e.assertContains(invalid, "invalid job_type")
}

// TestWriteGuardBlocksMutationsWhileETLRuns holds the real ETL flock and
// verifies the write guard rejects mutating requests (JSON + HTMX) while
// reads keep working, then recovers after release.
func TestWriteGuardBlocksMutationsWhileETLRuns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	lock := e.acquireEtlLock()

	plain := e.postForm("/accounts", url.Values{"name": {"blocked"}, "broker": {"x"}, "account_type": {"OTHER"}, "currency": {"PLN"}})
	e.mustStatus(plain, http.StatusConflict)
	e.assertContains(plain, "Changes are temporarily paused while an ETL sync is running")

	htmx := e.postFormWithHeaders("/accounts", url.Values{"name": {"blocked"}, "broker": {"x"}, "account_type": {"OTHER"}, "currency": {"PLN"}},
		map[string]string{"HX-Request": "true"})
	e.mustStatus(htmx, http.StatusConflict)
	if got := htmx.header.Get("HX-Retarget"); got != "#status-banner" {
		t.Errorf("HX-Retarget = %q, want #status-banner", got)
	}

	// Reads are unaffected.
	e.assertContains(e.mustGet("/accounts"), "XTB Domowe")

	lock.Release()
	e.assertContains(e.mustPostForm("/accounts", url.Values{"name": {"released"}, "broker": {"x"}, "account_type": {"OTHER"}, "currency": {"PLN"}}), "Account saved")
}

var nbpCurrencyPathRe = regexp.MustCompile(`/a/([A-Z]{3})/(\d{4}-\d{2}-\d{2})/(\d{4}-\d{2}-\d{2})/`)

// newNBPStub serves a fixed NBP Table A payload for any currency range.
func newNBPStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := nbpCurrencyPathRe.FindStringSubmatch(r.URL.Path)
		if m == nil {
			http.NotFound(w, r)
			return
		}
		currency := m[1]
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"table":"A","currency":%q,"code":%q,"rates":[
			{"no":"131/A/NBP/2024","effectiveDate":"2024-07-01","mid":4.0123},
			{"no":"132/A/NBP/2024","effectiveDate":"2024-07-02","mid":4.1234}]}`,
			currency, currency)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newGUSStub serves a matching YoY CPI reading (index 104.5 => 4.50%).
func newGUSStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		sectionID, goodsPos, err := etl.ResolveGUSCpiSectionAndGoodsPos(2024)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"page-count":1,"data":[{
			"id-zmienna":%d,"id-przekroj":%d,"id-rok":%s,"id-okres":%s,
			"id-pozycja-1":%d,"id-pozycja-2":%d,"id-pozycja-3":%d,
			"id-sposob-prezentacji-miara":%d,"wartosc":104.5}]}`,
			etl.GUSCPIVariableID, sectionID, q.Get("id-rok"), q.Get("id-okres"),
			etl.GUSCPIPosPoland, goodsPos, etl.GUSCPIPosHouseholdAll, etl.GUSCpiMeasureYoY)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newStooqStub serves one daily bar for every requested symbol.
func newStooqStub(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte("Date,Open,High,Low,Close,Volume\n2024-07-01,10.0,11.0,9.5,10.5,1000\n"))
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

// TestETLRunsAgainstStubbedUpstreams runs the real ETL CLI (NBP FX, GUS
// CPI, Stooq prices) against local HTTP stubs writing to the seeded
// database, and verifies rows plus etl_runs history.
func TestETLRunsAgainstStubbedUpstreams(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	beforeCLIRuns := e.scalar("SELECT COUNT(*) FROM etl_runs WHERE trigger_source = 'CLI' AND status = 'succeeded'")
	nbp := newNBPStub(t)
	gus := newGUSStub(t)
	stooq, stooqRequests := newStooqStub(t)

	// Point the persisted market-data settings at the local Stooq stub.
	if _, err := e.mgr.DB().Exec("UPDATE app_settings SET value = 'stooq' WHERE key = 'market_data_provider'"); err != nil {
		t.Fatalf("set provider: %v", err)
	}
	baseURL := stooq.URL + "/q/d/l/?s={symbol}&i=d"
	if _, err := e.mgr.DB().Exec("UPDATE app_settings SET value = ? WHERE key = 'stooq_base_url'", baseURL); err != nil {
		t.Fatalf("set stooq url: %v", err)
	}

	run := func(args ...string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := etl.RunCLI(append([]string{"--db", e.dbPath}, args...), etl.CLIOptions{
			Stdout: &out, Stderr: &errOut, NBPBaseURL: nbp.URL, GUSBaseURL: gus.URL,
			Now: func() time.Time { return time.Date(2024, 7, 31, 0, 0, 0, 0, time.UTC) },
		})
		if code != 0 {
			t.Fatalf("etl %v exit = %d\nstdout: %s\nstderr: %s", args, code, out.String(), errOut.String())
		}
	}

	run("fx", "--start-date", "2024-07-01", "--end-date", "2024-07-02", "--currency", "USD")
	if got := e.scalar("SELECT COUNT(*) FROM fx_rates WHERE currency = 'USD' AND rate_date BETWEEN '2024-07-01' AND '2024-07-02'"); got != 2 {
		t.Errorf("USD FX rows in July = %d, want 2", got)
	}
	if got := e.scalar("SELECT rate_e6 FROM fx_rates WHERE currency = 'USD' AND rate_date = '2024-07-02'"); got != 4_123_400 {
		t.Errorf("2024-07-02 USD rate = %d, want 4123400", got)
	}

	run("cpi", "--start-month", "2024-07", "--end-month", "2024-07")
	if got := e.scalar("SELECT yoy_bps FROM cpi_monthly WHERE year_month = '2024-07'"); got != 450 {
		t.Errorf("2024-07 CPI = %d bps, want 450", got)
	}

	run("prices")
	if stooqRequests.Load() == 0 {
		t.Fatal("Stooq stub received no requests")
	}
	if got := e.scalar("SELECT COUNT(*) FROM market_prices WHERE price_date = '2024-07-01'"); got == 0 {
		t.Error("no market prices written from the Stooq stub")
	}

	// Each job recorded a succeeded CLI run.
	if got, want := e.scalar("SELECT COUNT(*) FROM etl_runs WHERE trigger_source = 'CLI' AND status = 'succeeded'"), beforeCLIRuns+3; got != want {
		t.Errorf("succeeded CLI etl_runs = %d, want %d", got, want)
	}
	if got := e.scalar("SELECT COUNT(*) FROM etl_runs WHERE job_type = 'PRICES' AND status = 'succeeded' AND rows_written > 0"); got != 1 {
		t.Errorf("succeeded PRICES runs with rows = %d, want 1", got)
	}

	// The refreshed CPI+F prices are visible through the web UI.
	e.assertContains(e.mustGet("/etl/status"), "Market data sync completed")
}
