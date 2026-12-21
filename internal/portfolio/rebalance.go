package portfolio

import (
	"fmt"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

type RebalanceInput struct {
	CurrentInvestments   decimal.Decimal
	CurrentBonds         decimal.Decimal
	CurrentCash          decimal.Decimal
	TargetInvestmentsPct decimal.Decimal
	TargetBondsPct       decimal.Decimal
	TargetCashPct        decimal.Decimal
	NewCash              decimal.Decimal
}

type RebalanceSplit struct {
	Investments decimal.Decimal
	Bonds       decimal.Decimal
	Cash        decimal.Decimal
}

func (s RebalanceSplit) Total() decimal.Decimal {
	return s.Investments.Add(s.Bonds).Add(s.Cash)
}

func (in RebalanceInput) Validate() error {
	for _, v := range []struct {
		name  string
		value decimal.Decimal
	}{
		{"current_investments", in.CurrentInvestments},
		{"current_bonds", in.CurrentBonds},
		{"current_cash", in.CurrentCash},
		{"target_investments_pct", in.TargetInvestmentsPct},
		{"target_bonds_pct", in.TargetBondsPct},
		{"target_cash_pct", in.TargetCashPct},
		{"new_cash", in.NewCash},
	} {
		if v.value.IsNegative() {
			return fmt.Errorf("%s must be non-negative", v.name)
		}
	}
	sum := in.TargetInvestmentsPct.Add(in.TargetBondsPct).Add(in.TargetCashPct)
	if !sum.Equal(money.Hundred) {
		return fmt.Errorf("target percentages must sum to 100%% (got %s%%)", sum.String())
	}
	return nil
}

func BuyOnlyRebalance(in RebalanceInput) (RebalanceSplit, error) {
	if err := in.Validate(); err != nil {
		return RebalanceSplit{}, err
	}
	if in.NewCash.IsZero() {
		return RebalanceSplit{}, nil
	}
	current := [3]decimal.Decimal{in.CurrentInvestments, in.CurrentBonds, in.CurrentCash}
	weights := [3]decimal.Decimal{
		in.TargetInvestmentsPct.Div(money.Hundred),
		in.TargetBondsPct.Div(money.Hundred),
		in.TargetCashPct.Div(money.Hundred),
	}
	totalCurrent := current[0].Add(current[1]).Add(current[2])
	total := totalCurrent.Add(in.NewCash)
	if total.IsZero() {
		return RebalanceSplit{}, nil
	}

	lower := [3]decimal.Decimal{
		current[0].Div(total),
		current[1].Div(total),
		current[2].Div(total),
	}
	active := [3]bool{true, true, true}
	for {
		freeCount := 0
		sumFixed := money.Zero
		for i := 0; i < 3; i++ {
			if active[i] {
				freeCount++
			} else {
				sumFixed = sumFixed.Add(lower[i])
			}
		}
		if freeCount == 0 {
			break
		}
		sumFreeWeights := money.Zero
		for i := 0; i < 3; i++ {
			if active[i] {
				sumFreeWeights = sumFreeWeights.Add(weights[i])
			}
		}
		mu := money.One.Sub(sumFixed).Sub(sumFreeWeights).Div(decimal.NewFromInt(int64(freeCount)))
		newCapped := false
		for i := 0; i < 3; i++ {
			if active[i] && lower[i].GreaterThan(weights[i].Add(mu)) {
				active[i] = false
				newCapped = true
			}
		}
		if !newCapped {
			var out [3]decimal.Decimal
			for i := 0; i < 3; i++ {
				if active[i] {
					out[i] = total.Mul(weights[i].Add(mu)).Sub(current[i])
				}
			}
			for i := 0; i < 3; i++ {
				if out[i].IsNegative() {
					out[i] = money.Zero
				}
			}
			precision := int32(2)
			if exp := in.NewCash.Exponent(); exp < -precision {
				precision = -exp
			}
			for i := 0; i < 3; i++ {
				out[i] = money.RoundHalfUp(out[i], precision)
				if out[i].IsNegative() {
					out[i] = money.Zero
				}
			}
			residual := in.NewCash.Sub(out[0].Add(out[1]).Add(out[2]))
			if residual.IsPositive() {
				for i := 0; i < 3; i++ {
					if active[i] {
						out[i] = out[i].Add(residual)
						break
					}
				}
			} else if residual.IsNegative() {
				need := residual.Neg()
				for i := 0; i < 3 && need.IsPositive(); i++ {
					if !active[i] || !out[i].IsPositive() {
						continue
					}
					take := need
					if out[i].LessThan(take) {
						take = out[i]
					}
					out[i] = out[i].Sub(take)
					need = need.Sub(take)
				}
			}
			return RebalanceSplit{Investments: out[0], Bonds: out[1], Cash: out[2]}, nil
		}
	}
	return RebalanceSplit{}, fmt.Errorf("unable to determine rebalance split")
}
