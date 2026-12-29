package db

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

func TestLoadDefaultsOnEmpty(t *testing.T) {
	mgr, _ := newTestManager(t)
	s, err := LoadMarketDataSettings(context.Background(), mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, DefaultMarketDataSettings()) {
		t.Fatalf("got %+v want defaults %+v", s, DefaultMarketDataSettings())
	}
	if s.MarketDataProvider != ProviderYfinance {
		t.Fatalf("defaults should use yfinance: %+v", s)
	}
}

func TestSaveLoadMarketDataSettings(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	saved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyEUR,
		UILanguage:         "pl",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.MarketDataProvider != ProviderYfinance || saved.ReportingCurrency != CurrencyEUR || saved.UILanguage != "pl" {
		t.Fatalf("saved = %+v", saved)
	}
	saved2, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyUSD,
		UILanguage:         "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved2.ReportingCurrency != CurrencyUSD || saved2.UILanguage != "en" {
		t.Fatalf("saved2 = %+v", saved2)
	}
}

func TestIKZELimitSettingsRoundTrip(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	saved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
		UILanguage:         "en",
		IKZELimitMode:      IKZELimitModeJDG,
		IKECustomLimit:     "30000",
		IKZECustomLimit:    "16000.5",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.IKZELimitMode != IKZELimitModeJDG || saved.IKECustomLimit != "30000.00" || saved.IKZECustomLimit != "16000.50" {
		t.Fatalf("saved limits settings = %+v", saved)
	}
	loaded, err := LoadMarketDataSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.IKZELimitMode != IKZELimitModeJDG || loaded.IKECustomLimit != "30000.00" || loaded.IKZECustomLimit != "16000.50" {
		t.Fatalf("loaded limits settings = %+v", loaded)
	}
	cleared, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
		UILanguage:         "en",
		IKZELimitMode:      IKZELimitModeStandard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.IKZELimitMode != IKZELimitModeStandard || cleared.IKECustomLimit != "" || cleared.IKZECustomLimit != "" {
		t.Fatalf("cleared limits settings = %+v", cleared)
	}
	for _, bad := range map[string]MarketDataSettingsUpdate{
		"negative": {MarketDataProvider: ProviderYfinance, ReportingCurrency: CurrencyPLN, IKECustomLimit: "-1"},
		"decimals": {MarketDataProvider: ProviderYfinance, ReportingCurrency: CurrencyPLN, IKZECustomLimit: "10.123"},
	} {
		if _, err := SaveMarketDataSettings(ctx, mgr.Queries(), bad); err == nil {
			t.Errorf("expected validation error for %+v", bad)
		}
	}
	if NormalizeIKZELimitMode(" JDG ") != IKZELimitModeJDG || NormalizeIKZELimitMode("bogus") != IKZELimitModeStandard {
		t.Error("ikze mode normalization mismatch")
	}
}

func TestLiveQuotesSettingsDefaultsSaveLoadAndValidation(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	defaults, err := LoadMarketDataSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if defaults.LiveQuotesEnabled || defaults.LiveQuotesIntervalMinutes != DefaultLiveQuotesIntervalMinutes || !defaults.MarketHoursOnly {
		t.Fatalf("live quote defaults = %+v", defaults)
	}
	saved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider:        ProviderYfinance,
		ReportingCurrency:         CurrencyPLN,
		UILanguage:                "en",
		LiveQuotesEnabled:         true,
		LiveQuotesIntervalMinutes: 15,
		MarketHoursOnly:           false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !saved.LiveQuotesEnabled || saved.LiveQuotesIntervalMinutes != 15 || saved.MarketHoursOnly {
		t.Fatalf("saved live quotes = %+v", saved)
	}
	loaded, err := LoadMarketDataSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, saved) {
		t.Fatalf("loaded = %+v, saved = %+v", loaded, saved)
	}
	for _, interval := range []int{-1, 2000} {
		if _, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
			MarketDataProvider:        ProviderYfinance,
			ReportingCurrency:         CurrencyPLN,
			LiveQuotesIntervalMinutes: interval,
		}); err == nil {
			t.Errorf("expected validation error for interval %d", interval)
		}
	}
	unset, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
	})
	if err != nil {
		t.Fatal(err)
	}
	if unset.LiveQuotesIntervalMinutes != DefaultLiveQuotesIntervalMinutes {
		t.Fatalf("zero interval should default: %+v", unset)
	}
}

func TestSettingsNormalizationAndValidation(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	_, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{MarketDataProvider: "bogus"})
	if err == nil {
		t.Fatal("expected provider validation error")
	}
	if NormalizeUILanguage(" PL ") != "pl" || NormalizeUILanguage("xx") != "en" || NormalizeUILanguage("") != "en" {
		t.Error("language normalization mismatch")
	}
	if NormalizeProviderMode("bogus") != DefaultMarketDataProvider {
		t.Error("provider normalization mismatch")
	}
	if NormalizeReportingCurrency("GBP") != "GBP" || NormalizeReportingCurrency("XXX") != "PLN" {
		t.Error("currency normalization mismatch")
	}
	for k, v := range map[string]string{
		KeyMarketDataProvider: "bogus",
		KeyReportingCurrency:  "ZZZ",
		KeyUILanguage:         "xx",
	} {
		if err := mgr.Queries().UpsertAppSetting(ctx, sqlcdb.UpsertAppSettingParams{Key: k, Value: v, UpdatedAt: utcNowISO()}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := LoadMarketDataSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if s.MarketDataProvider != DefaultMarketDataProvider || s.ReportingCurrency != "PLN" || s.UILanguage != "en" {
		t.Fatalf("garbage normalization = %+v", s)
	}
}

func TestUILanguageHelpers(t *testing.T) {
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "absent.db")
	lang, err := GetUILanguageForPath(ctx, missing)
	if err != nil || lang != "en" {
		t.Fatalf("missing-file language = %q err=%v", lang, err)
	}
	target := filepath.Join(t.TempDir(), "ui.db")
	uiMgr, err := Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = uiMgr.Close() }()
	saved, err := SaveUILanguage(ctx, uiMgr, "pl")
	if err != nil || saved != "pl" {
		t.Fatalf("save = %q err=%v", saved, err)
	}
	got, err := GetUILanguageForPath(ctx, target)
	if err != nil || got != "pl" {
		t.Fatalf("get = %q err=%v", got, err)
	}
	mgr, _ := newTestManager(t)
	saved, err = SaveUILanguage(ctx, mgr, "de")
	if err != nil || saved != "en" {
		t.Fatalf("normalized save = %q err=%v", saved, err)
	}
	current, err := GetUILanguage(ctx, mgr.Queries())
	if err != nil || current != "en" {
		t.Fatalf("current = %q err=%v", current, err)
	}
}

func dec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestTargetAllocationSettingsPersistence(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	initial, err := LoadTargetAllocationSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if initial.Configured {
		t.Fatalf("fresh database should not have configured targets: %+v", initial)
	}

	if _, err := SaveTargetAllocationSettings(ctx, mgr.Queries(), TargetAllocationUpdate{
		InvestmentsPct: dec("50"), BondsPct: dec("20"), CashPct: dec("20"),
	}); err == nil {
		t.Fatal("expected invalid target sum error")
	}

	if _, err := SaveTargetAllocationSettings(ctx, mgr.Queries(), TargetAllocationUpdate{
		InvestmentsPct: dec("-10"), BondsPct: dec("60"), CashPct: dec("50"),
	}); err == nil {
		t.Fatal("expected negative target error")
	}

	saved, err := SaveTargetAllocationSettings(ctx, mgr.Queries(), TargetAllocationUpdate{
		InvestmentsPct: dec("60"), BondsPct: dec("20"), CashPct: dec("20"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Configured || saved.InvestmentsPct.String() != "60" || saved.BondsPct.String() != "20" || saved.CashPct.String() != "20" {
		t.Fatalf("saved = %+v", saved)
	}
	loaded, err := LoadTargetAllocationSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Configured || !loaded.InvestmentsPct.Equal(dec("60")) || !loaded.BondsPct.Equal(dec("20")) || !loaded.CashPct.Equal(dec("20")) {
		t.Fatalf("loaded = %+v", loaded)
	}

	updated, err := SaveTargetAllocationSettings(ctx, mgr.Queries(), TargetAllocationUpdate{
		InvestmentsPct: dec("33.33"), BondsPct: dec("33.33"), CashPct: dec("33.34"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Valid() {
		t.Fatalf("updated settings invalid: %+v", updated)
	}
	loaded, err = LoadTargetAllocationSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Configured || !loaded.InvestmentsPct.Equal(dec("33.33")) || !loaded.CashPct.Equal(dec("33.34")) {
		t.Fatalf("loaded updated = %+v", loaded)
	}

	if err := mgr.Queries().UpsertAppSetting(ctx, sqlcdb.UpsertAppSettingParams{
		Key: KeyCashPct, Value: "50", UpdatedAt: utcNowISO(),
	}); err != nil {
		t.Fatal(err)
	}
	corrupt, err := LoadTargetAllocationSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if corrupt.Configured {
		t.Fatalf("invalid stored sum should load as unconfigured: %+v", corrupt)
	}
}

func TestEnabledBenchmarksSettingsDefaultsSaveLoadAndValidation(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	defaultConfigs := defaultBenchmarkConfigs()
	keys, err := LoadEnabledBenchmarks(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(keys, defaultConfigs) {
		t.Fatalf("default configs = %v want %v", keys, defaultConfigs)
	}

	saved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
		EnabledBenchmarks: []BenchmarkConfig{
			{Key: "nikkei225", Symbol: "^N225", Label: "Nikkei 225 (Japan)", Currency: "JPY"},
			{Key: "wig20", Symbol: "ETFBW20TR.WA", Label: "WIG20 (Warsaw)", Currency: "PLN"},
			{Key: "nikkei225", Symbol: "^N225", Label: "Nikkei 225 (Japan)", Currency: "JPY"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCustom := []BenchmarkConfig{
		{Key: "nikkei225", Symbol: "^N225", Label: "Nikkei 225 (Japan)", Currency: "JPY"},
		{Key: "wig20", Symbol: "ETFBW20TR.WA", Label: "WIG20 (Warsaw)", Currency: "PLN"},
	}
	if !reflect.DeepEqual(saved.EnabledBenchmarks, wantCustom) {
		t.Fatalf("saved benchmarks = %v want %v", saved.EnabledBenchmarks, wantCustom)
	}

	preserved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyEUR,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(preserved.EnabledBenchmarks, wantCustom) {
		t.Fatalf("nil update did not preserve benchmarks: %v want %v", preserved.EnabledBenchmarks, wantCustom)
	}

	cleared, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
		EnabledBenchmarks:  []BenchmarkConfig{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(cleared.EnabledBenchmarks) != 0 {
		t.Fatalf("cleared benchmarks = %v want empty", cleared.EnabledBenchmarks)
	}
	loadedEmpty, err := LoadEnabledBenchmarks(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedEmpty) != 0 {
		t.Fatalf("LoadEnabledBenchmarks after clear = %v want empty", loadedEmpty)
	}

	if _, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
		EnabledBenchmarks: []BenchmarkConfig{
			{Key: "vwce-de", Symbol: "VWCE.DE", Label: "VWCE", Currency: "EUR"},
		},
	}); err != nil {
		t.Fatalf("expected arbitrary symbol to be accepted, got %v", err)
	}

	if _, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
		EnabledBenchmarks: []BenchmarkConfig{
			{Key: "bad", Symbol: "-BAD", Label: "bad", Currency: ""},
		},
	}); err == nil {
		t.Fatalf("expected leading-dash symbol to be rejected")
	}

	if err := mgr.Queries().UpsertAppSetting(ctx, sqlcdb.UpsertAppSettingParams{
		Key: KeyEnabledBenchmarks, Value: "not-json", UpdatedAt: utcNowISO(),
	}); err != nil {
		t.Fatal(err)
	}
	fallback, err := LoadEnabledBenchmarks(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fallback, defaultConfigs) {
		t.Fatalf("corrupt json fallback = %v want %v", fallback, defaultConfigs)
	}
}

func TestBenchmarkConfigLegacyMigration(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	if err := mgr.Queries().UpsertAppSetting(ctx, sqlcdb.UpsertAppSettingParams{
		Key:       KeyEnabledBenchmarks,
		Value:     `["wig20","sp500"]`,
		UpdatedAt: utcNowISO(),
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadEnabledBenchmarks(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	want := []BenchmarkConfig{
		{Key: "wig20", Symbol: "ETFBW20TR.WA", Label: "WIG20 (Warsaw)", Currency: "PLN"},
		{Key: "sp500", Symbol: "^GSPC", Label: "S&P 500 (US)", Currency: "USD"},
	}
	if !reflect.DeepEqual(loaded, want) {
		t.Fatalf("legacy migration = %v want %v", loaded, want)
	}

	saved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		ReportingCurrency:  CurrencyPLN,
		EnabledBenchmarks:  loaded,
	})
	if err != nil {
		t.Fatal(err)
	}
	roundTrip, err := LoadEnabledBenchmarks(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(roundTrip, saved.EnabledBenchmarks) {
		t.Fatalf("round trip = %v want %v", roundTrip, saved.EnabledBenchmarks)
	}
}
