package web

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

func appendGroupedThousands(dst []byte, digits string) []byte {
	n := len(digits)
	if n <= 3 {
		return append(dst, digits...)
	}
	first := n % 3
	if first == 0 {
		first = 3
	}
	dst = append(dst, digits[:first]...)
	for i := first; i < n; i += 3 {
		dst = append(dst, ' ')
		dst = append(dst, digits[i:i+3]...)
	}
	return dst
}

func invFormatMoney(value *decimal.Decimal, currency string) string {
	if value == nil {
		return "-"
	}
	q := money.RoundHalfUp(*value, 2)
	if q.IsZero() {
		q = decimal.Zero
	}
	sign := ""
	absVal := q
	if q.IsNegative() {
		sign = "-"
		absVal = q.Neg()
	}
	whole, frac, _ := strings.Cut(absVal.StringFixed(2), ".")
	var buf [48]byte
	out := buf[:0]
	if sign != "" {
		out = append(out, sign...)
	}
	out = appendGroupedThousands(out, whole)
	out = append(out, '.')
	out = append(out, frac...)
	out = append(out, ' ')
	out = append(out, currency...)
	return string(out)
}

func invFormatMoneyDec(v decimal.Decimal, currency string) string {
	return invFormatMoney(&v, currency)
}

func invFormatSignedMoney(value *decimal.Decimal, currency string) string {
	if value == nil {
		return "-"
	}
	q := money.RoundHalfUp(*value, 2)
	if q.GreaterThan(decimal.Zero) {
		return "+" + invFormatMoney(value, currency)
	}
	return invFormatMoney(value, currency)
}

func invFormatSignedMoneyDec(v decimal.Decimal, currency string) string {
	return invFormatSignedMoney(&v, currency)
}

func invMoneyOrDashDec(v decimal.Decimal, currency string) string {
	if v.IsZero() {
		return "-"
	}
	return invFormatMoneyDec(v, currency)
}

func invFormatQty(v decimal.Decimal) string {
	q := money.RoundHalfUp(v, 8)
	if q.IsZero() {
		q = decimal.Zero
	}
	text := q.StringFixed(8)
	whole, frac, _ := strings.Cut(text, ".")
	trimmed := strings.TrimRight(frac, "0")
	if trimmed == "" {
		return whole
	}
	return whole + "." + trimmed
}

func invQuantityUnitSuffix(unit string) string {
	switch strings.ToUpper(strings.TrimSpace(unit)) {
	case "GRAM":
		return " g"
	case "TROY_OZ":
		return " oz"
	default:
		return ""
	}
}

func invFormatQtyWithUnit(v decimal.Decimal, unit string) string {
	return invFormatQty(v) + invQuantityUnitSuffix(unit)
}

func formatSignedFixed(v decimal.Decimal, places int32, signed bool) string {
	q := money.RoundHalfUp(v, places)
	if q.IsZero() {
		q = decimal.Zero
	}
	prefix := ""
	if signed && q.GreaterThan(decimal.Zero) {
		prefix = "+"
	}
	return prefix + q.StringFixed(places)
}

func invFormatPct(value *decimal.Decimal, signed bool) string {
	if value == nil {
		return "-"
	}
	return invFormatPctDec(*value, signed)
}

func invFormatPctDec(v decimal.Decimal, signed bool) string {
	return formatSignedFixed(v, 2, signed) + "%"
}

func invFormatRatePct(rate *decimal.Decimal, signed bool) string {
	if rate == nil {
		return "-"
	}
	return invFormatPctDec(rate.Mul(money.Hundred), signed)
}

func dashFormatPP(d decimal.Decimal) string {
	return formatSignedFixed(d, 2, true)
}

func invDeltaClass(value *decimal.Decimal) string {
	if value == nil || value.IsZero() {
		return ""
	}
	if value.GreaterThan(decimal.Zero) {
		return "delta-gain"
	}
	return "delta-loss"
}

func invDeltaClassDec(v decimal.Decimal) string { return invDeltaClass(&v) }

func invDateStr(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.Format(timeutil.DateLayout)
}

func invIsExemptWrapper(w string) bool { return w == "IKE" || w == "IKZE" }

func bondsFormatPln(minor int64) string {
	sign := ""
	absMinor := minor
	if minor < 0 {
		sign = "-"
		absMinor = -minor
	}
	whole, frac := absMinor/100, absMinor%100
	var buf [40]byte
	out := buf[:0]
	if sign != "" {
		out = append(out, sign...)
	}
	out = appendGroupedThousands(out, strconv.FormatInt(whole, 10))
	out = append(out, ',')
	if frac < 10 {
		out = append(out, '0')
	}
	out = strconv.AppendInt(out, frac, 10)
	out = append(out, " PLN"...)
	return string(out)
}

func bondsFormatSignedPln(minor int64) string {
	if minor > 0 {
		return "+" + bondsFormatPln(minor)
	}
	return bondsFormatPln(minor)
}

func bondsFormatBps(bps int64) string {
	sign := ""
	absBps := bps
	if bps < 0 {
		sign = "-"
		absBps = -bps
	}
	return fmt.Sprintf("%s%d,%02d%%", sign, absBps/100, absBps%100)
}

func bondsFormatBpsPtr(bps *int64) string {
	if bps == nil {
		return "-"
	}
	return bondsFormatBps(*bps)
}

func bondsFormatWeightPct(partMinor, totalMinor int64) string {
	if totalMinor <= 0 {
		return "-"
	}
	pct := decimal.NewFromInt(partMinor).Mul(money.Hundred).Div(decimal.NewFromInt(totalMinor))
	return strings.Replace(formatSignedFixed(pct, 2, false), ".", ",", 1) + "%"
}

func bondsFormatSignedReturnPct(profitMinor, costMinor int64) string {
	if costMinor <= 0 {
		return ""
	}
	pct := decimal.NewFromInt(profitMinor).Mul(money.Hundred).Div(decimal.NewFromInt(costMinor))
	return strings.Replace(formatSignedFixed(pct, 2, true), ".", ",", 1) + "%"
}

func bondsProfitClass(v int64) string {
	if v > 0 {
		return "delta-gain"
	}
	if v < 0 {
		return "delta-loss"
	}
	return ""
}
