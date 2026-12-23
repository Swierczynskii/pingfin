package importspec

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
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
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return fmt.Errorf("skip_rows rule must not be null or empty")
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("skip_rows rule must not be empty")
		}
		r.Prefixes = []string{s}
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("skip_rows rule must be an object or string")
	}
	readStrings := func(key string) ([]string, error) {
		msg, ok := raw[key]
		if !ok {
			return nil, nil
		}
		field := strings.TrimSpace(string(msg))
		if field == "null" {
			return nil, fmt.Errorf("invalid skip_rows field %q", key)
		}
		var arr []string
		if err := json.Unmarshal(msg, &arr); err == nil {
			for _, v := range arr {
				if strings.TrimSpace(v) == "" {
					return nil, fmt.Errorf("invalid skip_rows field %q", key)
				}
			}
			return arr, nil
		}
		if strings.HasPrefix(field, "\"") {
			var one string
			if err := json.Unmarshal(msg, &one); err == nil {
				if strings.TrimSpace(one) == "" {
					return nil, fmt.Errorf("invalid skip_rows field %q", key)
				}
				return []string{one}, nil
			}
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

const (
	maxProfileIDLen        = 64
	maxProfileNameLen      = 120
	maxHeaderLen           = 128
	maxSelectorListLen     = 16
	maxHeaderListLen       = 64
	maxActionMapEntries    = 256
	maxExchangeMapLen      = 256
	maxSkipRuleLen         = 64
	maxSkipPatternsPerRule = 64
	maxProfileJSONLen      = 256 << 10
	maxDateLayouts         = 16
	maxSignRuleListLen     = 32
)

const (
	MaxExtractCols = 512
	FileFormatCSV  = "csv"
	FileFormatXLSX = "xlsx"
)

func validateSignRules(rules SignRuleSpec) error {
	seen := map[string]string{}
	lists := []struct {
		name   string
		values []string
	}{
		{name: "inflow", values: rules.InflowTxTypes},
		{name: "outflow", values: rules.OutflowTxTypes},
	}
	for _, list := range lists {
		if len(list.values) > maxSignRuleListLen {
			return fmt.Errorf("too many sign_rules entries")
		}
		for _, raw := range list.values {
			if strings.TrimSpace(raw) == "" || len(raw) > 64 {
				return fmt.Errorf("invalid sign_rules entry")
			}
			tx := strings.ToUpper(strings.TrimSpace(raw))
			if !validTxTypeList[tx] {
				return fmt.Errorf("invalid sign_rules tx type %q", raw)
			}
			if prev, ok := seen[tx]; ok {
				if prev == list.name {
					return fmt.Errorf("duplicate sign_rules tx type %q", raw)
				}
				return fmt.Errorf("overlapping sign_rules tx type %q", raw)
			}
			seen[tx] = list.name
		}
	}
	return nil
}

var micRe = regexp.MustCompile(`^[A-Z0-9]{4}$`)

func normalizeProfileHeader(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

func headerAliasAlternatives(spec string) []string {
	parts := strings.Split(spec, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		n := normalizeProfileHeader(p)
		if n != "" {
			out = append(out, n)
		}
	}
	return out
}
