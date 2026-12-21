package money

import (
	"github.com/shopspring/decimal"
)

const (
	ScaleMinor  = int64(100)
	ScaleBps    = int64(10_000)
	ScaleMicros = int64(1_000_000)
	ScaleE6     = int64(1_000_000)
	ScaleE8     = int64(100_000_000)
)

var (
	Zero    = decimal.Zero
	One     = decimal.NewFromInt(1)
	Hundred = decimal.NewFromInt(100)
)

func init() {
	decimal.DivisionPrecision = 28
}

func RoundHalfUp(d decimal.Decimal, places int32) decimal.Decimal {
	return d.Round(places)
}

func RoundHalfUpMinor(d decimal.Decimal) int64 {
	return d.Round(0).IntPart()
}

func MinorToDecimal(minor int64) decimal.Decimal {
	return decimal.New(minor, -2)
}

func DecimalToMinor(d decimal.Decimal) int64 {
	return d.Shift(2).Round(0).IntPart()
}

func QuantizeMoney(d decimal.Decimal) decimal.Decimal {
	return d.Round(2)
}

func QuantizePct(d decimal.Decimal) decimal.Decimal {
	return d.Round(2)
}

func QuantizeRate(d decimal.Decimal) decimal.Decimal {
	return d.Round(6)
}

func SafePct(numerator, denominator decimal.Decimal) decimal.Decimal {
	if denominator.IsZero() {
		return Zero
	}
	return QuantizePct(numerator.Mul(Hundred).Div(denominator))
}

func DecimalToScaledInt(d decimal.Decimal, scale int64) int64 {
	return d.Mul(decimal.NewFromInt(scale)).Round(0).IntPart()
}

func ScaledIntToDecimal(v int64, scale int64) decimal.Decimal {
	switch scale {
	case 1:
		return decimal.New(v, 0)
	case 10:
		return decimal.New(v, -1)
	case 100:
		return decimal.New(v, -2)
	case 1_000:
		return decimal.New(v, -3)
	case 10_000:
		return decimal.New(v, -4)
	case 100_000:
		return decimal.New(v, -5)
	case 1_000_000:
		return decimal.New(v, -6)
	case 10_000_000:
		return decimal.New(v, -7)
	case 100_000_000:
		return decimal.New(v, -8)
	case 1_000_000_000:
		return decimal.New(v, -9)
	}
	if scale > 0 {
		exp := int32(0)
		s := scale
		for s%10 == 0 {
			s /= 10
			exp++
		}
		if s == 1 {
			return decimal.New(v, -exp)
		}
	}
	return decimal.NewFromInt(v).Div(decimal.NewFromInt(scale))
}
