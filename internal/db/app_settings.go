package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

// Market data / UI settings persisted in app_settings. Mirrors
// the Python prototype's db/app_settings.py verbatim (keys, defaults, normalization).

// Provider modes (market_data_provider).
const (
	ProviderYfinanceWithStooqFallback = "yfinance_with_stooq_fallback"
	ProviderYfinance                  = "yfinance"
	ProviderStooqWithYfinanceFallback = "stooq_with_yfinance_fallback"
	ProviderStooq                     = "stooq"
)

// Reporting currencies.
const (
	CurrencyPLN = "PLN"
	CurrencyUSD = "USD"
	CurrencyEUR = "EUR"
	CurrencyGBP = "GBP"
)

// UI languages.
const (
	UILanguageEN = "en"
	UILanguagePL = "pl"
)

const (
	IKZELimitModeStandard = "standard"
	IKZELimitModeJDG      = "jdg"
)

// Defaults (app_settings.py).
const (
	DefaultMarketDataProvider        = ProviderYfinance
	DefaultStooqBaseURL              = "https://stooq.com/q/d/l/?s={symbol}&i=d"
	DefaultReportingCurrency         = CurrencyPLN
	DefaultUILanguage                = UILanguageEN
	DefaultStooqEnabled              = false
	DefaultIKZELimitMode             = IKZELimitModeStandard
	DefaultLiveQuotesEnabled         = false
	DefaultLiveQuotesIntervalMinutes = 5
	DefaultMarketHoursOnly           = true
)

// app_settings keys.
const (
	KeyMarketDataProvider        = "market_data_provider"
	KeyStooqEnabled              = "stooq_enabled"
	KeyStooqBaseURL              = "stooq_base_url"
	KeyStooqAPIKey               = "stooq_api_key"
	KeyReportingCurrency         = "reporting_currency"
	KeyUILanguage                = "ui_language"
	KeyIKZELimitMode             = "ikze_limit_mode"
	KeyIKECustomLimit            = "ike_custom_limit_pln"
	KeyIKZECustomLimit           = "ikze_custom_limit_pln"
	KeyInvestmentsPct            = "investments_pct"
	KeyBondsPct                  = "bonds_pct"
	KeyCashPct                   = "cash_pct"
	KeyLiveQuotesEnabled         = "live_quotes_enabled"
	KeyLiveQuotesIntervalMinutes = "live_quotes_interval_minutes"
	KeyMarketHoursOnly           = "market_hours_only"
)

// Valid value sets (app_settings.py VALID_* tuples).
var (
	ValidProviderModes       = []string{ProviderYfinanceWithStooqFallback, ProviderYfinance, ProviderStooqWithYfinanceFallback, ProviderStooq}
	ValidReportingCurrencies = []string{CurrencyPLN, CurrencyUSD, CurrencyEUR, CurrencyGBP}
	ValidUILanguages         = []string{UILanguageEN, UILanguagePL}
	ValidIKZELimitModes      = []string{IKZELimitModeStandard, IKZELimitModeJDG}
	ValidLiveQuotesIntervals = []int{5, 15, 30, 60}
)

// MarketDataSettings is the loaded runtime settings snapshot.
type MarketDataSettings struct {
	MarketDataProvider        string
	StooqEnabled              bool
	StooqBaseURL              string
	StooqAPIKey               string
	ReportingCurrency         string
	UILanguage                string
	IKZELimitMode             string
	IKECustomLimit            string
	IKZECustomLimit           string
	LiveQuotesEnabled         bool
	LiveQuotesIntervalMinutes int
	MarketHoursOnly           bool
}

// HasStooqAPIKey reports whether a non-empty Stooq API key is stored.
func (s MarketDataSettings) HasStooqAPIKey() bool {
	return strings.TrimSpace(s.StooqAPIKey) != ""
}

// DefaultMarketDataSettings returns the settings with all defaults applied.
func DefaultMarketDataSettings() MarketDataSettings {
	return MarketDataSettings{
		MarketDataProvider:        DefaultMarketDataProvider,
		StooqEnabled:              DefaultStooqEnabled,
		StooqBaseURL:              DefaultStooqBaseURL,
		ReportingCurrency:         DefaultReportingCurrency,
		UILanguage:                DefaultUILanguage,
		IKZELimitMode:             DefaultIKZELimitMode,
		LiveQuotesEnabled:         DefaultLiveQuotesEnabled,
		LiveQuotesIntervalMinutes: DefaultLiveQuotesIntervalMinutes,
		MarketHoursOnly:           DefaultMarketHoursOnly,
	}
}

// MarketDataSettingsUpdate is the validated payload from the Settings UI.
// StooqAPIKey is nil to preserve the stored key; ClearStooqAPIKey deletes it.
type MarketDataSettingsUpdate struct {
	MarketDataProvider        string
	StooqEnabled              bool
	StooqBaseURL              string
	StooqAPIKey               *string
	ClearStooqAPIKey          bool
	ReportingCurrency         string
	UILanguage                string
	IKZELimitMode             string
	IKECustomLimit            string
	IKZECustomLimit           string
	LiveQuotesEnabled         bool
	LiveQuotesIntervalMinutes int
	MarketHoursOnly           bool
}

// Validate enforces the pydantic constraints of MarketDataSettingsUpdate:
// valid enum values, URL length <= 512, API key length <= 256.
func (u *MarketDataSettingsUpdate) Validate() error {
	if u.StooqBaseURL == "" {
		u.StooqBaseURL = DefaultStooqBaseURL
	}
	if _, err := ValidateHTTPURL(u.StooqBaseURL); err != nil {
		return err
	}
	if len(u.StooqBaseURL) > 512 {
		return fmt.Errorf("stooq_base_url must be at most 512 characters")
	}
	if u.StooqAPIKey != nil {
		cleaned := strings.TrimSpace(*u.StooqAPIKey)
		if cleaned == "" {
			u.StooqAPIKey = nil
		} else {
			if len(cleaned) > 256 {
				return fmt.Errorf("stooq_api_key must be at most 256 characters")
			}
			u.StooqAPIKey = &cleaned
		}
	}
	if u.MarketDataProvider == "" {
		u.MarketDataProvider = DefaultMarketDataProvider
	}
	if !slices.Contains(ValidProviderModes, u.MarketDataProvider) {
		return fmt.Errorf("invalid market_data_provider %q", u.MarketDataProvider)
	}
	// The provider strategy is the single source of truth for Stooq
	// enablement; stooq_enabled is still persisted for DB compatibility.
	u.StooqEnabled = ProviderUsesStooq(u.MarketDataProvider)
	if u.ReportingCurrency == "" {
		u.ReportingCurrency = DefaultReportingCurrency
	}
	if !slices.Contains(ValidReportingCurrencies, u.ReportingCurrency) {
		return fmt.Errorf("invalid reporting_currency %q", u.ReportingCurrency)
	}
	u.UILanguage = NormalizeUILanguage(u.UILanguage)
	u.IKZELimitMode = NormalizeIKZELimitMode(u.IKZELimitMode)
	if !slices.Contains(ValidIKZELimitModes, u.IKZELimitMode) {
		return fmt.Errorf("invalid ikze_limit_mode %q", u.IKZELimitMode)
	}
	ikeCustom, err := validateCustomLimit(u.IKECustomLimit, "ike_custom_limit")
	if err != nil {
		return err
	}
	u.IKECustomLimit = ikeCustom
	ikzeCustom, err := validateCustomLimit(u.IKZECustomLimit, "ikze_custom_limit")
	if err != nil {
		return err
	}
	u.IKZECustomLimit = ikzeCustom
	if u.LiveQuotesIntervalMinutes == 0 {
		u.LiveQuotesIntervalMinutes = DefaultLiveQuotesIntervalMinutes
	}
	if u.LiveQuotesIntervalMinutes < 1 || u.LiveQuotesIntervalMinutes > 1440 {
		return fmt.Errorf("live_quotes_interval_minutes must be between 1 and 1440")
	}
	return nil
}

func validateCustomLimit(raw, field string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", nil
	}
	value, err := ParseDecimalValue(cleaned, field, 2, false, true, nil)
	if err != nil {
		return "", err
	}
	return value.StringFixed(2), nil
}

// ValidateHTTPURL mirrors _validate_http_url.
func ValidateHTTPURL(value string) (string, error) {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return "", fmt.Errorf("Stooq endpoint URL must not be empty") //nolint:staticcheck // verbatim Python message parity
	}
	if !strings.HasPrefix(cleaned, "http://") && !strings.HasPrefix(cleaned, "https://") {
		return "", fmt.Errorf("Stooq endpoint URL must start with http:// or https://") //nolint:staticcheck // verbatim Python message parity
	}
	return cleaned, nil
}

// ProviderUsesStooq reports whether the provider strategy includes Stooq.
// The provider mode is the single source of truth for Stooq enablement;
// per-instrument overrides are handled separately by the ETL resolver.
func ProviderUsesStooq(mode string) bool {
	switch mode {
	case ProviderYfinanceWithStooqFallback, ProviderStooqWithYfinanceFallback, ProviderStooq:
		return true
	default:
		return false
	}
}

// NormalizeProviderMode mirrors _normalize_provider_mode (unknown -> default).
func NormalizeProviderMode(raw string) string {
	switch raw {
	case ProviderYfinance:
		return ProviderYfinance
	case ProviderYfinanceWithStooqFallback:
		return ProviderYfinanceWithStooqFallback
	case ProviderStooq:
		return ProviderStooq
	case ProviderStooqWithYfinanceFallback:
		return ProviderStooqWithYfinanceFallback
	default:
		return DefaultMarketDataProvider
	}
}

// NormalizeReportingCurrency mirrors _normalize_reporting_currency.
func NormalizeReportingCurrency(raw string) string {
	switch raw {
	case CurrencyUSD:
		return CurrencyUSD
	case CurrencyEUR:
		return CurrencyEUR
	case CurrencyGBP:
		return CurrencyGBP
	default:
		return DefaultReportingCurrency
	}
}

// NormalizeUILanguage mirrors normalize_ui_language.
func NormalizeUILanguage(raw string) string {
	if strings.ToLower(strings.TrimSpace(raw)) == UILanguagePL {
		return UILanguagePL
	}
	return DefaultUILanguage
}

func NormalizeIKZELimitMode(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), IKZELimitModeJDG) {
		return IKZELimitModeJDG
	}
	return DefaultIKZELimitMode
}

func normalizeCustomLimitSetting(raw string) string {
	cleaned, err := validateCustomLimit(raw, "custom_limit")
	if err != nil {
		return ""
	}
	return cleaned
}

func utcNowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}

func isNoSuchTable(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}

// LoadMarketDataSettings reads settings from app_settings, falling back to
// defaults (including when the table does not exist yet).
func LoadMarketDataSettings(ctx context.Context, q *sqlcdb.Queries) (MarketDataSettings, error) {
	rows, err := q.ListMarketDataSettings(ctx)
	if err != nil {
		if isNoSuchTable(err) {
			return DefaultMarketDataSettings(), nil
		}
		return MarketDataSettings{}, fmt.Errorf("load market data settings: %w", err)
	}
	raw := map[string]string{}
	for _, r := range rows {
		raw[r.Key] = r.Value
	}
	get := func(key, def string) string {
		if v, ok := raw[key]; ok {
			return v
		}
		return def
	}
	provider := NormalizeProviderMode(strings.TrimSpace(get(KeyMarketDataProvider, DefaultMarketDataProvider)))
	rawURL := strings.TrimSpace(get(KeyStooqBaseURL, DefaultStooqBaseURL))
	stooqURL := DefaultStooqBaseURL
	if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		stooqURL = rawURL
	}
	apiKey := strings.TrimSpace(get(KeyStooqAPIKey, ""))
	liveQuotesEnabled := parseSettingBool(raw[KeyLiveQuotesEnabled], DefaultLiveQuotesEnabled, raw[KeyLiveQuotesEnabled] != "")
	liveQuotesInterval := DefaultLiveQuotesIntervalMinutes
	if v, ok := raw[KeyLiveQuotesIntervalMinutes]; ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && parsed >= 1 && parsed <= 1440 {
			liveQuotesInterval = parsed
		}
	}
	marketHoursOnly := parseSettingBool(raw[KeyMarketHoursOnly], DefaultMarketHoursOnly, raw[KeyMarketHoursOnly] != "")
	return MarketDataSettings{
		MarketDataProvider:        provider,
		StooqEnabled:              ProviderUsesStooq(provider),
		StooqBaseURL:              stooqURL,
		StooqAPIKey:               apiKey,
		ReportingCurrency:         NormalizeReportingCurrency(strings.ToUpper(strings.TrimSpace(get(KeyReportingCurrency, DefaultReportingCurrency)))),
		UILanguage:                NormalizeUILanguage(raw[KeyUILanguage]),
		IKZELimitMode:             NormalizeIKZELimitMode(get(KeyIKZELimitMode, DefaultIKZELimitMode)),
		IKECustomLimit:            normalizeCustomLimitSetting(get(KeyIKECustomLimit, "")),
		IKZECustomLimit:           normalizeCustomLimitSetting(get(KeyIKZECustomLimit, "")),
		LiveQuotesEnabled:         liveQuotesEnabled,
		LiveQuotesIntervalMinutes: liveQuotesInterval,
		MarketHoursOnly:           marketHoursOnly,
	}, nil
}

func parseSettingBool(raw string, fallback bool, present bool) bool {
	if !present {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off", "":
		return false
	}
	return fallback
}

func upsertSetting(ctx context.Context, q *sqlcdb.Queries, key, value string, isSecret bool, now string) error {
	secret := int64(0)
	if isSecret {
		secret = 1
	}
	return q.UpsertAppSetting(ctx, sqlcdb.UpsertAppSettingParams{
		Key: key, Value: value, IsSecret: secret, UpdatedAt: now,
	})
}

func boolTo10(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// SaveMarketDataSettings persists validated settings into app_settings and
// returns the reloaded snapshot. The API key is preserved unless a new key
// is supplied or ClearStooqAPIKey is set (is_secret=1 when stored).
func SaveMarketDataSettings(ctx context.Context, q *sqlcdb.Queries, update MarketDataSettingsUpdate) (MarketDataSettings, error) {
	if err := update.Validate(); err != nil {
		return MarketDataSettings{}, err
	}
	now := utcNowISO()
	for _, kv := range []struct{ k, v string }{
		{KeyMarketDataProvider, update.MarketDataProvider},
		{KeyStooqEnabled, boolTo10(update.StooqEnabled)},
		{KeyStooqBaseURL, update.StooqBaseURL},
		{KeyReportingCurrency, update.ReportingCurrency},
		{KeyUILanguage, update.UILanguage},
		{KeyIKZELimitMode, update.IKZELimitMode},
		{KeyIKECustomLimit, update.IKECustomLimit},
		{KeyIKZECustomLimit, update.IKZECustomLimit},
		{KeyLiveQuotesEnabled, boolTo10(update.LiveQuotesEnabled)},
		{KeyLiveQuotesIntervalMinutes, strconv.Itoa(update.LiveQuotesIntervalMinutes)},
		{KeyMarketHoursOnly, boolTo10(update.MarketHoursOnly)},
	} {
		if err := upsertSetting(ctx, q, kv.k, kv.v, false, now); err != nil {
			return MarketDataSettings{}, fmt.Errorf("save setting %q: %w", kv.k, err)
		}
	}
	if update.ClearStooqAPIKey {
		if err := q.DeleteAppSetting(ctx, KeyStooqAPIKey); err != nil {
			return MarketDataSettings{}, fmt.Errorf("clear stooq api key: %w", err)
		}
	} else if update.StooqAPIKey != nil {
		if err := upsertSetting(ctx, q, KeyStooqAPIKey, *update.StooqAPIKey, true, now); err != nil {
			return MarketDataSettings{}, fmt.Errorf("save stooq api key: %w", err)
		}
	}
	return LoadMarketDataSettings(ctx, q)
}

// GetUILanguage reads ui_language via queries, defaulting to "en".
func GetUILanguage(ctx context.Context, q *sqlcdb.Queries) (string, error) {
	row, err := q.GetAppSetting(ctx, KeyUILanguage)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || isNoSuchTable(err) {
			return DefaultUILanguage, nil
		}
		return "", fmt.Errorf("get ui_language: %w", err)
	}
	return NormalizeUILanguage(row.Value), nil
}

// SaveUILanguage persists ui_language via the manager, initializing the
// schema first if app_settings does not exist yet (app_settings.py parity).
func SaveUILanguage(ctx context.Context, mgr *DBManager, lang string) (string, error) {
	normalized := NormalizeUILanguage(lang)
	var needsSchema bool
	err := mgr.WithQueries(func(q *sqlcdb.Queries) error {
		_, err := q.GetAppSetting(ctx, KeyUILanguage)
		if err != nil && isNoSuchTable(err) {
			needsSchema = true
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if needsSchema {
		if _, err := ApplySchema(ctx, mgr.DB()); err != nil {
			return "", fmt.Errorf("initialize schema for ui_language: %w", err)
		}
	}
	err = mgr.WithQueries(func(q *sqlcdb.Queries) error {
		return upsertSetting(ctx, q, KeyUILanguage, normalized, false, utcNowISO())
	})
	if err != nil {
		return "", fmt.Errorf("save ui_language: %w", err)
	}
	mgr.SetCachedUILanguage(normalized)
	return normalized, nil
}

// GetUILanguageForPath mirrors get_ui_language(db_path): opens read-only,
// gracefully defaulting to "en" for missing files/tables.
func GetUILanguageForPath(ctx context.Context, dbPath string) (string, error) {
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return DefaultUILanguage, nil
		}
		return "", err
	}
	mgr, err := OpenReadOnly(dbPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = mgr.Close() }()
	return GetUILanguage(ctx, mgr.Queries())
}

type TargetAllocationSettings struct {
	InvestmentsPct decimal.Decimal
	BondsPct       decimal.Decimal
	CashPct        decimal.Decimal
	Configured     bool
}

func (s TargetAllocationSettings) Sum() decimal.Decimal {
	return s.InvestmentsPct.Add(s.BondsPct).Add(s.CashPct)
}

func (s TargetAllocationSettings) Valid() bool {
	if s.InvestmentsPct.IsNegative() || s.BondsPct.IsNegative() || s.CashPct.IsNegative() {
		return false
	}
	return s.Sum().Equal(decimal.NewFromInt(100))
}

func DefaultTargetAllocationSettings() TargetAllocationSettings {
	return TargetAllocationSettings{}
}

type TargetAllocationUpdate struct {
	InvestmentsPct decimal.Decimal
	BondsPct       decimal.Decimal
	CashPct        decimal.Decimal
}

func (u TargetAllocationUpdate) Sum() decimal.Decimal {
	return u.InvestmentsPct.Add(u.BondsPct).Add(u.CashPct)
}

func (u TargetAllocationUpdate) Validate() error {
	for _, v := range []struct {
		name  string
		value decimal.Decimal
	}{
		{"investments_pct", u.InvestmentsPct},
		{"bonds_pct", u.BondsPct},
		{"cash_pct", u.CashPct},
	} {
		if v.value.IsNegative() {
			return fmt.Errorf("%s must be non-negative", v.name)
		}
	}
	sum := u.Sum()
	if !sum.Equal(decimal.NewFromInt(100)) {
		return fmt.Errorf("target percentages must sum to 100%% (got %s%%)", sum.String())
	}
	return nil
}

func parseTargetPct(raw string) (decimal.Decimal, bool) {
	d, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}

func LoadTargetAllocationSettings(ctx context.Context, q *sqlcdb.Queries) (TargetAllocationSettings, error) {
	if q == nil {
		return DefaultTargetAllocationSettings(), nil
	}
	keys := []string{KeyInvestmentsPct, KeyBondsPct, KeyCashPct}
	values := make([]decimal.Decimal, 3)
	for i, key := range keys {
		row, err := q.GetAppSetting(ctx, key)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) || isNoSuchTable(err) {
				return DefaultTargetAllocationSettings(), nil
			}
			return TargetAllocationSettings{}, fmt.Errorf("load %s: %w", key, err)
		}
		d, ok := parseTargetPct(row.Value)
		if !ok {
			return DefaultTargetAllocationSettings(), nil
		}
		values[i] = d
	}
	settings := TargetAllocationSettings{
		InvestmentsPct: values[0],
		BondsPct:       values[1],
		CashPct:        values[2],
		Configured:     true,
	}
	if !settings.Valid() {
		return DefaultTargetAllocationSettings(), nil
	}
	return settings, nil
}

func SaveTargetAllocationSettings(ctx context.Context, q *sqlcdb.Queries, update TargetAllocationUpdate) (TargetAllocationSettings, error) {
	if err := update.Validate(); err != nil {
		return TargetAllocationSettings{}, err
	}
	now := utcNowISO()
	for _, kv := range []struct {
		k, v string
	}{
		{KeyInvestmentsPct, update.InvestmentsPct.String()},
		{KeyBondsPct, update.BondsPct.String()},
		{KeyCashPct, update.CashPct.String()},
	} {
		if err := upsertSetting(ctx, q, kv.k, kv.v, false, now); err != nil {
			return TargetAllocationSettings{}, fmt.Errorf("save setting %q: %w", kv.k, err)
		}
	}
	return TargetAllocationSettings{
		InvestmentsPct: update.InvestmentsPct,
		BondsPct:       update.BondsPct,
		CashPct:        update.CashPct,
		Configured:     true,
	}, nil
}
