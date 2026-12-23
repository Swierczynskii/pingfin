package importspec

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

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
	if err := validateSignRules(p.SignRules); err != nil {
		return fmt.Errorf("profile %q: %w", p.ID, err)
	}
	return nil
}
