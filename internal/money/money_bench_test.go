package money

import (
	"testing"

	"github.com/shopspring/decimal"
)

var benchScaledSink decimal.Decimal

func BenchmarkScaledIntToDecimal(b *testing.B) {
	scales := []struct {
		name  string
		scale int64
	}{
		{"ScaleMinor100", ScaleMinor},
		{"ScaleBps10000", ScaleBps},
		{"ScaleE6_1e6", ScaleE6},
		{"ScaleE8_1e8", ScaleE8},
		{"Scale10", 10},
		{"Scale1000", 1000},
		{"NonPower3", 3},
		{"NonPower7", 7},
	}
	for _, s := range scales {
		b.Run(s.name, func(b *testing.B) {
			b.ReportAllocs()
			v := int64(123456789)
			for i := 0; i < b.N; i++ {
				benchScaledSink = ScaledIntToDecimal(v+int64(i%1000), s.scale)
			}
		})
	}
}

// TestScaledIntToDecimalParity pins the fast-path against the original
// 28-digit Div implementation for every power-of-ten scale (and a few
// non-powers, which must fall back to Div unchanged).
func TestScaledIntToDecimalParity(t *testing.T) {
	t.Parallel()
	values := []int64{0, 1, -1, 7, -7, 100, 490, 9999, 123456, -123456, 150_000_000, 9_999_999_999, -9_999_999_999}
	scales := []int64{1, 10, 100, 1000, 10_000, 100_000, 1_000_000, 10_000_000, 100_000_000, 1_000_000_000, 3, 7, 365}
	for _, scale := range scales {
		for _, v := range values {
			want := decimal.NewFromInt(v).Div(decimal.NewFromInt(scale))
			got := ScaledIntToDecimal(v, scale)
			if !got.Equal(want) {
				t.Errorf("ScaledIntToDecimal(%d, %d) = %s, want %s", v, scale, got, want)
			}
			if got.String() != want.String() {
				t.Errorf("ScaledIntToDecimal(%d, %d) String = %q, want %q (value %s)", v, scale, got.String(), want.String(), want)
			}
		}
	}
}
