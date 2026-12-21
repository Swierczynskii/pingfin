package db

import (
	"context"
	"path/filepath"
	"strings"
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
	if s != DefaultMarketDataSettings() {
		t.Fatalf("got %+v want defaults %+v", s, DefaultMarketDataSettings())
	}
	if s.MarketDataProvider != ProviderYfinance || s.StooqEnabled {
		t.Fatalf("defaults should use yfinance without Stooq: %+v", s)
	}
	if s.HasStooqAPIKey() {
		t.Error("no api key expected")
	}
}

func TestSaveLoadPreserveAndClearAPIKey(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	key := "secret-key"
	saved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderStooq,
		StooqEnabled:       false,
		StooqBaseURL:       "https://stooq.example/q?i=d",
		StooqAPIKey:        &key,
		ReportingCurrency:  CurrencyEUR,
		UILanguage:         "pl",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.StooqAPIKey != "secret-key" || !saved.HasStooqAPIKey() || saved.MarketDataProvider != ProviderStooq || !saved.StooqEnabled || saved.ReportingCurrency != CurrencyEUR || saved.UILanguage != "pl" {
		t.Fatalf("saved = %+v", saved)
	}
	// stooq_enabled is derived from the provider strategy even when the
	// caller explicitly submits a contradictory value.
	enabledRow, err := mgr.Queries().GetAppSetting(ctx, KeyStooqEnabled)
	if err != nil {
		t.Fatal(err)
	}
	if enabledRow.Value != "1" {
		t.Errorf("stooq_enabled = %q, want 1", enabledRow.Value)
	}
	// Secret row carries is_secret=1.
	row, err := mgr.Queries().GetAppSetting(ctx, KeyStooqAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	if row.IsSecret != 1 {
		t.Errorf("is_secret = %d, want 1", row.IsSecret)
	}
	// Preserve: save without key keeps it.
	saved2, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		StooqEnabled:       true,
		StooqBaseURL:       DefaultStooqBaseURL,
		ReportingCurrency:  CurrencyUSD,
		UILanguage:         "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved2.StooqAPIKey != "secret-key" {
		t.Fatalf("key not preserved: %+v", saved2)
	}
	if saved2.StooqEnabled {
		t.Errorf("yfinance mode should derive StooqEnabled=false: %+v", saved2)
	}
	// Clear: key row deleted.
	saved3, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		StooqEnabled:       true,
		StooqBaseURL:       DefaultStooqBaseURL,
		ClearStooqAPIKey:   true,
		ReportingCurrency:  CurrencyPLN,
		UILanguage:         "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved3.StooqAPIKey != "" || saved3.HasStooqAPIKey() {
		t.Fatalf("key not cleared: %+v", saved3)
	}
}

func TestIKZELimitSettingsRoundTrip(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	saved, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderStooq,
		StooqBaseURL:       DefaultStooqBaseURL,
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
		MarketDataProvider: ProviderStooq,
		StooqBaseURL:       DefaultStooqBaseURL,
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
		"negative": {MarketDataProvider: ProviderStooq, StooqBaseURL: DefaultStooqBaseURL, ReportingCurrency: CurrencyPLN, IKECustomLimit: "-1"},
		"decimals": {MarketDataProvider: ProviderStooq, StooqBaseURL: DefaultStooqBaseURL, ReportingCurrency: CurrencyPLN, IKZECustomLimit: "10.123"},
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
		StooqBaseURL:              DefaultStooqBaseURL,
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
	if loaded != saved {
		t.Fatalf("loaded = %+v, saved = %+v", loaded, saved)
	}
	for _, interval := range []int{-1, 2000} {
		if _, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
			MarketDataProvider:        ProviderYfinance,
			StooqBaseURL:              DefaultStooqBaseURL,
			ReportingCurrency:         CurrencyPLN,
			LiveQuotesIntervalMinutes: interval,
		}); err == nil {
			t.Errorf("expected validation error for interval %d", interval)
		}
	}
	unset, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{
		MarketDataProvider: ProviderYfinance,
		StooqBaseURL:       DefaultStooqBaseURL,
		ReportingCurrency:  CurrencyPLN,
	})
	if err != nil {
		t.Fatal(err)
	}
	if unset.LiveQuotesIntervalMinutes != DefaultLiveQuotesIntervalMinutes {
		t.Fatalf("zero interval should default: %+v", unset)
	}
}

func TestProviderUsesStooq(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		ProviderYfinanceWithStooqFallback: true,
		ProviderStooqWithYfinanceFallback: true,
		ProviderStooq:                     true,
		ProviderYfinance:                  false,
		"":                                false,
		"bogus":                           false,
	}
	for mode, want := range cases {
		if got := ProviderUsesStooq(mode); got != want {
			t.Errorf("ProviderUsesStooq(%q) = %v, want %v", mode, got, want)
		}
	}
}

func TestLoadDerivesStooqEnabledFromProvider(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	cases := []struct {
		mode   string
		legacy string
		want   bool
	}{
		// Contradictory legacy rows heal on load.
		{ProviderStooq, "0", true},
		{ProviderYfinance, "1", false},
		{ProviderYfinanceWithStooqFallback, "0", true},
		{ProviderStooqWithYfinanceFallback, "0", true},
	}
	for _, c := range cases {
		for key, value := range map[string]string{
			KeyMarketDataProvider: c.mode,
			KeyStooqEnabled:       c.legacy,
		} {
			if err := mgr.Queries().UpsertAppSetting(ctx, sqlcdb.UpsertAppSettingParams{
				Key: key, Value: value, UpdatedAt: utcNowISO(),
			}); err != nil {
				t.Fatal(err)
			}
		}
		s, err := LoadMarketDataSettings(ctx, mgr.Queries())
		if err != nil {
			t.Fatal(err)
		}
		if s.MarketDataProvider != c.mode || s.StooqEnabled != c.want {
			t.Errorf("mode=%s legacy=%s -> %+v, want StooqEnabled=%v", c.mode, c.legacy, s, c.want)
		}
	}
}

func TestSettingsNormalizationAndValidation(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	// Invalid URL rejected.
	_, err := SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{StooqBaseURL: "ftp://x"})
	if err == nil || !strings.Contains(err.Error(), "http://") {
		t.Fatalf("expected URL validation error, got %v", err)
	}
	// Invalid provider rejected by Validate.
	_, err = SaveMarketDataSettings(ctx, mgr.Queries(), MarketDataSettingsUpdate{MarketDataProvider: "bogus", StooqBaseURL: DefaultStooqBaseURL})
	if err == nil {
		t.Fatal("expected provider validation error")
	}
	// Normalization helpers parity.
	if NormalizeUILanguage(" PL ") != "pl" || NormalizeUILanguage("xx") != "en" || NormalizeUILanguage("") != "en" {
		t.Error("language normalization mismatch")
	}
	if NormalizeProviderMode("bogus") != DefaultMarketDataProvider {
		t.Error("provider normalization mismatch")
	}
	if NormalizeReportingCurrency("GBP") != "GBP" || NormalizeReportingCurrency("XXX") != "PLN" {
		t.Error("currency normalization mismatch")
	}
	// Raw garbage in DB falls back to defaults on load.
	for k, v := range map[string]string{
		KeyMarketDataProvider: "bogus",
		KeyStooqBaseURL:       "not-a-url",
		KeyReportingCurrency:  "ZZZ",
		KeyUILanguage:         "xx",
		KeyStooqEnabled:       "banana",
	} {
		if err := mgr.Queries().UpsertAppSetting(ctx, sqlcdb.UpsertAppSettingParams{Key: k, Value: v, UpdatedAt: utcNowISO()}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := LoadMarketDataSettings(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if s.MarketDataProvider != DefaultMarketDataProvider || s.StooqBaseURL != DefaultStooqBaseURL || s.ReportingCurrency != "PLN" || s.UILanguage != "en" || s.StooqEnabled {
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
	// Save via a manager on a fresh path initializes schema.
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
	// Manager-based save normalizes garbage to en.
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
