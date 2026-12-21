package etl

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

const (
	MicrosScale    = int64(money.ScaleMicros)
	RatioE6Scale   = int64(money.ScaleE6)
	dateTimeLayout = "2006-01-02T15:04:05Z"
)

// MarketDataSource identifies the provider that produced a record.
type MarketDataSource string

// Provider sources.
const (
	SourceYFinance MarketDataSource = "YFINANCE"
	SourceStooq    MarketDataSource = "STOOQ"
)

// PreferredProvider is the per-instrument provider preference.
type PreferredProvider string

// Provider preferences.
const (
	PreferredAuto     PreferredProvider = "AUTO"
	PreferredYFinance PreferredProvider = "YFINANCE"
	PreferredStooq    PreferredProvider = "STOOQ"
	PreferredManual   PreferredProvider = "MANUAL"
)

// MarketInstrument is the instrument metadata providers need.
type MarketInstrument struct {
	ID                int64             `json:"id"`
	ExchangeMIC       string            `json:"exchange_mic"`
	Ticker            string            `json:"ticker"`
	Name              string            `json:"name"`
	Currency          string            `json:"currency"`
	ISIN              string            `json:"isin,omitempty"`
	AssetClass        string            `json:"asset_class"`
	YfinanceSymbol    string            `json:"yfinance_symbol,omitempty"`
	StooqSymbol       string            `json:"stooq_symbol,omitempty"`
	PreferredProvider PreferredProvider `json:"preferred_provider"`
}

// MarketInstrumentFromRow converts a sqlc Instrument row.
func MarketInstrumentFromRow(row sqlcdb.Instrument) MarketInstrument {
	pref := PreferredProvider(strings.ToUpper(strings.TrimSpace(row.PreferredProvider)))
	if pref == "" {
		pref = PreferredAuto
	}
	asset := row.AssetClass
	if strings.TrimSpace(asset) == "" {
		asset = "EQUITY"
	}
	return MarketInstrument{
		ID:                row.ID,
		ExchangeMIC:       row.ExchangeMic,
		Ticker:            row.Ticker,
		Name:              row.Name,
		Currency:          row.Currency,
		ISIN:              nullStringValue(row.Isin),
		AssetClass:        asset,
		YfinanceSymbol:    nullStringValue(row.YfinanceSymbol),
		StooqSymbol:       nullStringValue(row.StooqSymbol),
		PreferredProvider: pref,
	}
}

func nullStringValue(v sql.NullString) string {
	if v.Valid {
		return v.String
	}
	return ""
}

// PriceBar is a normalized EOD OHLCV bar matching market_prices.
type PriceBar struct {
	PriceDate   string           `json:"price_date"`
	OpenMicros  *int64           `json:"open_micros,omitempty"`
	HighMicros  *int64           `json:"high_micros,omitempty"`
	LowMicros   *int64           `json:"low_micros,omitempty"`
	CloseMicros int64            `json:"close_micros"`
	Volume      *int64           `json:"volume,omitempty"`
	Currency    string           `json:"currency"`
	Source      MarketDataSource `json:"source"`
}

// DividendEvent is a normalized cash dividend matching market_dividends.
type DividendEvent struct {
	ExDate       string           `json:"ex_date"`
	AmountMicros int64            `json:"amount_micros"`
	Currency     string           `json:"currency"`
	Source       MarketDataSource `json:"source"`
}

// SplitEvent is a normalized stock split matching market_splits.
type SplitEvent struct {
	SplitDate string           `json:"split_date"`
	RatioE6   int64            `json:"ratio_e6"`
	Source    MarketDataSource `json:"source"`
}

// ProviderFetchResult bundles prices and corporate actions from a provider.
type ProviderFetchResult struct {
	Prices         []PriceBar      `json:"prices"`
	Dividends      []DividendEvent `json:"dividends"`
	Splits         []SplitEvent    `json:"splits"`
	ResolvedSymbol *string         `json:"resolved_symbol,omitempty"`
}

// IsEmpty reports whether no prices, dividends, or splits were returned.
func (r ProviderFetchResult) IsEmpty() bool {
	return len(r.Prices) == 0 && len(r.Dividends) == 0 && len(r.Splits) == 0
}

// MarketProvider is the common interface implemented by market providers.
type MarketProvider interface {
	Fetch(ctx context.Context, instrument MarketInstrument, startDate, endDate string) (ProviderFetchResult, error)
}

// ParseDecimalValue converts a numeric/string value to a finite decimal,
// mirroring parse_decimal (None for missing/NaN/bool/null markers).
func ParseDecimalValue(value any) (decimal.Decimal, bool) {
	switch v := value.(type) {
	case nil:
		return decimal.Zero, false
	case bool:
		return decimal.Zero, false
	case decimal.Decimal:
		return v, true
	case json.Number:
		d, err := decimal.NewFromString(v.String())
		if err != nil {
			return decimal.Zero, false
		}
		return d, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return decimal.Zero, false
		}
		d, err := decimal.NewFromString(strconv.FormatFloat(v, 'f', -1, 64))
		if err != nil {
			return decimal.Zero, false
		}
		return d, true
	case float32:
		return ParseDecimalValue(float64(v))
	case int:
		return decimal.NewFromInt(int64(v)), true
	case int64:
		return decimal.NewFromInt(v), true
	case int32:
		return decimal.NewFromInt(int64(v)), true
	case uint64:
		return decimal.NewFromInt(int64(v)), true
	case string:
		text := strings.TrimSpace(v)
		lower := strings.ToLower(text)
		if text == "" || lower == "nan" || lower == "null" || lower == "none" || lower == "-" || lower == "n/a" {
			return decimal.Zero, false
		}
		d, err := decimal.NewFromString(text)
		if err != nil {
			return decimal.Zero, false
		}
		return d, true
	default:
		return decimal.Zero, false
	}
}

func DecimalToScaledInt(d decimal.Decimal, scale int64, allowZero bool) (int64, bool) {
	scaled := money.DecimalToScaledInt(d, scale)
	if allowZero {
		if scaled < 0 {
			return 0, false
		}
	} else if scaled <= 0 {
		return 0, false
	}
	return scaled, true
}

// ScaleDecimalToMicros is DecimalToScaledInt at the micros scale.
func ScaleDecimalToMicros(d decimal.Decimal, allowZero bool) (int64, bool) {
	return DecimalToScaledInt(d, MicrosScale, allowZero)
}

// ParseOptionalVolume parses an optional non-negative volume.
func ParseOptionalVolume(value any) *int64 {
	dec, ok := ParseDecimalValue(value)
	if !ok {
		return nil
	}
	vol := dec.Round(0).IntPart()
	if vol < 0 {
		return nil
	}
	return &vol
}

func dateInRange(isoDate, startDate, endDate string) bool {
	if startDate == "" && endDate == "" {
		return true
	}
	d, err := parseDate(isoDate)
	if err != nil {
		return true
	}
	if startDate != "" {
		if s, err := parseDate(startDate); err == nil && d.Before(s) {
			return false
		}
	}
	if endDate != "" {
		if e, err := parseDate(endDate); err == nil && d.After(e) {
			return false
		}
	}
	return true
}

// extractISODate mirrors _extract_iso_date for string/date-like values.
func extractISODate(raw any) (string, bool) {
	switch v := raw.(type) {
	case string:
		cleaned := strings.TrimSpace(v)
		if len(cleaned) > 10 {
			cleaned = cleaned[:10]
		}
		if _, err := parseDate(cleaned); err != nil {
			return "", false
		}
		return cleaned, true
	case time.Time:
		return formatDate(v), true
	default:
		return "", false
	}
}
