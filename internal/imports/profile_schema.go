package imports

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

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

var micRe = regexp.MustCompile(`^[A-Z0-9]{4}$`)

func validateProfileDateLayout(layout string) error {
	if strings.TrimSpace(layout) == "" || len(layout) > 64 {
		return fmt.Errorf("empty or overly long date layout")
	}
	t1 := time.Date(2006, 1, 2, 15, 4, 5, 0, time.UTC)
	t2 := time.Date(2007, 11, 23, 16, 5, 6, 0, time.UTC)
	s1 := t1.Format(layout)
	s2 := t2.Format(layout)
	if s1 == s2 {
		return fmt.Errorf("layout %q must include day, month and year", layout)
	}
	parsed, err := time.Parse(layout, s1)
	if err != nil {
		return fmt.Errorf("invalid date layout %q", layout)
	}
	if parsed.Year() != t1.Year() || parsed.Month() != t1.Month() || parsed.Day() != t1.Day() {
		return fmt.Errorf("invalid date layout %q", layout)
	}
	return nil
}

func validateSelector(selector string) error {
	selector = strings.TrimSpace(selector)
	if selector == "" || len(selector) > maxHeaderLen {
		return fmt.Errorf("invalid empty or overly long selector")
	}
	if strings.HasPrefix(selector, "@") {
		idx, err := strconv.Atoi(selector[1:])
		if err != nil || idx < 0 || idx >= MaxExtractCols {
			return fmt.Errorf("invalid positional selector %q", selector)
		}
		return nil
	}
	name := selector
	if hash := strings.LastIndex(selector, "#"); hash >= 0 {
		occ, err := strconv.Atoi(selector[hash+1:])
		if err != nil || occ < 0 || occ >= MaxExtractCols {
			return fmt.Errorf("invalid occurrence selector %q", selector)
		}
		name = selector[:hash]
	}
	if strings.TrimSpace(name) == "" || len(name) > maxHeaderLen {
		return fmt.Errorf("invalid selector %q", selector)
	}
	return nil
}

func validateSelectorList(selectors []string) error {
	if len(selectors) > maxSelectorListLen {
		return fmt.Errorf("too many selectors")
	}
	for _, selector := range selectors {
		if err := validateSelector(selector); err != nil {
			return err
		}
	}
	return nil
}

func profileColumnSelectorLists(c ProfileColumnMap) [][]string {
	return [][]string{
		c.TradeDate, c.Action, c.Ticker, c.InstrumentName, c.ISIN, c.Exchange,
		c.AssetClass, c.Quantity, c.UnitPrice, c.GrossAmount, c.Fee, c.Tax,
		c.NetAmount, c.Currency, c.PriceCurrency, c.FeeCurrency, c.Account,
		c.TaxWrapper, c.AccountCurrency, c.FXRate, c.ExternalID, c.Notes,
	}
}

func validateHeaderSpecList(specs []string) error {
	if len(specs) > maxHeaderListLen {
		return fmt.Errorf("too many header specs")
	}
	for _, spec := range specs {
		if strings.TrimSpace(spec) == "" || len(spec) > maxHeaderLen*4 {
			return fmt.Errorf("invalid empty or overly long header spec")
		}
		alts := headerAliasAlternatives(spec)
		if len(alts) == 0 {
			return fmt.Errorf("header spec must contain a non-empty alternative")
		}
		for _, alt := range alts {
			if len(alt) > maxHeaderLen {
				return fmt.Errorf("header alternative too long")
			}
		}
	}
	return nil
}

func validateSkipRowRule(rule SkipRowRule) error {
	if len(rule.Exact)+len(rule.Prefixes)+len(rule.Contains) == 0 {
		return fmt.Errorf("skip_rows rule must contain at least one pattern")
	}
	if len(rule.Exact)+len(rule.Prefixes)+len(rule.Contains) > maxSkipPatternsPerRule {
		return fmt.Errorf("too many skip_rows patterns in one rule")
	}
	if err := validateSelectorList(rule.Column); err != nil {
		return fmt.Errorf("skip_rows column: %w", err)
	}
	checkPatterns := func(patterns []string) error {
		for _, p := range patterns {
			if strings.TrimSpace(p) == "" {
				return fmt.Errorf("skip_rows pattern must not be empty")
			}
			if len(p) > maxHeaderLen {
				return fmt.Errorf("skip_rows pattern too long")
			}
		}
		return nil
	}
	if err := checkPatterns(rule.Exact); err != nil {
		return err
	}
	if err := checkPatterns(rule.Prefixes); err != nil {
		return err
	}
	if err := checkPatterns(rule.Contains); err != nil {
		return err
	}
	for _, col := range rule.Column {
		if strings.TrimSpace(col) == "" || len(col) > 512 {
			return fmt.Errorf("skip_rows column selector must not be empty")
		}
	}
	return nil
}

func ValidateBrokerProfile(p BrokerProfile) error {
	if len(p.ID) > maxProfileIDLen {
		return fmt.Errorf("profile id too long")
	}
	if !profileIDRe.MatchString(p.ID) {
		return fmt.Errorf("invalid profile id %q", p.ID)
	}
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > maxProfileNameLen {
		return fmt.Errorf("profile %q: name is required and must be at most %d chars", p.ID, maxProfileNameLen)
	}
	if !sourceSlugRe.MatchString(p.SourceSlug) || len(p.SourceSlug) > 32 {
		return fmt.Errorf("profile %q: source_slug %q must be uppercase alphanumeric/underscore", p.ID, p.SourceSlug)
	}
	if strings.TrimSpace(p.BrokerName) == "" || len(p.BrokerName) > maxProfileNameLen {
		return fmt.Errorf("profile %q: broker_name is required and must be at most %d chars", p.ID, maxProfileNameLen)
	}
	if len(p.DefaultAccountName) > maxProfileNameLen {
		return fmt.Errorf("profile %q: default_account_name too long", p.ID)
	}
	if p.Format != FileFormatCSV && p.Format != FileFormatXLSX {
		return fmt.Errorf("profile %q: unsupported format %q", p.ID, p.Format)
	}
	if len(p.SheetName) > maxHeaderLen {
		return fmt.Errorf("profile %q: sheet_name too long", p.ID)
	}
	if len(p.Columns.TradeDate) == 0 {
		return fmt.Errorf("profile %q: columns.trade_date is required", p.ID)
	}
	if len(p.Columns.Action) == 0 && strings.TrimSpace(p.DefaultTxType) == "" {
		return fmt.Errorf("profile %q: action column or default_tx_type is required", p.ID)
	}
	for _, selectors := range profileColumnSelectorLists(p.Columns) {
		if err := validateSelectorList(selectors); err != nil {
			return fmt.Errorf("profile %q: %w", p.ID, err)
		}
	}
	if err := validateHeaderSpecList(p.Detect.RequiredHeaders); err != nil {
		return fmt.Errorf("profile %q: detect.required_headers: %w", p.ID, err)
	}
	if len(p.Detect.RequiredHeaders) == 0 {
		return fmt.Errorf("profile %q: detect.required_headers is required", p.ID)
	}
	if err := validateHeaderSpecList(p.Detect.OptionalHeaders); err != nil {
		return fmt.Errorf("profile %q: detect.optional_headers: %w", p.ID, err)
	}
	if err := validateHeaderSpecList(p.Detect.SheetNames); err != nil {
		return fmt.Errorf("profile %q: detect.sheet_names: %w", p.ID, err)
	}
	if len(p.Detect.SheetNames) > maxHeaderListLen {
		return fmt.Errorf("profile %q: too many sheet names", p.ID)
	}
	if len(p.Detect.FilenamePattern) > maxHeaderLen {
		return fmt.Errorf("profile %q: filename_pattern too long", p.ID)
	}
	if len(p.DateLayouts) == 0 || len(p.DateLayouts) > maxDateLayouts {
		return fmt.Errorf("profile %q: date_layouts is required", p.ID)
	}
	for _, layout := range p.DateLayouts {
		if err := validateProfileDateLayout(layout); err != nil {
			return fmt.Errorf("profile %q: %w", p.ID, err)
		}
	}
	switch p.DecimalLocale {
	case "", "auto", "pl", "en":
	default:
		return fmt.Errorf("profile %q: unsupported decimal_locale %q", p.ID, p.DecimalLocale)
	}
	if p.DefaultExchangeMIC != "" && !micRe.MatchString(p.DefaultExchangeMIC) {
		return fmt.Errorf("profile %q: invalid default_exchange_mic %q", p.ID, p.DefaultExchangeMIC)
	}
	if p.DefaultTxType != "" && !validTxTypeList[strings.ToUpper(p.DefaultTxType)] {
		return fmt.Errorf("profile %q: invalid default_tx_type %q", p.ID, p.DefaultTxType)
	}
	if p.DefaultCurrency != "" {
		if _, err := money.NormalizeCurrency(p.DefaultCurrency); err != nil {
			return fmt.Errorf("profile %q: invalid default_currency %q", p.ID, p.DefaultCurrency)
		}
	}
	if len(p.ActionMap) > maxActionMapEntries {
		return fmt.Errorf("profile %q: too many action_map entries", p.ID)
	}
	for key, target := range p.ActionMap {
		if strings.TrimSpace(key) == "" || len(key) > maxHeaderLen {
			return fmt.Errorf("profile %q: empty or overly long action_map key", p.ID)
		}
		if !validTxTypeList[strings.ToUpper(strings.TrimSpace(target))] {
			return fmt.Errorf("profile %q: invalid action_map target %q", p.ID, target)
		}
	}
	if len(p.ExchangeMap) > maxExchangeMapLen {
		return fmt.Errorf("profile %q: too many exchange_map entries", p.ID)
	}
	for key, val := range p.ExchangeMap {
		if strings.TrimSpace(key) == "" || len(key) > maxHeaderLen {
			return fmt.Errorf("profile %q: invalid exchange_map key", p.ID)
		}
		if !micRe.MatchString(val) {
			return fmt.Errorf("profile %q: invalid exchange_map MIC %q", p.ID, val)
		}
	}
	if len(p.CurrencyTransforms) > maxHeaderListLen {
		return fmt.Errorf("profile %q: too many currency transforms", p.ID)
	}
	for key, tr := range p.CurrencyTransforms {
		if strings.TrimSpace(key) == "" || len(key) > 8 {
			return fmt.Errorf("profile %q: empty or overly long currency transform key", p.ID)
		}
		if _, err := money.NormalizeCurrency(tr.To); err != nil {
			return fmt.Errorf("profile %q: invalid currency transform target %q", p.ID, tr.To)
		}
		d, err := decimal.NewFromString(strings.TrimSpace(tr.Divisor))
		if err != nil || d.LessThan(decimal.NewFromInt(1)) || d.GreaterThan(decimal.NewFromInt(1000000)) {
			return fmt.Errorf("profile %q: invalid currency transform divisor %q", p.ID, tr.Divisor)
		}
	}
	if len(p.SkipRows) > maxSkipRuleLen {
		return fmt.Errorf("profile %q: too many skip_rows rules", p.ID)
	}
	for _, rule := range p.SkipRows {
		if err := validateSkipRowRule(rule); err != nil {
			return fmt.Errorf("profile %q: %w", p.ID, err)
		}
	}
	if len(p.SignRules.InflowTxTypes) > maxSignRuleListLen || len(p.SignRules.OutflowTxTypes) > maxSignRuleListLen {
		return fmt.Errorf("profile %q: too many sign_rules entries", p.ID)
	}
	for _, list := range [][]string{p.SignRules.InflowTxTypes, p.SignRules.OutflowTxTypes} {
		for _, tx := range list {
			if strings.TrimSpace(tx) == "" || len(tx) > 64 {
				return fmt.Errorf("profile %q: invalid sign_rules entry", p.ID)
			}
		}
	}
	return nil
}
