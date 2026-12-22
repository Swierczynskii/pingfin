package imports

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

type CurrencyTransform struct {
	To      string `json:"to"`
	Divisor string `json:"divisor"`
}

type ProfileDetectSpec struct {
	RequiredHeaders []string `json:"required_headers"`
	OptionalHeaders []string `json:"optional_headers,omitempty"`
	SheetNames      []string `json:"sheet_names,omitempty"`
	FilenamePattern string   `json:"filename_pattern,omitempty"`
}

type ProfileColumnMap struct {
	TradeDate       []string `json:"trade_date"`
	Action          []string `json:"action,omitempty"`
	Ticker          []string `json:"ticker,omitempty"`
	InstrumentName  []string `json:"instrument_name,omitempty"`
	ISIN            []string `json:"isin,omitempty"`
	Exchange        []string `json:"exchange,omitempty"`
	AssetClass      []string `json:"asset_class,omitempty"`
	Quantity        []string `json:"quantity,omitempty"`
	UnitPrice       []string `json:"unit_price,omitempty"`
	GrossAmount     []string `json:"gross_amount,omitempty"`
	Fee             []string `json:"fee,omitempty"`
	Tax             []string `json:"tax,omitempty"`
	NetAmount       []string `json:"net_amount,omitempty"`
	Currency        []string `json:"currency,omitempty"`
	PriceCurrency   []string `json:"price_currency,omitempty"`
	FeeCurrency     []string `json:"fee_currency,omitempty"`
	Account         []string `json:"account,omitempty"`
	TaxWrapper      []string `json:"tax_wrapper,omitempty"`
	AccountCurrency []string `json:"account_currency,omitempty"`
	FXRate          []string `json:"fx_rate,omitempty"`
	ExternalID      []string `json:"external_id,omitempty"`
	Notes           []string `json:"notes,omitempty"`
}

func (m *ProfileColumnMap) UnmarshalJSON(data []byte) error {
	type alias ProfileColumnMap
	aux := struct {
		*alias
		Date          []string `json:"date,omitempty"`
		Name          []string `json:"name,omitempty"`
		Instrument    []string `json:"instrument,omitempty"`
		ExchangeMIC   []string `json:"exchange_mic,omitempty"`
		Amount        []string `json:"amount,omitempty"`
		SettlementCcy []string `json:"settlement_currency,omitempty"`
	}{alias: (*alias)(m)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if len(m.TradeDate) == 0 {
		m.TradeDate = aux.Date
	}
	if len(m.InstrumentName) == 0 {
		m.InstrumentName = firstNonEmptySlice(aux.Name, aux.Instrument)
	}
	if len(m.Exchange) == 0 {
		m.Exchange = aux.ExchangeMIC
	}
	if len(m.NetAmount) == 0 {
		m.NetAmount = aux.Amount
	}
	if len(m.Currency) == 0 {
		m.Currency = aux.SettlementCcy
	}
	return nil
}

func firstNonEmptySlice(vals ...[]string) []string {
	for _, v := range vals {
		if len(v) > 0 {
			return v
		}
	}
	return nil
}

type SkipRowRule struct {
	Exact    []string `json:"exact,omitempty"`
	Prefixes []string `json:"prefixes,omitempty"`
	Contains []string `json:"contains,omitempty"`
	Column   []string `json:"column,omitempty"`
}

func (r *SkipRowRule) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		r.Prefixes = []string{s}
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	readStrings := func(key string) ([]string, error) {
		msg, ok := raw[key]
		if !ok {
			return nil, nil
		}
		var arr []string
		if err := json.Unmarshal(msg, &arr); err == nil {
			return arr, nil
		}
		var one string
		if err := json.Unmarshal(msg, &one); err == nil {
			return []string{one}, nil
		}
		return nil, fmt.Errorf("invalid skip_rows field %q", key)
	}
	var err error
	if r.Exact, err = readStrings("exact"); err != nil {
		return err
	}
	if r.Prefixes, err = readStrings("prefixes"); err != nil {
		return err
	}
	if r.Contains, err = readStrings("contains"); err != nil {
		return err
	}
	if r.Column, err = readStrings("column"); err != nil {
		return err
	}
	for _, key := range []string{"prefix", "match"} {
		vals, err := readStrings(key)
		if err != nil {
			return err
		}
		if len(vals) > 0 {
			if key == "match" {
				r.Exact = append(r.Exact, vals...)
			} else {
				r.Prefixes = append(r.Prefixes, vals...)
			}
		}
	}
	return nil
}

type SignRuleSpec struct {
	InflowTxTypes  []string `json:"inflow_tx_types,omitempty"`
	OutflowTxTypes []string `json:"outflow_tx_types,omitempty"`
}

type BrokerProfile struct {
	ID                 string                       `json:"id"`
	Name               string                       `json:"name"`
	SourceSlug         string                       `json:"source_slug"`
	BrokerName         string                       `json:"broker_name"`
	DefaultAccountName string                       `json:"default_account_name,omitempty"`
	DefaultCurrency    string                       `json:"default_currency,omitempty"`
	DefaultExchangeMIC string                       `json:"default_exchange_mic,omitempty"`
	Format             string                       `json:"format"`
	SheetName          string                       `json:"sheet_name,omitempty"`
	Detect             ProfileDetectSpec            `json:"detect"`
	Columns            ProfileColumnMap             `json:"columns"`
	DateLayouts        []string                     `json:"date_layouts"`
	DecimalLocale      string                       `json:"decimal_locale"`
	ActionMap          map[string]string            `json:"action_map"`
	DefaultTxType      string                       `json:"default_tx_type,omitempty"`
	ExchangeMap        map[string]string            `json:"exchange_map,omitempty"`
	CurrencyTransforms map[string]CurrencyTransform `json:"currency_transforms,omitempty"`
	SkipRows           []SkipRowRule                `json:"skip_rows,omitempty"`
	SignRules          SignRuleSpec                 `json:"sign_rules,omitempty"`
}

var (
	profileIDRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_]*$`)
	sourceSlugRe    = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_]*$`)
	validTxTypeList = map[string]bool{
		"BUY": true, "SELL": true, "DIVIDEND": true, "DIVIDEND_REVERSAL": true,
		"FEE": true, "TAX": true, "DEPOSIT": true, "WITHDRAWAL": true,
		"FX_IN": true, "FX_OUT": true, "INTEREST": true, "ADJUSTMENT": true,
	}
)

func ValidateBrokerProfile(p BrokerProfile) error {
	if !profileIDRe.MatchString(p.ID) {
		return fmt.Errorf("invalid profile id %q", p.ID)
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("profile %q: name is required", p.ID)
	}
	if !sourceSlugRe.MatchString(p.SourceSlug) {
		return fmt.Errorf("profile %q: source_slug %q must be uppercase alphanumeric/underscore", p.ID, p.SourceSlug)
	}
	if strings.TrimSpace(p.BrokerName) == "" {
		return fmt.Errorf("profile %q: broker_name is required", p.ID)
	}
	if p.Format != FileFormatCSV && p.Format != FileFormatXLSX {
		return fmt.Errorf("profile %q: unsupported format %q", p.ID, p.Format)
	}
	if len(p.Columns.TradeDate) == 0 {
		return fmt.Errorf("profile %q: columns.trade_date is required", p.ID)
	}
	if len(p.Detect.RequiredHeaders) == 0 {
		return fmt.Errorf("profile %q: detect.required_headers is required", p.ID)
	}
	if len(p.DateLayouts) == 0 {
		return fmt.Errorf("profile %q: date_layouts is required", p.ID)
	}
	switch p.DecimalLocale {
	case "", "auto", "pl", "en":
	default:
		return fmt.Errorf("profile %q: unsupported decimal_locale %q", p.ID, p.DecimalLocale)
	}
	if p.DefaultTxType != "" && !validTxTypeList[strings.ToUpper(p.DefaultTxType)] {
		return fmt.Errorf("profile %q: invalid default_tx_type %q", p.ID, p.DefaultTxType)
	}
	if p.DefaultCurrency != "" {
		if _, err := money.NormalizeCurrency(p.DefaultCurrency); err != nil {
			return fmt.Errorf("profile %q: invalid default_currency %q", p.ID, p.DefaultCurrency)
		}
	}
	for key, target := range p.ActionMap {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("profile %q: empty action_map key", p.ID)
		}
		if !validTxTypeList[strings.ToUpper(strings.TrimSpace(target))] {
			return fmt.Errorf("profile %q: invalid action_map target %q", p.ID, target)
		}
	}
	for key, tr := range p.CurrencyTransforms {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("profile %q: empty currency transform key", p.ID)
		}
		if _, err := money.NormalizeCurrency(tr.To); err != nil {
			return fmt.Errorf("profile %q: invalid currency transform target %q", p.ID, tr.To)
		}
		d, err := decimal.NewFromString(strings.TrimSpace(tr.Divisor))
		if err != nil || !d.IsPositive() {
			return fmt.Errorf("profile %q: invalid currency transform divisor %q", p.ID, tr.Divisor)
		}
	}
	return nil
}
