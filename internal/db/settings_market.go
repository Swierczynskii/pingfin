package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"pingfin/internal/benchmarks"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

const MaxBenchmarks = 20

var benchmarkSymbolRe = regexp.MustCompile(`^[A-Za-z0-9^.=_-]{1,32}$`)

type BenchmarkConfig struct {
	Key      string `json:"key"`
	Symbol   string `json:"symbol"`
	Label    string `json:"label"`
	Currency string `json:"currency"`
}

type MarketDataSettings struct {
	MarketDataProvider        string
	ReportingCurrency         string
	UILanguage                string
	IKZELimitMode             string
	IKECustomLimit            string
	IKZECustomLimit           string
	LiveQuotesEnabled         bool
	LiveQuotesIntervalMinutes int
	MarketHoursOnly           bool
	EnabledBenchmarks         []BenchmarkConfig
}

func DefaultMarketDataSettings() MarketDataSettings {
	return MarketDataSettings{
		MarketDataProvider:        DefaultMarketDataProvider,
		ReportingCurrency:         DefaultReportingCurrency,
		UILanguage:                DefaultUILanguage,
		IKZELimitMode:             DefaultIKZELimitMode,
		LiveQuotesEnabled:         DefaultLiveQuotesEnabled,
		LiveQuotesIntervalMinutes: DefaultLiveQuotesIntervalMinutes,
		MarketHoursOnly:           DefaultMarketHoursOnly,
		EnabledBenchmarks:         defaultBenchmarkConfigs(),
	}
}

type MarketDataSettingsUpdate struct {
	MarketDataProvider        string
	ReportingCurrency         string
	UILanguage                string
	IKZELimitMode             string
	IKECustomLimit            string
	IKZECustomLimit           string
	LiveQuotesEnabled         bool
	LiveQuotesIntervalMinutes int
	MarketHoursOnly           bool
	EnabledBenchmarks         []BenchmarkConfig
}

func (u *MarketDataSettingsUpdate) Validate() error {
	if u.MarketDataProvider == "" {
		u.MarketDataProvider = DefaultMarketDataProvider
	}
	if !slices.Contains(ValidProviderModes, u.MarketDataProvider) {
		return fmt.Errorf("invalid market_data_provider %q", u.MarketDataProvider)
	}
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
	if u.EnabledBenchmarks != nil {
		normalized, err := normalizeBenchmarkConfigs(u.EnabledBenchmarks)
		if err != nil {
			return err
		}
		u.EnabledBenchmarks = normalized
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

func NormalizeProviderMode(raw string) string {
	switch raw {
	case ProviderYfinance:
		return ProviderYfinance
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

func defaultBenchmarkConfigs() []BenchmarkConfig {
	keys := benchmarks.DefaultKeys()
	configs := make([]BenchmarkConfig, 0, len(keys))
	for _, key := range keys {
		configs = append(configs, migrateBenchmarkKey(key))
	}
	return configs
}

func migrateBenchmarkKey(key string) BenchmarkConfig {
	if def, ok := benchmarks.ByKey(key); ok {
		return BenchmarkConfig{
			Key:      def.Key,
			Symbol:   def.YFinanceSymbol,
			Label:    def.FallbackEN,
			Currency: def.Currency,
		}
	}
	normalized := strings.ToLower(strings.TrimSpace(key))
	return BenchmarkConfig{
		Key:      normalized,
		Symbol:   strings.TrimSpace(key),
		Label:    strings.TrimSpace(key),
		Currency: "",
	}
}

func normalizeBenchmarkConfig(cfg BenchmarkConfig) BenchmarkConfig {
	cfg.Symbol = strings.TrimSpace(cfg.Symbol)
	cfg.Label = strings.TrimSpace(cfg.Label)
	cfg.Currency = strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if cfg.Key == "" {
		cfg.Key = strings.ToLower(cfg.Symbol)
	} else {
		cfg.Key = strings.TrimSpace(cfg.Key)
	}
	return cfg
}

func normalizeBenchmarkConfigs(configs []BenchmarkConfig) ([]BenchmarkConfig, error) {
	if len(configs) > MaxBenchmarks {
		return nil, fmt.Errorf("maximum of %d benchmarks allowed", MaxBenchmarks)
	}
	seen := make(map[string]bool, len(configs))
	out := make([]BenchmarkConfig, 0, len(configs))
	for _, raw := range configs {
		cfg := normalizeBenchmarkConfig(raw)
		if cfg.Symbol == "" {
			return nil, fmt.Errorf("benchmark symbol is required")
		}
		if !benchmarkSymbolRe.MatchString(cfg.Symbol) {
			return nil, fmt.Errorf("invalid benchmark symbol %q", cfg.Symbol)
		}
		if strings.HasPrefix(cfg.Symbol, "-") {
			return nil, fmt.Errorf("benchmark symbol %q must not start with '-'", cfg.Symbol)
		}
		if strings.ContainsAny(cfg.Symbol, ", ") {
			return nil, fmt.Errorf("benchmark symbol %q must not contain commas or spaces", cfg.Symbol)
		}
		if cfg.Currency != "" && !money.IsValidCurrency(cfg.Currency) {
			return nil, fmt.Errorf("invalid benchmark currency %q", cfg.Currency)
		}
		lower := strings.ToLower(cfg.Symbol)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, cfg)
	}
	return out, nil
}

func BenchmarkSymbolValid(symbol string) bool {
	trimmed := strings.TrimSpace(symbol)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, ", ") {
		return false
	}
	return benchmarkSymbolRe.MatchString(trimmed)
}

func parseBenchmarkConfigs(raw string, present bool) []BenchmarkConfig {
	if !present {
		return defaultBenchmarkConfigs()
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultBenchmarkConfigs()
	}
	var legacy []string
	if err := json.Unmarshal([]byte(trimmed), &legacy); err == nil {
		configs := make([]BenchmarkConfig, 0, len(legacy))
		for _, key := range legacy {
			configs = append(configs, migrateBenchmarkKey(key))
		}
		normalized, err := normalizeBenchmarkConfigs(configs)
		if err != nil {
			return defaultBenchmarkConfigs()
		}
		return normalized
	}
	var unified []BenchmarkConfig
	if err := json.Unmarshal([]byte(trimmed), &unified); err != nil {
		return defaultBenchmarkConfigs()
	}
	normalized, err := normalizeBenchmarkConfigs(unified)
	if err != nil {
		return defaultBenchmarkConfigs()
	}
	return normalized
}

func LoadEnabledBenchmarks(ctx context.Context, q *sqlcdb.Queries) ([]BenchmarkConfig, error) {
	row, err := q.GetAppSetting(ctx, KeyEnabledBenchmarks)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || sqlutil.IsNoSuchTable(err) {
			return defaultBenchmarkConfigs(), nil
		}
		return nil, fmt.Errorf("load enabled_benchmarks: %w", err)
	}
	return parseBenchmarkConfigs(row.Value, true), nil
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
	liveQuotesEnabled := parseSettingBool(raw[KeyLiveQuotesEnabled], DefaultLiveQuotesEnabled, raw[KeyLiveQuotesEnabled] != "")
	liveQuotesInterval := DefaultLiveQuotesIntervalMinutes
	if v, ok := raw[KeyLiveQuotesIntervalMinutes]; ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && parsed >= 1 && parsed <= 1440 {
			liveQuotesInterval = parsed
		}
	}
	marketHoursOnly := parseSettingBool(raw[KeyMarketHoursOnly], DefaultMarketHoursOnly, raw[KeyMarketHoursOnly] != "")
	rawBenchmarks, hasBenchmarks := raw[KeyEnabledBenchmarks]
	return MarketDataSettings{
		MarketDataProvider:        provider,
		ReportingCurrency:         NormalizeReportingCurrency(strings.ToUpper(strings.TrimSpace(get(KeyReportingCurrency, DefaultReportingCurrency)))),
		UILanguage:                NormalizeUILanguage(raw[KeyUILanguage]),
		IKZELimitMode:             NormalizeIKZELimitMode(get(KeyIKZELimitMode, DefaultIKZELimitMode)),
		IKECustomLimit:            normalizeCustomLimitSetting(get(KeyIKECustomLimit, "")),
		IKZECustomLimit:           normalizeCustomLimitSetting(get(KeyIKZECustomLimit, "")),
		LiveQuotesEnabled:         liveQuotesEnabled,
		LiveQuotesIntervalMinutes: liveQuotesInterval,
		MarketHoursOnly:           marketHoursOnly,
		EnabledBenchmarks:         parseBenchmarkConfigs(rawBenchmarks, hasBenchmarks),
	}, nil
}

func SaveMarketDataSettings(ctx context.Context, q *sqlcdb.Queries, update MarketDataSettingsUpdate) (MarketDataSettings, error) {
	if err := update.Validate(); err != nil {
		return MarketDataSettings{}, err
	}
	now := utcNowISO()
	for _, kv := range []struct{ k, v string }{
		{KeyMarketDataProvider, update.MarketDataProvider},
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
	if update.EnabledBenchmarks != nil {
		encoded, err := json.Marshal(update.EnabledBenchmarks)
		if err != nil {
			return MarketDataSettings{}, fmt.Errorf("encode enabled_benchmarks: %w", err)
		}
		if err := upsertSetting(ctx, q, KeyEnabledBenchmarks, string(encoded), false, now); err != nil {
			return MarketDataSettings{}, fmt.Errorf("save setting %q: %w", KeyEnabledBenchmarks, err)
		}
	}
	return LoadMarketDataSettings(ctx, q)
}
