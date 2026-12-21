package etl

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

const (
	MicrosScale  = int64(money.ScaleMicros)
	RatioE6Scale = int64(money.ScaleE6)
)

type MarketDataSource string

const (
	SourceYFinance MarketDataSource = "YFINANCE"
	SourceStooq    MarketDataSource = "STOOQ"
)

type PreferredProvider string

const (
	PreferredAuto     PreferredProvider = "AUTO"
	PreferredYFinance PreferredProvider = "YFINANCE"
	PreferredStooq    PreferredProvider = "STOOQ"
	PreferredManual   PreferredProvider = "MANUAL"
)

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

type DividendEvent struct {
	ExDate       string           `json:"ex_date"`
	AmountMicros int64            `json:"amount_micros"`
	Currency     string           `json:"currency"`
	Source       MarketDataSource `json:"source"`
}

type SplitEvent struct {
	SplitDate string           `json:"split_date"`
	RatioE6   int64            `json:"ratio_e6"`
	Source    MarketDataSource `json:"source"`
}

type ProviderFetchResult struct {
	Prices         []PriceBar      `json:"prices"`
	Dividends      []DividendEvent `json:"dividends"`
	Splits         []SplitEvent    `json:"splits"`
	ResolvedSymbol *string         `json:"resolved_symbol,omitempty"`
}

func (r ProviderFetchResult) IsEmpty() bool {
	return len(r.Prices) == 0 && len(r.Dividends) == 0 && len(r.Splits) == 0
}

type MarketProvider interface {
	Fetch(ctx context.Context, instrument MarketInstrument, startDate, endDate string) (ProviderFetchResult, error)
}

func ParseDecimalValue(value any) (decimal.Decimal, bool) {
	switch v := value.(type) {
	case nil, bool:
		return decimal.Zero, false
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
		return money.ParseDecimalAny(value)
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

func ScaleDecimalToMicros(d decimal.Decimal, allowZero bool) (int64, bool) {
	return DecimalToScaledInt(d, MicrosScale, allowZero)
}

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
		return timeutil.FormatISODate(v), true
	default:
		return "", false
	}
}
