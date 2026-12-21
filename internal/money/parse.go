package money

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

func IsValidCurrency(s string) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}

func NormalizeCurrency(raw string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if !IsValidCurrency(c) {
		return "", fmt.Errorf("invalid currency code %q", raw)
	}
	return c, nil
}

func ParseDecimalString(raw string) (decimal.Decimal, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	cleaned = strings.ReplaceAll(cleaned, "\u00a0", "")
	if cleaned == "" {
		return decimal.Zero, fmt.Errorf("empty decimal string")
	}
	if strings.Contains(cleaned, ",") && !strings.Contains(cleaned, ".") && strings.Count(cleaned, ",") == 1 {
		cleaned = strings.Replace(cleaned, ",", ".", 1)
	}
	return decimal.NewFromString(cleaned)
}

func ParseDecimalAny(v any) (decimal.Decimal, bool) {
	switch x := v.(type) {
	case nil:
		return decimal.Zero, false
	case decimal.Decimal:
		return x, true
	case json.Number:
		d, err := decimal.NewFromString(strings.TrimSpace(x.String()))
		if err != nil {
			return decimal.Zero, false
		}
		return d, true
	case string:
		d, err := ParseDecimalString(x)
		if err != nil {
			return decimal.Zero, false
		}
		return d, true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return decimal.Zero, false
		}
		d, err := decimal.NewFromString(strconv.FormatFloat(x, 'f', -1, 64))
		if err != nil {
			return decimal.Zero, false
		}
		return d, true
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return decimal.Zero, false
		}
		d, err := decimal.NewFromString(strconv.FormatFloat(f, 'f', -1, 32))
		if err != nil {
			return decimal.Zero, false
		}
		return d, true
	case int:
		return decimal.NewFromInt(int64(x)), true
	case int64:
		return decimal.NewFromInt(x), true
	case int32:
		return decimal.NewFromInt(int64(x)), true
	default:
		return decimal.Zero, false
	}
}

func DecimalToScaledIntExact(v decimal.Decimal, scale int64) (int64, error) {
	scaled := v.Mul(decimal.NewFromInt(scale))
	if !scaled.Equal(scaled.Truncate(0)) {
		return 0, fmt.Errorf("value %s is not exact at scale %d", v.String(), scale)
	}
	return scaled.IntPart(), nil
}

func FormatDecimalPlaces(v decimal.Decimal, minPlaces, maxPlaces int) string {
	quantized := v.Round(int32(maxPlaces))
	text := quantized.StringFixed(int32(maxPlaces))
	if !strings.Contains(text, ".") {
		return text
	}
	whole, frac, _ := strings.Cut(text, ".")
	trimmed := strings.TrimRight(frac, "0")
	for len(trimmed) < minPlaces {
		trimmed += "0"
	}
	if trimmed == "" {
		return whole
	}
	return whole + "." + trimmed
}
