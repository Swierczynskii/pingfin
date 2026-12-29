package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

func soTempDB(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "pingfin.db")
}

func soOpenInitialized(t *testing.T, dbPath string) *db.DBManager {
	t.Helper()
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func soNewServer(t *testing.T, mgr *db.DBManager) *Server {
	t.Helper()
	srv, err := NewServer(testConfig(mgr.Path()), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterSettingsOpsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv
}

func soNewServerWithYFinance(t *testing.T, mgr *db.DBManager, available bool) *Server {
	t.Helper()
	srv, err := NewServer(testConfig(mgr.Path()), Options{
		AppVersion:        "test-version",
		YFinanceAvailable: func() bool { return available },
		RegisterRoutes: func(s *Server) {
			RegisterSettingsOpsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv
}

func soPostForm(handler http.Handler, target string, form url.Values, htmx bool) (int, http.Header, string) {
	headers := map[string]string{}
	for k, v := range sameOriginHeaders {
		headers[k] = v
	}
	headers["Content-Type"] = "application/x-www-form-urlencoded"
	if htmx {
		headers["HX-Request"] = "true"
	}
	rec := doRequest(handler, http.MethodPost, target, headers, strings.NewReader(form.Encode()))
	return rec.Code, rec.Header(), rec.Body.String()
}

func soLoadSettings(t *testing.T, mgr *db.DBManager) db.MarketDataSettings {
	t.Helper()
	var out db.MarketDataSettings
	err := mgr.WithQueries(func(q *sqlcdb.Queries) error {
		var err error
		out, err = db.LoadMarketDataSettings(context.Background(), q)
		return err
	})
	if err != nil {
		t.Fatalf("LoadMarketDataSettings: %v", err)
	}
	return out
}

func TestSettingsFixedYFinanceDefaultAndPersistence(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	srv := soNewServerWithYFinance(t, mgr, true)
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`hx-post="/settings/market-data"`, "yfinance", "Built-in default (not configurable)", "Available"} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /settings missing %q", want)
		}
	}
	for _, unwanted := range []string{`id="market_data_provider"`, `name="market_data_provider"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("GET /settings should not contain %q", unwanted)
		}
	}

	form := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"ignored"},
		"reporting_currency":   {"USD"},
	}
	status, headers, respBody := soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusOK {
		t.Fatalf("POST settings = %d body %q", status, respBody)
	}
	if headers.Get("HX-Refresh") != "true" {
		t.Errorf("expected HX-Refresh=true when language changes, got %q", headers.Get("HX-Refresh"))
	}
	if !strings.Contains(respBody, `hx-swap-oob="innerHTML"`) || !strings.Contains(respBody, "Domyślny (nie do konfiguracji)") {
		t.Errorf("POST response missing OOB banner or Polish fixed-provider badge: %q", respBody)
	}

	loaded := soLoadSettings(t, mgr)
	if loaded.MarketDataProvider != db.ProviderYfinance || loaded.ReportingCurrency != "USD" || loaded.UILanguage != "pl" {
		t.Fatalf("loaded settings = %+v", loaded)
	}
}

func TestSettingsRuntimeStatusYFinanceStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		available bool
	}{
		{"available", true},
		{"unavailable", false},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mgr := soOpenInitialized(t, soTempDB(t))
			srv := soNewServerWithYFinance(t, mgr, tc.available)
			handler := srv.Handler()

			rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET = %d body %q", rec.Code, body)
			}
			if !strings.Contains(body, `data-default-provider-pill>yfinance</span>`) {
				t.Error("missing read-only yfinance default provider pill")
			}
			if tc.available {
				if !strings.Contains(body, "Available") {
					t.Error("available GET missing Available status")
				}
				if strings.Contains(body, "PINGFIN_YFINANCE_CMD") {
					t.Error("available GET should not render the yfinance-not-configured hint")
				}
				if strings.Contains(body, `id="yfinance-only-warning"`) {
					t.Error("available GET should not render the warning")
				}
			} else {
				for _, want := range []string{"Not configured", "PINGFIN_YFINANCE_CMD", `id="yfinance-only-warning"`} {
					if !strings.Contains(body, want) {
						t.Errorf("unavailable GET missing %q", want)
					}
				}
			}

			form := url.Values{
				"ui_language":        {"en"},
				"reporting_currency": {"EUR"},
			}
			status, _, body := soPostForm(handler, "/settings/market-data", form, true)
			if status != http.StatusOK {
				t.Fatalf("POST = %d body %q", status, body)
			}
			loaded := soLoadSettings(t, mgr)
			if loaded.MarketDataProvider != db.ProviderYfinance || loaded.ReportingCurrency != "EUR" {
				t.Fatalf("saved settings = %+v", loaded)
			}
		})
	}
}

func TestSettingsIKZELimitModePersists(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	srv := soNewServerWithYFinance(t, mgr, true)
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d body %q", rec.Code, body)
	}
	for _, want := range []string{"IKZE limit mode", "Standard (1.2", "Self-employed / JDG", `name="ikze_limit_mode"`, `name="ike_custom_limit"`, `name="ikze_custom_limit"`} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /settings missing %q", want)
		}
	}

	form := url.Values{
		"ui_language":        {"en"},
		"reporting_currency": {"PLN"},
		"ikze_limit_mode":    {db.IKZELimitModeJDG},
		"ike_custom_limit":   {"31000"},
		"ikze_custom_limit":  {"17000.25"},
	}
	status, _, respBody := soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusOK {
		t.Fatalf("POST settings = %d body %q", status, respBody)
	}
	loaded := soLoadSettings(t, mgr)
	if loaded.IKZELimitMode != db.IKZELimitModeJDG || loaded.IKECustomLimit != "31000.00" || loaded.IKZECustomLimit != "17000.25" {
		t.Fatalf("loaded settings = %+v", loaded)
	}
	if !strings.Contains(respBody, `value="31000.00"`) || !strings.Contains(respBody, `<option value="jdg" selected>`) {
		t.Errorf("POST response missing persisted limit controls: %q", respBody)
	}

	form.Set("ike_custom_limit", "-5")
	status, _, respBody = soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusUnprocessableEntity || !strings.Contains(respBody, "non-negative PLN amount") {
		t.Fatalf("invalid custom limit = %d body %q", status, respBody)
	}
	if got := soLoadSettings(t, mgr); got.IKECustomLimit != "31000.00" || got.IKZELimitMode != db.IKZELimitModeJDG {
		t.Fatalf("settings mutated on 422: %+v", got)
	}

	form.Set("ike_custom_limit", "")
	form.Set("ikze_custom_limit", "")
	form.Set("ikze_limit_mode", "bogus")
	status, _, respBody = soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusUnprocessableEntity || !strings.Contains(respBody, "ikze_limit_mode") {
		t.Fatalf("invalid ikze mode = %d body %q", status, respBody)
	}
}

func TestSettingsLiveQuotesPersistenceAndValidation(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	srv := soNewServerWithYFinance(t, mgr, true)
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d body %q", rec.Code, body)
	}
	for _, want := range []string{
		"Live Intraday Quotes",
		`name="live_quotes_enabled"`,
		`name="live_quotes_interval_minutes"`,
		`name="market_hours_only"`,
		`<option value="15"`,
		"Every 15 minutes",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /settings missing %q", want)
		}
	}

	form := url.Values{
		"ui_language":                  {"en"},
		"reporting_currency":           {"PLN"},
		"live_quotes_enabled":          {"0", "1"},
		"live_quotes_interval_minutes": {"30"},
		"market_hours_only":            {"0"},
	}
	status, _, respBody := soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusOK {
		t.Fatalf("POST settings = %d body %q", status, respBody)
	}
	loaded := soLoadSettings(t, mgr)
	if !loaded.LiveQuotesEnabled || loaded.LiveQuotesIntervalMinutes != 30 || loaded.MarketHoursOnly {
		t.Fatalf("loaded live quotes settings = %+v", loaded)
	}
	if !strings.Contains(respBody, `name="live_quotes_enabled"`) || !strings.Contains(respBody, `value="1" checked`) {
		t.Errorf("POST response missing checked live quotes toggle: %q", respBody)
	}
	if !strings.Contains(respBody, `<option value="30" selected>`) {
		t.Errorf("POST response missing selected interval: %q", respBody)
	}

	form.Set("live_quotes_interval_minutes", "0")
	status, _, respBody = soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusUnprocessableEntity || !strings.Contains(respBody, "live_quotes_interval_minutes") {
		t.Fatalf("invalid interval = %d body %q", status, respBody)
	}
	if got := soLoadSettings(t, mgr); got.LiveQuotesIntervalMinutes != 30 || !got.LiveQuotesEnabled || got.MarketHoursOnly {
		t.Fatalf("settings mutated on 422: %+v", got)
	}

	preserveForm := url.Values{
		"ui_language":        {"en"},
		"reporting_currency": {"PLN"},
	}
	status, _, respBody = soPostForm(handler, "/settings/market-data", preserveForm, true)
	if status != http.StatusOK {
		t.Fatalf("POST preserve settings = %d body %q", status, respBody)
	}
	if got := soLoadSettings(t, mgr); !got.LiveQuotesEnabled || got.LiveQuotesIntervalMinutes != 30 || got.MarketHoursOnly {
		t.Fatalf("live quotes settings not preserved: %+v", got)
	}
}

func TestSettingsValidationErrors422(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	srv := soNewServer(t, mgr)
	handler := srv.Handler()

	form := url.Values{
		"ui_language":        {"en"},
		"reporting_currency": {"XXX"},
	}
	status, _, body := soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid currency status = %d body %q", status, body)
	}
	if !strings.Contains(body, "Unable to save settings") || !strings.Contains(body, "reporting_currency") {
		t.Errorf("422 body missing banner/field error: %q", body)
	}
	if got := soLoadSettings(t, mgr); got.ReportingCurrency != db.DefaultReportingCurrency {
		t.Fatalf("settings mutated on 422: %+v", got)
	}

	status, _, body = soPostForm(handler, "/settings/market-data", form, false)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "<html") {
		t.Fatalf("non-HTMX invalid status = %d", status)
	}
}

func TestSettingsBenchmarksPersistenceAndValidation(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	srv := soNewServerWithYFinance(t, mgr, true)
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Comparison Benchmarks",
		`name="enabled_benchmarks_present"`,
		`id="benchmark_wig20" name="enabled_benchmarks" type="checkbox" value="wig20" checked`,
		`id="benchmark_sp500" name="enabled_benchmarks" type="checkbox" value="sp500" checked`,
		`id="benchmark_nasdaq100" name="enabled_benchmarks" type="checkbox" value="nasdaq100" checked`,
		`id="benchmark_dax" name="enabled_benchmarks" type="checkbox" value="dax" checked`,
		`id="benchmark_nikkei225" name="enabled_benchmarks" type="checkbox" value="nikkei225">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /settings missing %q", want)
		}
	}

	form := url.Values{
		"ui_language":                {"en"},
		"reporting_currency":         {"PLN"},
		"enabled_benchmarks_present": {"1"},
		"enabled_benchmarks":         {"nikkei225", "wig20"},
	}
	status, _, respBody := soPostForm(handler, "/settings/market-data", form, true)
	if status != http.StatusOK {
		t.Fatalf("POST benchmarks = %d body %q", status, respBody)
	}
	loaded := soLoadSettings(t, mgr)
	if strings.Join(loaded.EnabledBenchmarks, ",") != "wig20,nikkei225" {
		t.Fatalf("loaded benchmarks = %v want [wig20 nikkei225]", loaded.EnabledBenchmarks)
	}
	if !strings.Contains(respBody, `id="benchmark_nikkei225" name="enabled_benchmarks" type="checkbox" value="nikkei225" checked`) {
		t.Errorf("POST response missing checked nikkei225")
	}

	clearForm := url.Values{
		"ui_language":                {"en"},
		"reporting_currency":         {"PLN"},
		"enabled_benchmarks_present": {"1"},
	}
	status, _, respBody = soPostForm(handler, "/settings/market-data", clearForm, true)
	if status != http.StatusOK {
		t.Fatalf("POST clear benchmarks = %d body %q", status, respBody)
	}
	if got := soLoadSettings(t, mgr).EnabledBenchmarks; len(got) != 0 {
		t.Fatalf("cleared benchmarks = %v want empty", got)
	}

	invalidBenchForm := url.Values{
		"ui_language":                {"en"},
		"reporting_currency":         {"PLN"},
		"enabled_benchmarks_present": {"1"},
		"enabled_benchmarks":         {"dax", "unknown_idx"},
	}
	status, _, respBody = soPostForm(handler, "/settings/market-data", invalidBenchForm, true)
	if status != http.StatusUnprocessableEntity || !strings.Contains(respBody, "unknown_idx") {
		t.Fatalf("invalid benchmark status=%d body=%q", status, respBody)
	}
	if !strings.Contains(respBody, `id="benchmark_dax" name="enabled_benchmarks" type="checkbox" value="dax" checked`) {
		t.Errorf("422 re-render did not preserve valid benchmark selection")
	}
	if got := soLoadSettings(t, mgr).EnabledBenchmarks; len(got) != 0 {
		t.Fatalf("benchmarks mutated on 422: %v", got)
	}

	invalidOtherForm := url.Values{
		"ui_language":                {"en"},
		"reporting_currency":         {"XXX"},
		"enabled_benchmarks_present": {"1"},
		"enabled_benchmarks":         {"ftse100"},
	}
	status, _, respBody = soPostForm(handler, "/settings/market-data", invalidOtherForm, true)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid currency status=%d", status)
	}
	if !strings.Contains(respBody, `id="benchmark_ftse100" name="enabled_benchmarks" type="checkbox" value="ftse100" checked`) {
		t.Errorf("422 on other field did not preserve benchmark selection")
	}

	plForm := url.Values{
		"ui_language":                {"pl"},
		"reporting_currency":         {"PLN"},
		"enabled_benchmarks_present": {"1"},
		"enabled_benchmarks":         {"wig20"},
	}
	status, _, respBody = soPostForm(handler, "/settings/market-data", plForm, true)
	if status != http.StatusOK || !strings.Contains(respBody, "Benchmarki porównawcze") {
		t.Fatalf("PL save status=%d missing Polish benchmarks heading", status)
	}
}
