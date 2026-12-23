package imports

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

func validDigitGrouping(raw, sep string) bool {
	if raw == "" {
		return false
	}
	if strings.Contains(raw, sep) {
		parts := strings.Split(raw, sep)
		if len(parts) < 2 || len(parts[0]) < 1 || len(parts[0]) > 3 {
			return false
		}
		for _, part := range parts[1:] {
			if len(part) != 3 {
				return false
			}
		}
	}
	return true
}

func splitSignAndGrouping(s, sep string) bool {
	sign := ""
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		sign = s[:1]
		s = s[1:]
	}
	_ = sign
	return validDigitGrouping(s, sep)
}

func validateDecimalExponent(s string) error {
	idx := strings.IndexAny(s, "eE")
	if idx < 0 {
		return nil
	}
	expPart := s[idx+1:]
	if expPart == "" {
		return fmt.Errorf("invalid exponent")
	}
	exp, err := strconv.Atoi(expPart)
	if err != nil || exp < -18 || exp > 18 {
		return fmt.Errorf("exponent out of range")
	}
	return nil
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
	if len(s) > 64 {
		return decimal.Zero, fmt.Errorf("decimal too long")
	}
	if err := validateDecimalExponent(s); err != nil {
		return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
	}
	mantissa, exponentSuffix := s, ""
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		mantissa = s[:idx]
		exponentSuffix = s[idx:]
	}
	if mantissa == "" {
		return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
	}
	var normalized string
	switch locale {
	case "pl":
		if strings.Count(mantissa, ",") > 1 {
			return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
		}
		if strings.Contains(mantissa, ".") && strings.Contains(mantissa, ",") && strings.LastIndex(mantissa, ".") > strings.Index(mantissa, ",") {
			return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
		}
		if strings.Contains(mantissa, ".") {
			intPart := mantissa
			if idx := strings.Index(mantissa, ","); idx >= 0 {
				intPart = mantissa[:idx]
			}
			if !splitSignAndGrouping(intPart, ".") {
				return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
			}
			mantissa = strings.ReplaceAll(mantissa, ".", "")
		}
		normalized = strings.Replace(mantissa, ",", ".", 1)
	case "en":
		if strings.Count(mantissa, ".") > 1 {
			return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
		}
		if strings.Contains(mantissa, ",") && strings.Contains(mantissa, ".") && strings.LastIndex(mantissa, ",") > strings.Index(mantissa, ".") {
			return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
		}
		if strings.Contains(mantissa, ",") {
			intPart := mantissa
			if idx := strings.Index(mantissa, "."); idx >= 0 {
				intPart = mantissa[:idx]
			}
			if !splitSignAndGrouping(intPart, ",") {
				return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
			}
			mantissa = strings.ReplaceAll(mantissa, ",", "")
		}
		normalized = mantissa
	default:
		lastComma := strings.LastIndex(mantissa, ",")
		lastDot := strings.LastIndex(mantissa, ".")
		switch {
		case lastComma >= 0 && lastDot >= 0:
			if lastComma > lastDot {
				if strings.Count(mantissa, ",") > 1 {
					return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
				}
				intPart := mantissa[:lastComma]
				if !splitSignAndGrouping(intPart, ".") {
					return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
				}
				normalized = strings.ReplaceAll(mantissa, ".", "")
				normalized = strings.Replace(normalized, ",", ".", 1)
			} else {
				if strings.Count(mantissa, ".") > 1 {
					return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
				}
				intPart := mantissa[:lastDot]
				if !splitSignAndGrouping(intPart, ",") {
					return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
				}
				normalized = strings.ReplaceAll(mantissa, ",", "")
			}
		case lastComma >= 0:
			if strings.Count(mantissa, ",") > 1 {
				return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
			}
			normalized = strings.Replace(mantissa, ",", ".", 1)
		default:
			normalized = mantissa
		}
	}
	normalized += exponentSuffix
	d, err := decimal.NewFromString(normalized)
	if err != nil {
		return decimal.Zero, fmt.Errorf("invalid decimal %q", raw)
	}
	if negativeParens {
		d = d.Neg()
	}
	return d, nil
}
