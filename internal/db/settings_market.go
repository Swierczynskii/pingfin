package db

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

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

func (s MarketDataSettings) HasStooqAPIKey() bool {
	return strings.TrimSpace(s.StooqAPIKey) != ""
}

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

func ValidateHTTPURL(value string) (string, error) {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return "", fmt.Errorf("Stooq endpoint URL must not be empty") //nolint:staticcheck
	}
	if !strings.HasPrefix(cleaned, "http://") && !strings.HasPrefix(cleaned, "https://") {
		return "", fmt.Errorf("Stooq endpoint URL must start with http:// or https://") //nolint:staticcheck
	}
	return cleaned, nil
}

func ProviderUsesStooq(mode string) bool {
	switch mode {
	case ProviderYfinanceWithStooqFallback, ProviderStooqWithYfinanceFallback, ProviderStooq:
		return true
	default:
		return false
	}
}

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

func parseSettingBool(raw string, fallback bool, present bool) bool {
	if !present {
		return fallback
	}
	v, err := ParseBoolFlag(raw, false)
	if err != nil {
		return fallback
	}
	return v
}

func LoadMarketDataSettings(ctx context.Context, q *sqlcdb.Queries) (MarketDataSettings, error) {
	rows, err := q.ListMarketDataSettings(ctx)
	if err != nil {
		if sqlutil.IsNoSuchTable(err) {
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
