package imports

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/sqlutil"
)

var (
	xtbBuyCommentRe      = regexp.MustCompile(`^OPEN BUY (?:(?P<ticker>[A-Z0-9._-]+) )?(?P<qty>\d+(?:\.\d+)?)(?:/(?P<total_qty>\d+(?:\.\d+)?))? @ (?P<price>\d+(?:\.\d+)?)$`)
	xtbSellCommentRe     = regexp.MustCompile(`^CLOSE BUY (?:(?P<ticker>[A-Z0-9._-]+) )?(?P<qty>\d+(?:\.\d+)?)(?:/(?P<total_qty>\d+(?:\.\d+)?))? @ (?P<price>\d+(?:\.\d+)?)$`)
	xtbDividendCommentRe = regexp.MustCompile(`^(?P<ticker>[A-Z0-9._-]+) (?P<ccy>[A-Z]{3}) (?P<per_share>\d+(?:\.\d+)?)/ SHR$`)
	xtbWHTCommentRe      = regexp.MustCompile(`^(?P<ticker>[A-Z0-9._-]+) (?P<ccy>[A-Z]{3}) WHT (?P<wht_pct>\d+(?:\.\d+)?)%$`)
	xtbFilenameMetaRe    = regexp.MustCompile(`^(?P<ccy>[A-Z]{3})_(?P<account>[A-Za-z0-9-]+)(?:_|$)`)
	xtbNumericIDHintsRe  = regexp.MustCompile(`^[+-]?(\d+\.\d*|\.\d+|\d+)([eE][+-]?\d+)?$`)
)

type xtbSuffixInfo struct {
	mic        string
	yfSuffix   string
	defaultCcy string
}

var xtbSuffixMap = map[string]xtbSuffixInfo{
	"US": {mic: "XNAS", yfSuffix: "", defaultCcy: "USD"},
	"PL": {mic: "XWAR", yfSuffix: ".WA", defaultCcy: "PLN"},
	"DE": {mic: "XETR", yfSuffix: ".DE", defaultCcy: "EUR"},
	"UK": {mic: "XLON", yfSuffix: ".L", defaultCcy: "GBP"},
	"FR": {mic: "XPAR", yfSuffix: ".PA", defaultCcy: "EUR"},
	"NL": {mic: "XAMS", yfSuffix: ".AS", defaultCcy: "EUR"},
	"CH": {mic: "XSWX", yfSuffix: ".SW", defaultCcy: "CHF"},
	"IT": {mic: "XMIL", yfSuffix: ".MI", defaultCcy: "EUR"},
	"ES": {mic: "XMAD", yfSuffix: ".MC", defaultCcy: "EUR"},
	"CZ": {mic: "XPRA", yfSuffix: ".PR", defaultCcy: "CZK"},
	"SE": {mic: "XSTO", yfSuffix: ".ST", defaultCcy: "SEK"},
	"NO": {mic: "XOSL", yfSuffix: ".OL", defaultCcy: "NOK"},
	"DK": {mic: "XCSE", yfSuffix: ".CO", defaultCcy: "DKK"},
	"PT": {mic: "XLIS", yfSuffix: ".LS", defaultCcy: "EUR"},
	"BE": {mic: "XBRU", yfSuffix: ".BR", defaultCcy: "EUR"},
	"FI": {mic: "XHEL", yfSuffix: ".HE", defaultCcy: "EUR"},
}

var xtbDirectCashTypes = map[string]string{
	"deposit":                    "DEPOSIT",
	"ike deposit":                "DEPOSIT",
	"ikze deposit":               "DEPOSIT",
	"blik deposit":               "DEPOSIT",
	"card deposit":               "DEPOSIT",
	"wpłata":                     "DEPOSIT",
	"wpłata ike":                 "DEPOSIT",
	"wpłata ikze":                "DEPOSIT",
	"withdrawal":                 "WITHDRAWAL",
	"ike withdrawal":             "WITHDRAWAL",
	"ikze withdrawal":            "WITHDRAWAL",
	"wypłata":                    "WITHDRAWAL",
	"wypłata ike":                "WITHDRAWAL",
	"wypłata ikze":               "WITHDRAWAL",
	"free funds interest":        "INTEREST",
	"free-funds interest":        "INTEREST",
	"interest":                   "INTEREST",
	"odsetki od wolnych środków": "INTEREST",
	"odsetki":                    "INTEREST",
}

var xtbTradeTypes = map[string]string{
	"stock purchase": "BUY",
	"stock sell":     "SELL",
}

var xtbDividendTypes = map[string]bool{
	"dividend":            true,
	"divident":            true,
	"dividend equivalent": true,
	"dywidenda":           true,
}

var xtbTaxTypes = map[string]bool{
	"withholding tax":         true,
	"free funds interest tax": true,
	"free-funds interest tax": true,
	"tax":                     true,
	"interest tax":            true,
	"dividend tax":            true,
	"podatek u źródła":        true,
	"podatek od odsetek od wolnych środków": true,
	"podatek": true,
}

var xtbFeeTypes = map[string]bool{
	"sec fee":                   true,
	"commission":                true,
	"custody fee":               true,
	"fee":                       true,
	"swap":                      true,
	"rollover":                  true,
	"stamp duty":                true,
	"financial transaction tax": true,
	"ftt":                       true,
	"prowizja":                  true,
	"opłata":                    true,
}

var xtbCorrectionTypes = map[string]bool{
	"correction": true,
	"korekta":    true,
}

var xtbTransferTypes = map[string]bool{
	"transfer":                  true,
	"subaccount transfer":       true,
	"internal transfer":         true,
	"account transfer":          true,
	"investment plan transfer":  true,
	"ike transfer":              true,
	"ikze transfer":             true,
	"przelew":                   true,
	"przelew wewnętrzny":        true,
	"przelew między rachunkami": true,
}

var xtbAdjustmentTypes = map[string]bool{
	"close trade":        true,
	"profit":             true,
	"cashback":           true,
	"bonus":              true,
	"credit":             true,
	"credit in":          true,
	"credit out":         true,
	"promo":              true,
	"promotion":          true,
	"refund":             true,
	"rebate":             true,
	"fractional shares":  true,
	"zamknięcie pozycji": true,
}

var xtbFXTypes = map[string]bool{
	"currency conversion": true,
	"fx":                  true,
	"fx conversion":       true,
	"currency exchange":   true,
	"przewalutowanie":     true,
}

func xtbResolveTicker(rawTicker string) (ticker, mic string, yfSymbol, ccy *string) {
	cleaned := strings.ToUpper(strings.TrimSpace(rawTicker))
	if cleaned == "" {
		return "", "", nil, nil
	}
	if idx := strings.LastIndex(cleaned, "."); idx > 0 {
		base := cleaned[:idx]
		suffix := cleaned[idx+1:]
		if info, ok := xtbSuffixMap[suffix]; ok {
			yf := base + info.yfSuffix
			c := info.defaultCcy
			return base, info.mic, &yf, &c
		}
	}
	return cleaned, "XXXX", nil, nil
}

func xtbMapAssetClass(category string) string {
	switch strings.ToUpper(strings.TrimSpace(category)) {
	case "ETF":
		return "ETF"
	case "STOCK":
		return "EQUITY"
	case "REIT":
		return "REIT"
	case "COMMODITY":
		return "COMMODITY"
	case "CRYPTO", "CRYPTOCURRENCY", "CRYPTO CURRENCY", "KRYPTOWALUTA":
		return "CRYPTO"
	default:
		return "OTHER"
	}
}

func xtbDetectTaxWrapper(candidates ...string) string {
	for _, text := range candidates {
		if text == "" {
			continue
		}
		upper := strings.ToUpper(text)
		for i := 0; i < len(upper); i++ {
			for _, token := range []string{"IKZE", "IKE"} {
				if !strings.HasPrefix(upper[i:], token) {
					continue
				}
				beforeOK := i == 0 || !xtbIsUpperAlnum(upper[i-1])
				end := i + len(token)
				afterOK := end >= len(upper) || !xtbIsUpperAlnum(upper[end])
				if beforeOK && afterOK {
					return token
				}
			}
		}
	}
	return "STANDARD"
}

func xtbIsUpperAlnum(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func xtbParseTradeComment(canonicalType, comment, rawTicker string, rowNumber int) (qty, price decimal.Decimal, effectiveTicker string, warning *string) {
	pattern := xtbSellCommentRe
	if canonicalType == "Stock purchase" {
		pattern = xtbBuyCommentRe
	}
	m := pattern.FindStringSubmatch(comment)
	if m == nil {
		w := fmt.Sprintf("Row %d: could not parse trade comment '%s' for %s; skipped.", rowNumber, comment, canonicalType)
		return decimal.Zero, decimal.Zero, rawTicker, &w
	}
	q, err := xtbParseDecimalCell(m[pattern.SubexpIndex("qty")], 8, "quantity")
	if err != nil {
		w := err.Error()
		return decimal.Zero, decimal.Zero, rawTicker, &w
	}
	p, err := xtbParseDecimalCell(m[pattern.SubexpIndex("price")], 6, "price")
	if err != nil {
		w := err.Error()
		return decimal.Zero, decimal.Zero, rawTicker, &w
	}
	effectiveTicker = rawTicker
	if effectiveTicker == "" {
		effectiveTicker = m[pattern.SubexpIndex("ticker")]
	}
	return q, p, effectiveTicker, nil
}

type xtbClassification struct {
	txType          *string
	quantity        decimal.Decimal
	price           decimal.Decimal
	grossAmount     decimal.Decimal
	fee             decimal.Decimal
	tax             decimal.Decimal
	netAmount       decimal.Decimal
	effectiveTicker string
	warning         *string
}

func xtbClassifyOperation(rawType string, amountDec decimal.Decimal, comment, rawTicker string, rowNumber int) xtbClassification {
	zeroQty := decimal.Zero
	zeroPrice := decimal.Zero
	zeroMoney := decimal.New(0, -2)
	normalizedType := strings.ToLower(strings.Join(strings.Fields(rawType), " "))

	if txType, ok := xtbTradeTypes[normalizedType]; ok {
		canonical := "Stock sell"
		if txType == "BUY" {
			canonical = "Stock purchase"
		}
		qty, price, effectiveTicker, warn := xtbParseTradeComment(canonical, comment, rawTicker, rowNumber)
		if warn != nil {
			return xtbClassification{
				txType: nil, quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: zeroMoney, tax: zeroMoney,
				netAmount: amountDec, effectiveTicker: effectiveTicker, warning: warn,
			}
		}
		return xtbClassification{
			txType: sqlutil.StrPtr(txType), quantity: qty, price: price,
			grossAmount: amountDec.Abs(), fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
		}
	}

	if xtbDividendTypes[normalizedType] {
		perShare := zeroPrice
		effectiveTicker := rawTicker
		if m := xtbDividendCommentRe.FindStringSubmatch(comment); m != nil {
			if parsed, err := xtbParseDecimalCell(m[3], 6, "dividend per share"); err == nil {
				perShare = parsed
			}
			if effectiveTicker == "" {
				effectiveTicker = m[1]
			}
		}
		divType := "DIVIDEND"
		if amountDec.Sign() < 0 {
			divType = "DIVIDEND_REVERSAL"
		}
		return xtbClassification{
			txType: sqlutil.StrPtr(divType), quantity: zeroQty, price: perShare,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
		}
	}

	if xtbTaxTypes[normalizedType] {
		effectiveTicker := rawTicker
		if m := xtbWHTCommentRe.FindStringSubmatch(comment); m != nil && effectiveTicker == "" {
			effectiveTicker = m[1]
		}
		if amountDec.Sign() <= 0 {
			return xtbClassification{
				txType: sqlutil.StrPtr("TAX"), quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: zeroMoney, tax: amountDec.Abs(),
				netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
			}
		}
		return xtbClassification{
			txType: sqlutil.StrPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
		}
	}

	if txType, ok := xtbDirectCashTypes[normalizedType]; ok {
		return xtbClassification{
			txType: sqlutil.StrPtr(txType), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbFeeTypes[normalizedType] {
		if amountDec.Sign() <= 0 {
			return xtbClassification{
				txType: sqlutil.StrPtr("FEE"), quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: amountDec.Abs(), tax: zeroMoney,
				netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
			}
		}
		return xtbClassification{
			txType: sqlutil.StrPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbCorrectionTypes[normalizedType] {
		if amountDec.Sign() < 0 {
			return xtbClassification{
				txType: sqlutil.StrPtr("FEE"), quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: amountDec.Abs(), tax: zeroMoney,
				netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
			}
		}
		return xtbClassification{
			txType: sqlutil.StrPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbTransferTypes[normalizedType] || xtbAdjustmentTypes[normalizedType] {
		return xtbClassification{
			txType: sqlutil.StrPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbFXTypes[normalizedType] {
		fxType := "FX_OUT"
		if amountDec.Sign() >= 0 {
			fxType = "FX_IN"
		}
		return xtbClassification{
			txType: sqlutil.StrPtr(fxType), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	warn := fmt.Sprintf("Row %d: unrecognized XTB operation type '%s' - skipped.", rowNumber, rawType)
	return xtbClassification{
		txType: nil, quantity: zeroQty, price: zeroPrice,
		grossAmount: zeroMoney, fee: zeroMoney, tax: zeroMoney,
		netAmount: amountDec, effectiveTicker: rawTicker, warning: &warn,
	}
}
