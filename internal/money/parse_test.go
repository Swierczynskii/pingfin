package money

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/shopspring/decimal"
)

func TestCurrencyAndDecimalParsing(t *testing.T) {
	if c, err := NormalizeCurrency(" pln "); err != nil || c != "PLN" {
		t.Fatalf("NormalizeCurrency = %q, %v", c, err)
	}
	if _, err := NormalizeCurrency("PL1"); err == nil {
		t.Fatal("expected invalid currency error")
	}
	if d, err := ParseDecimalString("1 234,50"); err != nil || !d.Equal(decimal.RequireFromString("1234.50")) {
		t.Fatalf("ParseDecimalString = %v, %v", d, err)
	}
	if d, ok := ParseDecimalAny(json.Number("42.125")); !ok || !d.Equal(decimal.RequireFromString("42.125")) {
		t.Fatalf("ParseDecimalAny json.Number = %v, %v", d, ok)
	}
	if _, ok := ParseDecimalAny(math.NaN()); ok {
		t.Fatal("expected NaN rejected")
	}
	if got, err := DecimalToScaledIntExact(decimal.RequireFromString("12.34"), ScaleMinor); err != nil || got != 1234 {
		t.Fatalf("DecimalToScaledIntExact = %d, %v", got, err)
	}
	if _, err := DecimalToScaledIntExact(decimal.RequireFromString("12.345"), ScaleMinor); err == nil {
		t.Fatal("expected non-exact error")
	}
	if got := FormatDecimalPlaces(decimal.RequireFromString("10.5000"), 2, 4); got != "10.50" {
		t.Fatalf("FormatDecimalPlaces = %q", got)
	}
	if got := SafePct(decimal.NewFromInt(25), decimal.NewFromInt(200)); !got.Equal(decimal.RequireFromString("12.5")) {
		t.Fatalf("SafePct = %v", got)
	}
	if got := DecimalToMinor(MinorToDecimal(12345)); got != 12345 {
		t.Fatalf("Minor roundtrip = %d", got)
	}
}
