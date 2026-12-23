package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

const (
	ProviderYfinanceWithStooqFallback = "yfinance_with_stooq_fallback"
	ProviderYfinance                  = "yfinance"
	ProviderStooqWithYfinanceFallback = "stooq_with_yfinance_fallback"
	ProviderStooq                     = "stooq"
)

const (
	CurrencyPLN = "PLN"
	CurrencyUSD = "USD"
	CurrencyEUR = "EUR"
	CurrencyGBP = "GBP"
)

const (
	UILanguageEN = "en"
	UILanguagePL = "pl"
)

const (
	IKZELimitModeStandard = "standard"
	IKZELimitModeJDG      = "jdg"
)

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
	KeyCustomImportProfiles      = "custom_import_profiles"
)

var (
	ValidProviderModes       = []string{ProviderYfinanceWithStooqFallback, ProviderYfinance, ProviderStooqWithYfinanceFallback, ProviderStooq}
	ValidReportingCurrencies = []string{CurrencyPLN, CurrencyUSD, CurrencyEUR, CurrencyGBP}
	ValidUILanguages         = []string{UILanguageEN, UILanguagePL}
	ValidIKZELimitModes      = []string{IKZELimitModeStandard, IKZELimitModeJDG}
	ValidLiveQuotesIntervals = []int{5, 15, 30, 60}
)

func utcNowISO() string {
	return timeutil.UTCNowISO(time.Time{})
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

func NormalizeUILanguage(raw string) string {
	if strings.ToLower(strings.TrimSpace(raw)) == UILanguagePL {
		return UILanguagePL
	}
	return DefaultUILanguage
}

func GetUILanguage(ctx context.Context, q *sqlcdb.Queries) (string, error) {
	row, err := q.GetAppSetting(ctx, KeyUILanguage)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || sqlutil.IsNoSuchTable(err) {
			return DefaultUILanguage, nil
		}
		return "", fmt.Errorf("get ui_language: %w", err)
	}
	return NormalizeUILanguage(row.Value), nil
}

func SaveUILanguage(ctx context.Context, mgr *DBManager, lang string) (string, error) {
	normalized := NormalizeUILanguage(lang)
	var needsSchema bool
	err := mgr.WithQueries(func(q *sqlcdb.Queries) error {
		_, err := q.GetAppSetting(ctx, KeyUILanguage)
		if err != nil && sqlutil.IsNoSuchTable(err) {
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
