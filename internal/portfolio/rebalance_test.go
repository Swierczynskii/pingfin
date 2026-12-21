package portfolio

import (
	"testing"

	"github.com/shopspring/decimal"
)

func rdec(v string) decimal.Decimal {
	d, err := decimal.NewFromString(v)
	if err != nil {
		panic(err)
	}
	return d
}

func TestBuyOnlyRebalanceAllUnderweight(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("100"),
		CurrentBonds:         rdec("50"),
		CurrentCash:          rdec("50"),
		TargetInvestmentsPct: rdec("50"),
		TargetBondsPct:       rdec("30"),
		TargetCashPct:        rdec("20"),
		NewCash:              rdec("100"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Investments.Equal(rdec("50")) || !out.Bonds.Equal(rdec("40")) || !out.Cash.Equal(rdec("10")) {
		t.Fatalf("split = %+v, want 50/40/10", out)
	}
	if !out.Total().Equal(rdec("100")) {
		t.Fatalf("total = %s, want 100", out.Total())
	}
}

func TestBuyOnlyRebalanceExactTargetMatch(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("100"),
		CurrentBonds:         rdec("60"),
		CurrentCash:          rdec("40"),
		TargetInvestmentsPct: rdec("50"),
		TargetBondsPct:       rdec("30"),
		TargetCashPct:        rdec("20"),
		NewCash:              rdec("100"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Investments.Equal(rdec("50")) || !out.Bonds.Equal(rdec("30")) || !out.Cash.Equal(rdec("20")) {
		t.Fatalf("split = %+v, want 50/30/20", out)
	}
}

func TestBuyOnlyRebalanceBigOverweightPillarGetsZero(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("90"),
		CurrentBonds:         rdec("10"),
		CurrentCash:          rdec("0"),
		TargetInvestmentsPct: rdec("10"),
		TargetBondsPct:       rdec("10"),
		TargetCashPct:        rdec("80"),
		NewCash:              rdec("10"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Investments.IsZero() {
		t.Errorf("overweight investments allocation = %s, want 0", out.Investments)
	}
	if !out.Bonds.IsZero() {
		t.Errorf("bonds allocation = %s, want 0", out.Bonds)
	}
	if !out.Cash.Equal(rdec("10")) {
		t.Errorf("cash allocation = %s, want 10", out.Cash)
	}
}

func TestBuyOnlyRebalanceOverweightSplitsAcrossUnderweight(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("70"),
		CurrentBonds:         rdec("20"),
		CurrentCash:          rdec("10"),
		TargetInvestmentsPct: rdec("30"),
		TargetBondsPct:       rdec("40"),
		TargetCashPct:        rdec("30"),
		NewCash:              rdec("100"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Investments.IsZero() || !out.Bonds.Equal(rdec("55")) || !out.Cash.Equal(rdec("45")) {
		t.Fatalf("split = %+v, want 0/55/45", out)
	}
}

func TestBuyOnlyRebalanceInsufficientCash(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("70"),
		CurrentBonds:         rdec("20"),
		CurrentCash:          rdec("10"),
		TargetInvestmentsPct: rdec("30"),
		TargetBondsPct:       rdec("40"),
		TargetCashPct:        rdec("30"),
		NewCash:              rdec("5"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Investments.IsZero() || !out.Bonds.Equal(rdec("2.75")) || !out.Cash.Equal(rdec("2.25")) {
		t.Fatalf("split = %+v, want 0/2.75/2.25", out)
	}
}

func TestBuyOnlyRebalanceZeroTargetPillar(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("80"),
		CurrentBonds:         rdec("20"),
		CurrentCash:          rdec("0"),
		TargetInvestmentsPct: rdec("0"),
		TargetBondsPct:       rdec("50"),
		TargetCashPct:        rdec("50"),
		NewCash:              rdec("100"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Investments.IsZero() || !out.Bonds.Equal(rdec("40")) || !out.Cash.Equal(rdec("60")) {
		t.Fatalf("split = %+v, want 0/40/60", out)
	}
}

func TestBuyOnlyRebalanceZeroCurrentValues(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		TargetInvestmentsPct: rdec("50"),
		TargetBondsPct:       rdec("30"),
		TargetCashPct:        rdec("20"),
		NewCash:              rdec("1000"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Investments.Equal(rdec("500")) || !out.Bonds.Equal(rdec("300")) || !out.Cash.Equal(rdec("200")) {
		t.Fatalf("split = %+v, want 500/300/200", out)
	}
}

func TestBuyOnlyRebalanceZeroNewCash(t *testing.T) {
	t.Parallel()
	for _, in := range []RebalanceInput{
		{
			CurrentInvestments: rdec("100"), CurrentBonds: rdec("60"), CurrentCash: rdec("40"),
			TargetInvestmentsPct: rdec("50"), TargetBondsPct: rdec("30"), TargetCashPct: rdec("20"),
		},
		{
			TargetInvestmentsPct: rdec("100"), TargetBondsPct: rdec("0"), TargetCashPct: rdec("0"),
		},
	} {
		out, err := BuyOnlyRebalance(in)
		if err != nil {
			t.Fatalf("BuyOnlyRebalance: %v", err)
		}
		if !out.Investments.IsZero() || !out.Bonds.IsZero() || !out.Cash.IsZero() {
			t.Fatalf("zero new cash split = %+v, want zeros", out)
		}
	}
}

func TestBuyOnlyRebalanceSumIsExactForRepeatingDecimals(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("100"),
		CurrentBonds:         rdec("100"),
		CurrentCash:          rdec("100"),
		TargetInvestmentsPct: rdec("33.33"),
		TargetBondsPct:       rdec("33.33"),
		TargetCashPct:        rdec("33.34"),
		NewCash:              rdec("100"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	if !out.Total().Equal(rdec("100")) {
		t.Fatalf("total = %s, want exactly 100 (split %+v)", out.Total(), out)
	}
	if out.Investments.IsNegative() || out.Bonds.IsNegative() || out.Cash.IsNegative() {
		t.Fatalf("negative allocation in %+v", out)
	}
}

func TestBuyOnlyRebalanceValidationErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   RebalanceInput
	}{
		{
			name: "sum below 100",
			in: RebalanceInput{
				CurrentInvestments: rdec("100"), TargetInvestmentsPct: rdec("50"), TargetBondsPct: rdec("30"), TargetCashPct: rdec("19.99"), NewCash: rdec("10"),
			},
		},
		{
			name: "sum above 100",
			in: RebalanceInput{
				CurrentInvestments: rdec("100"), TargetInvestmentsPct: rdec("50"), TargetBondsPct: rdec("30"), TargetCashPct: rdec("20.01"), NewCash: rdec("10"),
			},
		},
		{
			name: "negative new cash",
			in: RebalanceInput{
				TargetInvestmentsPct: rdec("50"), TargetBondsPct: rdec("30"), TargetCashPct: rdec("20"), NewCash: rdec("-1"),
			},
		},
		{
			name: "negative current value",
			in: RebalanceInput{
				CurrentCash: rdec("-5"), TargetInvestmentsPct: rdec("50"), TargetBondsPct: rdec("30"), TargetCashPct: rdec("20"), NewCash: rdec("10"),
			},
		},
		{
			name: "negative target",
			in: RebalanceInput{
				TargetInvestmentsPct: rdec("-10"), TargetBondsPct: rdec("60"), TargetCashPct: rdec("50"), NewCash: rdec("10"),
			},
		},
	}
	for _, tc := range cases {
		if _, err := BuyOnlyRebalance(tc.in); err == nil {
			t.Errorf("%s: expected validation error", tc.name)
		}
	}
}

func TestBuyOnlyRebalanceNeverSellsAndNeverExceedsTargetPct(t *testing.T) {
	t.Parallel()
	out, err := BuyOnlyRebalance(RebalanceInput{
		CurrentInvestments:   rdec("50"),
		CurrentBonds:         rdec("30"),
		CurrentCash:          rdec("20"),
		TargetInvestmentsPct: rdec("20"),
		TargetBondsPct:       rdec("30"),
		TargetCashPct:        rdec("50"),
		NewCash:              rdec("500"),
	})
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	total := rdec("600")
	for name, pair := range map[string][2]decimal.Decimal{
		"investments": {rdec("50"), out.Investments},
		"bonds":       {rdec("30"), out.Bonds},
		"cash":        {rdec("20"), out.Cash},
	} {
		if pair[1].IsNegative() {
			t.Errorf("%s allocation is negative: %s", name, pair[1])
		}
		after := pair[0].Add(pair[1])
		if after.LessThan(pair[0]) {
			t.Errorf("%s after value %s < current %s (sale)", name, after, pair[0])
		}
		weight := after.Div(total).Mul(rdec("100"))
		want := map[string]decimal.Decimal{
			"investments": rdec("20"),
			"bonds":       rdec("30"),
			"cash":        rdec("50"),
		}[name]
		if weight.GreaterThan(want.Add(rdec("0.000000001"))) {
			t.Errorf("%s post weight %s exceeds target %s", name, weight, want)
		}
	}
	if !out.Total().Equal(rdec("500")) {
		t.Errorf("total allocated = %s, want 500", out.Total())
	}
}

func TestBuyOnlyRebalanceMinimizesSquaredDrift(t *testing.T) {
	t.Parallel()
	in := RebalanceInput{
		CurrentInvestments:   rdec("70"),
		CurrentBonds:         rdec("20"),
		CurrentCash:          rdec("10"),
		TargetInvestmentsPct: rdec("30"),
		TargetBondsPct:       rdec("40"),
		TargetCashPct:        rdec("30"),
		NewCash:              rdec("100"),
	}
	out, err := BuyOnlyRebalance(in)
	if err != nil {
		t.Fatalf("BuyOnlyRebalance: %v", err)
	}
	driftCost := func(split RebalanceSplit) float64 {
		total := 200.0
		cur := [3]float64{70, 20, 10}
		target := [3]float64{0.3, 0.4, 0.3}
		alloc := [3]float64{split.Investments.InexactFloat64(), split.Bonds.InexactFloat64(), split.Cash.InexactFloat64()}
		cost := 0.0
		for i := 0; i < 3; i++ {
			x := (cur[i] + alloc[i]) / total
			d := x - target[i]
			cost += d * d
		}
		return cost
	}
	best := driftCost(out)
	if best > 0.0037500001 {
		t.Fatalf("expected cost 0.00375, got %v for %+v", best, out)
	}
	for _, candidate := range []RebalanceSplit{
		{Investments: decimal.Zero, Bonds: rdec("54"), Cash: rdec("46")},
		{Investments: decimal.Zero, Bonds: rdec("56"), Cash: rdec("44")},
		{Investments: rdec("1"), Bonds: rdec("54"), Cash: rdec("45")},
	} {
		if cost := driftCost(candidate); cost < best {
			t.Errorf("candidate %+v has lower cost %v than optimal %v", candidate, cost, best)
		}
	}
}
