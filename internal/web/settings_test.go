package web

import (
	"context"
	"encoding/json"
	"fmt"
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
	srv, err := NewServer(testConfig(mgr.Path()), Options{
		AppVersion:        "test-version",
		YFinanceAvailable: func() bool { return true },
		RegisterRoutes: func(s *Server) {
			RegisterSettingsOpsRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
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
	srv, err := NewServer(testConfig(mgr.Path()), Options{
		AppVersion:        "test-version",
		YFinanceAvailable: func() bool { return true },
		RegisterRoutes: func(s *Server) {
			RegisterSettingsOpsRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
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
	srv, err := NewServer(testConfig(mgr.Path()), Options{
		AppVersion:        "test-version",
		YFinanceAvailable: func() bool { return true },
		RegisterRoutes: func(s *Server) {
			RegisterSettingsOpsRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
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
	srv, err := NewServer(testConfig(mgr.Path()), Options{
		AppVersion:        "test-version",
		YFinanceAvailable: func() bool { return true },
		RegisterRoutes: func(s *Server) {
			RegisterSettingsOpsRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Comparison Benchmarks",
		`hx-post="/settings/benchmarks"`,
		`id="benchmark_symbol"`,
		`id="benchmark_label"`,
		`hx-post="/settings/benchmarks/delete"`,
		"Quick-add presets",
		"WIG20 (Warsaw)",
		"ETFBW20TR.WA",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /settings missing %q", want)
		}
	}

	add := func(symbol, label string) (int, string) {
		form := url.Values{"symbol": {symbol}, "label": {label}}
		status, _, respBody := soPostForm(handler, "/settings/benchmarks", form, true)
		return status, respBody
	}

	status, respBody := add("VWCE.DE", "VWCE")
	if status != http.StatusOK {
		t.Fatalf("POST add benchmark = %d body %q", status, respBody)
	}
	loaded := soLoadSettings(t, mgr)
	found := false
	for _, cfg := range loaded.EnabledBenchmarks {
		if cfg.Symbol == "VWCE.DE" {
			found = true
			if cfg.Label != "VWCE" || cfg.Key != "vwce.de" {
				t.Fatalf("unexpected config = %+v", cfg)
			}
		}
	}
	if !found {
		t.Fatalf("VWCE.DE not persisted: %+v", loaded.EnabledBenchmarks)
	}

	rec = doRequest(handler, http.MethodGet, "/investments/benchmarks.json", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("benchmarks.json status=%d body=%q", rec.Code, rec.Body.String())
	}
	var benchResp invBenchmarksPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &benchResp); err != nil {
		t.Fatalf("decode benchmarks.json: %v", err)
	}
	vwceFound := false
	for _, b := range benchResp.Benchmarks {
		if b.Key == "vwce.de" {
			vwceFound = true
			if b.Label != "VWCE" || b.Ticker != "VWCE.DE" {
				t.Fatalf("vwce benchmark=%+v", b)
			}
		}
	}
	if !vwceFound {
		t.Fatalf("VWCE.DE missing from benchmarks.json: %+v", benchResp.Benchmarks)
	}

	del := url.Values{"key": {"vwce.de"}}
	status, _, respBody = soPostForm(handler, "/settings/benchmarks/delete", del, true)
	if status != http.StatusOK {
		t.Fatalf("POST delete benchmark = %d body %q", status, respBody)
	}
	loaded = soLoadSettings(t, mgr)
	for _, cfg := range loaded.EnabledBenchmarks {
		if cfg.Symbol == "VWCE.DE" {
			t.Fatalf("VWCE.DE still present after delete: %+v", loaded.EnabledBenchmarks)
		}
	}

	status, respBody = add("-BAD", "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for leading-dash symbol, got %d body %q", status, respBody)
	}
	loaded = soLoadSettings(t, mgr)
	for _, cfg := range loaded.EnabledBenchmarks {
		if cfg.Symbol == "-BAD" {
			t.Fatalf("-BAD was persisted despite invalid symbol: %+v", loaded.EnabledBenchmarks)
		}
	}

	if _, err := db.SaveMarketDataSettings(context.Background(), mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks:  []db.BenchmarkConfig{{Key: "wig20", Symbol: "ETFBW20TR.WA", Label: "WIG20 (Warsaw)", Currency: "PLN"}},
	}); err != nil {
		t.Fatal(err)
	}
	status, respBody = add("etfbw20tr.wa", "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for duplicate symbol, got %d body %q", status, respBody)
	}

	rec = doRequest(handler, http.MethodGet, "/investments/benchmarks.json", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("benchmarks.json status=%d body=%q", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &benchResp); err != nil {
		t.Fatalf("decode benchmarks.json: %v", err)
	}
	cpiFound := false
	for _, b := range benchResp.Benchmarks {
		if b.Key == "cpi" {
			cpiFound = true
		}
	}
	if !cpiFound {
		t.Fatalf("benchmarks.json missing Polish CPI: %+v", benchResp.Benchmarks)
	}
}

func TestSettingsBenchmarksPLRendering(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	if _, err := db.SaveUILanguage(context.Background(), mgr, db.UILanguagePL); err != nil {
		t.Fatal(err)
	}
	srv := soNewServerWithYFinance(t, mgr, true)
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings PL = %d body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Benchmarki porównawcze",
		"Dodaj benchmark",
		"Szybkie dodanie",
		"WIG20 (Warszawa)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /settings PL missing %q", want)
		}
	}
}

func TestSettingsBenchmarksOldFormRemoved(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	srv, err := NewServer(testConfig(mgr.Path()), Options{
		AppVersion:        "test-version",
		YFinanceAvailable: func() bool { return true },
		RegisterRoutes: func(s *Server) {
			RegisterSettingsOpsRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, unwanted := range []string{
		`name="enabled_benchmarks"`,
		`name="enabled_benchmarks_present"`,
	} {
		if strings.Contains(body, unwanted) {
			t.Errorf("GET /settings should not contain old checkbox form %q", unwanted)
		}
	}
}

func TestSettingsBenchmarksQuickAddPresetDeletePricesAndCap(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	srv := soNewServerWithYFinance(t, mgr, true)
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/settings", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<input type="hidden" name="symbol" value="ETFBW20TR.WA">`,
		`<input type="hidden" name="symbol" value="^GSPC">`,
		`<input type="hidden" name="symbol" value="^N225">`,
		`<div class="benchmark-settings-item">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /settings missing %q", want)
		}
	}
	if strings.Contains(body, `<label class="benchmark-settings-item">`) || strings.Contains(body, `<label class="form-checkbox-row benchmark-settings-item">`) {
		t.Errorf("GET /settings must not wrap delete form in <label>")
	}

	status, _, respBody := soPostForm(handler, "/settings/benchmarks", url.Values{"symbol": {"^N225"}}, true)
	if status != http.StatusOK {
		t.Fatalf("quick-add ^N225 status = %d body %q", status, respBody)
	}
	loaded := soLoadSettings(t, mgr)
	var nikkei *db.BenchmarkConfig
	for i := range loaded.EnabledBenchmarks {
		if loaded.EnabledBenchmarks[i].Key == "nikkei225" {
			nikkei = &loaded.EnabledBenchmarks[i]
			break
		}
	}
	if nikkei == nil || nikkei.Symbol != "^N225" || nikkei.Currency != "JPY" || nikkei.Label != "Nikkei 225 (Japan)" {
		t.Fatalf("quick-add nikkei config = %+v (all=%+v)", nikkei, loaded.EnabledBenchmarks)
	}

	status, _, dupBody := soPostForm(handler, "/settings/benchmarks", url.Values{"symbol": {"^N225"}}, true)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate preset status = %d body %q", status, dupBody)
	}
	if got := strings.Count(dupBody, `class="form-error"`); got != 1 {
		t.Fatalf("expected 1 form-error element, got %d in %q", got, dupBody)
	}

	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO benchmark_prices (benchmark_key, symbol, price_date, close_micros, currency, source)
		VALUES ('nikkei225', '^N225', '2026-12-01', 39000000000, 'JPY', 'YFINANCE'),
		       ('wig20', 'ETFBW20TR.WA', '2026-12-01', 220000000, 'PLN', 'YFINANCE')`); err != nil {
		t.Fatalf("seed benchmark_prices: %v", err)
	}
	status, _, delBody := soPostForm(handler, "/settings/benchmarks/delete", url.Values{"key": {"nikkei225"}}, true)
	if status != http.StatusOK {
		t.Fatalf("delete nikkei225 status = %d body %q", status, delBody)
	}
	var nikkeiRows, wigRows int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'nikkei225'").Scan(&nikkeiRows); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'wig20'").Scan(&wigRows); err != nil {
		t.Fatal(err)
	}
	if nikkeiRows != 0 || wigRows != 1 {
		t.Fatalf("after delete nikkeiRows=%d want 0, wigRows=%d want 1", nikkeiRows, wigRows)
	}

	capConfigs := make([]db.BenchmarkConfig, 0, db.MaxBenchmarks)
	for i := 0; i < db.MaxBenchmarks; i++ {
		sym := fmt.Sprintf("SYM%02d.DE", i)
		capConfigs = append(capConfigs, db.BenchmarkConfig{
			Key:    strings.ToLower(sym),
			Symbol: sym,
			Label:  sym,
		})
	}
	if _, err := db.SaveMarketDataSettings(ctx, mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks:  capConfigs,
	}); err != nil {
		t.Fatalf("seed MaxBenchmarks: %v", err)
	}
	status, _, capBody := soPostForm(handler, "/settings/benchmarks", url.Values{"symbol": {"EXTRA.DE"}}, true)
	if status != http.StatusUnprocessableEntity || !strings.Contains(capBody, fmt.Sprintf("Maximum of %d benchmarks reached.", db.MaxBenchmarks)) {
		t.Fatalf("cap reached status = %d body %q", status, capBody)
	}
	if got := len(soLoadSettings(t, mgr).EnabledBenchmarks); got != db.MaxBenchmarks {
		t.Fatalf("enabled benchmarks len = %d want %d", got, db.MaxBenchmarks)
	}
}
