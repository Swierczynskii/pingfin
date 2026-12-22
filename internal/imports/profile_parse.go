package imports

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

func normalizeProfileHeader(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

func normalizeActionValue(s string) string {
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

func rowNormalizedHeaders(row []string) map[string]bool {
	set := make(map[string]bool, len(row))
	for _, cell := range row {
		h := normalizeProfileHeader(cell)
		if h != "" {
			set[h] = true
		}
	}
	return set
}

func rowMatchesAnySpec(row []string, specs []string) bool {
	set := rowNormalizedHeaders(row)
	for _, spec := range specs {
		alts := headerAliasAlternatives(spec)
		if len(alts) == 0 {
			continue
		}
		matched := false
		for _, alt := range alts {
			if set[alt] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func rowMatchedSpecCount(row []string, specs []string) int {
	set := rowNormalizedHeaders(row)
	matched := 0
	for _, spec := range specs {
		for _, alt := range headerAliasAlternatives(spec) {
			if set[alt] {
				matched++
				break
			}
		}
	}
	return matched
}

func findProfileHeaderRow(rows [][]string, spec ProfileDetectSpec) (int, error) {
	limit := len(rows)
	if limit > 15 {
		limit = 15
	}
	for i := 0; i < limit; i++ {
		if rowMatchesAnySpec(rows[i], spec.RequiredHeaders) {
			return i, nil
		}
	}
	return -1, fmt.Errorf("required headers not found: %s", strings.Join(spec.RequiredHeaders, ", "))
}

func buildHeaderIndex(row []string) map[string][]int {
	index := map[string][]int{}
	for i, cell := range row {
		h := normalizeProfileHeader(cell)
		if h == "" {
			continue
		}
		index[h] = append(index[h], i)
	}
	return index
}

func resolveProfileColumn(headerIndex map[string][]int, selectors []string) int {
	for _, selector := range selectors {
		selector = strings.TrimSpace(selector)
		if selector == "" {
			continue
		}
		if strings.HasPrefix(selector, "@") {
			if idx, err := strconv.Atoi(selector[1:]); err == nil && idx >= 0 {
				return idx
			}
			continue
		}
		occ := 0
		name := selector
		if hash := strings.LastIndex(selector, "#"); hash >= 0 {
			if parsed, err := strconv.Atoi(selector[hash+1:]); err == nil {
				occ = parsed
				name = selector[:hash]
			}
		}
		cols := headerIndex[normalizeProfileHeader(name)]
		if occ >= 0 && occ < len(cols) {
			return cols[occ]
		}
	}
	return -1
}

type profileColumnIdx struct {
	tradeDate       int
	action          int
	ticker          int
	instrumentName  int
	isin            int
	exchange        int
	assetClass      int
	quantity        int
	unitPrice       int
	grossAmount     int
	fee             int
	tax             int
	netAmount       int
	currency        int
	priceCurrency   int
	feeCurrency     int
	account         int
	taxWrapper      int
	accountCurrency int
	fxRate          int
	externalID      int
	notes           int
}

func resolveProfileColumns(headerIndex map[string][]int, c ProfileColumnMap) profileColumnIdx {
	return profileColumnIdx{
		tradeDate:       resolveProfileColumn(headerIndex, c.TradeDate),
		action:          resolveProfileColumn(headerIndex, c.Action),
		ticker:          resolveProfileColumn(headerIndex, c.Ticker),
		instrumentName:  resolveProfileColumn(headerIndex, c.InstrumentName),
		isin:            resolveProfileColumn(headerIndex, c.ISIN),
		exchange:        resolveProfileColumn(headerIndex, c.Exchange),
		assetClass:      resolveProfileColumn(headerIndex, c.AssetClass),
		quantity:        resolveProfileColumn(headerIndex, c.Quantity),
		unitPrice:       resolveProfileColumn(headerIndex, c.UnitPrice),
		grossAmount:     resolveProfileColumn(headerIndex, c.GrossAmount),
		fee:             resolveProfileColumn(headerIndex, c.Fee),
		tax:             resolveProfileColumn(headerIndex, c.Tax),
		netAmount:       resolveProfileColumn(headerIndex, c.NetAmount),
		currency:        resolveProfileColumn(headerIndex, c.Currency),
		priceCurrency:   resolveProfileColumn(headerIndex, c.PriceCurrency),
		feeCurrency:     resolveProfileColumn(headerIndex, c.FeeCurrency),
		account:         resolveProfileColumn(headerIndex, c.Account),
		taxWrapper:      resolveProfileColumn(headerIndex, c.TaxWrapper),
		accountCurrency: resolveProfileColumn(headerIndex, c.AccountCurrency),
		fxRate:          resolveProfileColumn(headerIndex, c.FXRate),
		externalID:      resolveProfileColumn(headerIndex, c.ExternalID),
		notes:           resolveProfileColumn(headerIndex, c.Notes),
	}
}

func profileCell(row []string, idx int) string {
	if idx < 0 || idx >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[idx])
}

func parseProfileDate(raw string, layouts []string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", fmt.Errorf("date is empty")
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, cleaned); err == nil {
			return t.Format(timeutil.DateLayout), nil
		}
	}
	return "", fmt.Errorf("invalid date %q", raw)
}

func parseProfileDecimal(raw, locale string) (decimal.Decimal, error) {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\u00a0", "")
	s = strings.ReplaceAll(s, "\u202f", "")
	negativeParens := strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")")
	if negativeParens {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return decimal.Zero, fmt.Errorf("empty decimal")
	}
	var normalized string
	switch locale {
	case "pl":
		s = strings.ReplaceAll(s, ".", "")
		if strings.Count(s, ",") > 1 {
			return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
		}
		normalized = strings.ReplaceAll(s, ",", ".")
	case "en":
		s = strings.ReplaceAll(s, ",", "")
		if strings.Count(s, ".") > 1 {
			return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
		}
		normalized = s
	default:
		normalized = strings.ReplaceAll(s, " ", "")
		if strings.Contains(normalized, ",") && !strings.Contains(normalized, ".") && strings.Count(normalized, ",") == 1 {
			normalized = strings.Replace(normalized, ",", ".", 1)
		}
	}
	d, err := decimal.NewFromString(normalized)
	if err != nil {
		if locale == "auto" {
			if fallback, ferr := money.ParseDecimalString(cleanedDecimalFallback(raw)); ferr == nil {
				d = fallback
				err = nil
			}
		}
		if err != nil {
			return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
		}
	}
	if negativeParens {
		d = d.Neg()
	}
	return d, nil
}

func cleanedDecimalFallback(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\u00a0", "")
	s = strings.ReplaceAll(s, "\u202f", "")
	return s
}

func lookupCurrencyTransform(transforms map[string]CurrencyTransform, raw string) (CurrencyTransform, bool) {
	if len(transforms) == 0 {
		return CurrencyTransform{}, false
	}
	trimmed := strings.TrimSpace(raw)
	if tr, ok := transforms[trimmed]; ok {
		return tr, true
	}
	if tr, ok := transforms[strings.ToUpper(trimmed)]; ok {
		return tr, true
	}
	for key, tr := range transforms {
		if strings.EqualFold(strings.TrimSpace(key), trimmed) {
			return tr, true
		}
	}
	return CurrencyTransform{}, false
}

func mapProfileAction(raw string, actionMap map[string]string, defaultTx string) (string, bool) {
	norm := normalizeActionValue(raw)
	if norm == "" {
		if defaultTx != "" {
			return strings.ToUpper(strings.TrimSpace(defaultTx)), true
		}
		return "", false
	}
	for key, target := range actionMap {
		if normalizeActionValue(key) == norm {
			return strings.ToUpper(strings.TrimSpace(target)), true
		}
	}
	bestLen, best := 0, ""
	for key, target := range actionMap {
		nk := normalizeActionValue(key)
		if nk != "" && strings.Contains(norm, nk) && len(nk) > bestLen {
			bestLen = len(nk)
			best = strings.ToUpper(strings.TrimSpace(target))
		}
	}
	if best != "" {
		return best, true
	}
	if defaultTx != "" {
		return strings.ToUpper(strings.TrimSpace(defaultTx)), true
	}
	return "", false
}

func shouldSkipProfileRow(row []string, cols profileColumnIdx, rules []SkipRowRule, headerIndex map[string][]int) bool {
	if len(rules) == 0 {
		return false
	}
	for _, rule := range rules {
		var candidates []string
		if len(rule.Column) > 0 {
			idx := resolveProfileColumn(headerIndex, rule.Column)
			if idx < 0 || idx >= len(row) {
				continue
			}
			candidates = []string{strings.TrimSpace(row[idx])}
		} else {
			candidates = make([]string, 0, len(row))
			for _, cell := range row {
				candidates = append(candidates, strings.TrimSpace(cell))
			}
		}
		for _, candidate := range candidates {
			norm := normalizeActionValue(candidate)
			if norm == "" {
				continue
			}
			for _, exact := range rule.Exact {
				if norm == normalizeActionValue(exact) {
					return true
				}
			}
			for _, prefix := range rule.Prefixes {
				if strings.HasPrefix(norm, normalizeActionValue(prefix)) {
					return true
				}
			}
			for _, contains := range rule.Contains {
				if strings.Contains(norm, normalizeActionValue(contains)) {
					return true
				}
			}
		}
	}
	_ = cols
	return false
}

func resolveProfileExchange(raw string, profile BrokerProfile) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return strings.ToUpper(strings.TrimSpace(profile.DefaultExchangeMIC))
	}
	for key, val := range profile.ExchangeMap {
		if strings.EqualFold(strings.TrimSpace(key), trimmed) {
			v := strings.ToUpper(strings.TrimSpace(val))
			if len(v) == 4 {
				return v
			}
		}
	}
	if len(trimmed) == 4 {
		return strings.ToUpper(trimmed)
	}
	return strings.ToUpper(strings.TrimSpace(profile.DefaultExchangeMIC))
}

func profileSignFor(txType string, rules SignRuleSpec) int {
	tx := strings.ToUpper(strings.TrimSpace(txType))
	for _, v := range rules.InflowTxTypes {
		if strings.ToUpper(strings.TrimSpace(v)) == tx {
			return 1
		}
	}
	for _, v := range rules.OutflowTxTypes {
		if strings.ToUpper(strings.TrimSpace(v)) == tx {
			return -1
		}
	}
	switch tx {
	case "SELL", "DIVIDEND", "DEPOSIT", "FX_IN", "INTEREST":
		return 1
	case "BUY", "DIVIDEND_REVERSAL", "FEE", "TAX", "WITHDRAWAL", "FX_OUT":
		return -1
	}
	return 0
}

func applyDivided(d decimal.Decimal, divisor decimal.Decimal) decimal.Decimal {
	return d.Div(divisor)
}

func firstNonZeroAbs(vals ...decimal.Decimal) decimal.Decimal {
	for _, v := range vals {
		if !v.IsZero() {
			return v.Abs()
		}
	}
	return decimal.Zero
}
