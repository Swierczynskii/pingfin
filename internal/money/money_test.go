package money

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestRoundHalfUp(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in     string
		want   string
		places int32
	}{
		{"1.005", "1.01", 2},
		{"1.004", "1.00", 2},
		{"2.5", "3", 0},
		{"123.456", "123.46", 2},
	}
	for _, tc := range cases {
		got := RoundHalfUp(decimal.RequireFromString(tc.in), tc.places)
		if !got.Equal(decimal.RequireFromString(tc.want)) {
			t.Errorf("RoundHalfUp(%s, %d) = %s, want %s", tc.in, tc.places, got, tc.want)
		}
	}
}

func TestScaledConversions(t *testing.T) {
	t.Parallel()
	if got := DecimalToScaledInt(decimal.RequireFromString("12.34"), ScaleMinor); got != 1234 {
		t.Errorf("DecimalToScaledInt(12.34, minor) = %d, want 1234", got)
	}
	if got := DecimalToScaledInt(decimal.RequireFromString("0.049"), ScaleE6); got != 49000 {
		t.Errorf("DecimalToScaledInt(0.049, e6) = %d, want 49000", got)
	}
	if got := ScaledIntToDecimal(490, ScaleBps); !got.Equal(decimal.RequireFromString("0.049")) {
		t.Errorf("ScaledIntToDecimal(490, bps) = %s, want 0.049", got)
	}
	if got := ScaledIntToDecimal(150_000_000, ScaleMicros); got.String() != "150" {
		t.Errorf("ScaledIntToDecimal(150_000_000, micros) = %s, want 150", got)
	}
}

func TestDivisionPrecision28(t *testing.T) {
	t.Parallel()
	// 1/3 at precision 28 must carry 28 fractional digits.
	got := decimal.NewFromInt(1).Div(decimal.NewFromInt(3))
	if len(got.String()) < 29 {
		t.Fatalf("expected ~28-digit division result, got %q", got.String())
	}
}
