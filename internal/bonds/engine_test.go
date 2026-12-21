package bonds_test

import (
	"testing"
	"time"

	"pingfin/internal/bonds"
)

func d(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return bonds.Date(t.Year(), t.Month(), t.Day())
}

func eq[T comparable](t *testing.T, label string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", label, got, want)
	}
}

func TestADR7Example1TOS1027(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "TOS1027", SeriesType: bonds.SeriesTOS, PurchaseDate: d("2024-10-15"),
		Quantity: 100, PurchasePriceMinor: 10_000, TaxWrapper: bonds.TaxStandard,
		FirstPeriodRateBps: 595, EarlyRedemptionFeeMinor: 100,
	}
	early := bonds.ValuateBondLot(lot, d("2026-04-15"), nil, nil)
	eq(t, "is_matured", early.IsMatured, false)
	eq(t, "maturity", early.MaturityDate.Format("2006-01-02"), "2027-10-15")
	eq(t, "current_period_accrued", early.CurrentPeriodAccruedPerBondMinor, int64(314))
	eq(t, "unpaid", early.UnpaidInterestPerBondMinor, int64(909))
	eq(t, "gross_value", early.GrossValueMinor, int64(1_090_900))
	eq(t, "effective_fee", early.EffectiveFeeMinor, int64(10_000))
	eq(t, "tax_base", early.TaxBaseMinor, int64(80_900))
	eq(t, "belka", early.BelkaTaxMinor, int64(15_371))
	eq(t, "early_net", early.EarlyRedemptionNetValueMinor, int64(1_065_529))
	eq(t, "net_profit", early.NetProfitMinor, int64(65_529))
	if early.ProjectedMaturityNetValueMinor == nil {
		t.Fatal("projected is nil")
	}
	eq(t, "projected", *early.ProjectedMaturityNetValueMinor, int64(1_153_333))

	mat := bonds.ValuateBondLot(lot, d("2027-10-15"), nil, nil)
	eq(t, "mat is_matured", mat.IsMatured, true)
	eq(t, "p0 accrued", mat.Periods[0].AccruedInterestMinor, int64(595))
	eq(t, "p0 ending", mat.Periods[0].EndingBaseMinor, int64(10_595))
	eq(t, "p1 accrued", mat.Periods[1].AccruedInterestMinor, int64(630))
	eq(t, "p1 ending", mat.Periods[1].EndingBaseMinor, int64(11_225))
	eq(t, "p2 accrued", mat.Periods[2].AccruedInterestMinor, int64(668))
	eq(t, "p2 ending", mat.Periods[2].EndingBaseMinor, int64(11_893))
	eq(t, "mat current", mat.CurrentPeriodAccruedPerBondMinor, int64(668))
	eq(t, "mat unpaid", mat.UnpaidInterestPerBondMinor, int64(1_893))
	eq(t, "mat gross", mat.GrossValueMinor, int64(1_189_300))
	eq(t, "mat fee", mat.EffectiveFeeMinor, int64(0))
	eq(t, "mat tax_base", mat.TaxBaseMinor, int64(189_300))
	eq(t, "mat belka", mat.BelkaTaxMinor, int64(35_967))
	eq(t, "mat early_net", mat.EarlyRedemptionNetValueMinor, int64(1_153_333))
}

func TestTOS0627UnroundedCompounding(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "TOS0627", SeriesType: bonds.SeriesTOS, PurchaseDate: d("2024-06-15"),
		Quantity: 1, FirstPeriodRateBps: 620, EarlyRedemptionFeeMinor: 70,
	}
	mat := bonds.ValuateBondLot(lot, d("2027-06-15"), nil, nil)
	want := []int64{10_620, 11_278, 11_978}
	for i, w := range want {
		eq(t, "ending", mat.Periods[i].EndingBaseMinor, w)
	}
	eq(t, "gross", mat.GrossValueMinor, int64(11_978))
}

func TestADR7Example2EDO0334(t *testing.T) {
	cpiMap := map[string]int64{"2025-01": 490, "2026-01": 340, "2027-01": 280}
	valDate := d("2027-09-15")
	mk := func(wrapper bonds.TaxWrapper, price int64) bonds.BondLot {
		return bonds.BondLot{
			EmissionCode: "EDO0334", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-03-15"),
			Quantity: 80, PurchasePriceMinor: price, TaxWrapper: wrapper,
			FirstPeriodRateBps: 680, MarginBps: 200, EarlyRedemptionFeeMinor: 200,
		}
	}
	std := bonds.ValuateBondLot(mk(bonds.TaxStandard, 10_000), valDate, cpiMap, nil)
	eq(t, "has_missing", std.HasMissingCPI, false)
	eq(t, "p0 ending", std.Periods[0].EndingBaseMinor, int64(10_680))
	eq(t, "p1 ending", std.Periods[1].EndingBaseMinor, int64(11_417))
	eq(t, "p2 ending", std.Periods[2].EndingBaseMinor, int64(12_033))
	eq(t, "p3 days", std.Periods[3].PeriodDays, int64(366))
	eq(t, "p3 elapsed", std.Periods[3].ElapsedDays, int64(184))
	eq(t, "current_period", std.CurrentPeriodAccruedPerBondMinor, int64(291))
	eq(t, "unpaid", std.UnpaidInterestPerBondMinor, int64(2_324))
	eq(t, "gross", std.GrossValueMinor, int64(985_920))
	eq(t, "fee", std.EffectiveFeeMinor, int64(16_000))
	eq(t, "tax_base", std.TaxBaseMinor, int64(169_920))
	eq(t, "belka", std.BelkaTaxMinor, int64(32_285))
	eq(t, "early_net", std.EarlyRedemptionNetValueMinor, int64(937_635))
	if std.ProjectedMaturityNetValueMinor != nil {
		t.Errorf("projected = %v, want nil", *std.ProjectedMaturityNetValueMinor)
	}
	for _, wrapper := range []bonds.TaxWrapper{bonds.TaxIKE, bonds.TaxIKZE} {
		ex := bonds.ValuateBondLot(mk(wrapper, 10_000), valDate, cpiMap, nil)
		eq(t, "exempt belka", ex.BelkaTaxMinor, int64(0))
		eq(t, "exempt early_net", ex.EarlyRedemptionNetValueMinor, int64(969_920))
		eq(t, "tax saved", ex.EarlyRedemptionNetValueMinor-std.EarlyRedemptionNetValueMinor, int64(32_285))
	}
	// OKI is taxed like STANDARD.
	oki := bonds.ValuateBondLot(mk(bonds.TaxOKI, 10_000), valDate, cpiMap, nil)
	eq(t, "OKI belka", oki.BelkaTaxMinor, int64(32_285))

	roll := bonds.ValuateBondLot(mk(bonds.TaxStandard, 9_990), valDate, cpiMap, nil)
	eq(t, "rollover discount", roll.RolloverDiscountMinor, int64(800))
	eq(t, "roll tax_base", roll.TaxBaseMinor, int64(170_720))
	eq(t, "roll belka", roll.BelkaTaxMinor, int64(32_437))
	eq(t, "roll early_net", roll.EarlyRedemptionNetValueMinor, int64(937_483))
}

func TestADR7Example3OTS0725(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "OTS0725", SeriesType: bonds.SeriesOTS, PurchaseDate: d("2025-04-15"),
		Quantity: 50, FirstPeriodRateBps: 300, EarlyRedemptionFeeMinor: 0,
	}
	early := bonds.ValuateBondLot(lot, d("2025-06-01"), nil, nil)
	eq(t, "early is_matured", early.IsMatured, false)
	eq(t, "early_net", early.EarlyRedemptionNetValueMinor, int64(500_000))
	eq(t, "early belka", early.BelkaTaxMinor, int64(0))
	eq(t, "forfeited", early.ForfeitedInterestMinor, early.GrossAccruedInterestMinor)
	if early.ProjectedMaturityNetValueMinor == nil {
		t.Fatal("projected nil")
	}
	eq(t, "projected", *early.ProjectedMaturityNetValueMinor, int64(503_037))

	mat := bonds.ValuateBondLot(lot, d("2025-07-15"), nil, nil)
	eq(t, "mat matured", mat.IsMatured, true)
	eq(t, "mat unpaid", mat.UnpaidInterestPerBondMinor, int64(75))
	eq(t, "mat gross_accrued", mat.GrossAccruedInterestMinor, int64(3_750))
	eq(t, "mat belka", mat.BelkaTaxMinor, int64(713))
	eq(t, "mat early_net", mat.EarlyRedemptionNetValueMinor, int64(503_037))
}

func TestOTSEmpiricalISDA(t *testing.T) {
	cases := []struct {
		code     string
		purchase string
		want     int64
	}{
		{"OTS0425", "2025-01-15", 10_074},
		{"OTS0725", "2025-04-15", 10_075},
		{"OTS1025", "2025-07-15", 10_076},
		{"OTS0424", "2024-01-15", 10_075},
		{"OTS0524", "2024-02-15", 10_074},
	}
	for _, c := range cases {
		lot := bonds.BondLot{
			EmissionCode: c.code, SeriesType: bonds.SeriesOTS, PurchaseDate: d(c.purchase),
			Quantity: 1, FirstPeriodRateBps: 300,
		}
		matDate := bonds.AddMonths(d(c.purchase), 3)
		val := bonds.ValuateBondLot(lot, matDate, nil, nil)
		eq(t, c.code+" gross", val.GrossValueMinor, c.want)
	}
	// Cross-year OTS spanning leap boundary: 2024-11-15 +3M -> days split 2024 leap / 2025 common.
	lot := bonds.BondLot{
		EmissionCode: "OTSX", SeriesType: bonds.SeriesOTS, PurchaseDate: d("2024-11-15"),
		Quantity: 1, FirstPeriodRateBps: 300,
	}
	val := bonds.ValuateBondLot(lot, d("2025-02-15"), nil, nil)
	eq(t, "cross-year gross", val.GrossValueMinor, int64(10_076)) // 47/366 + 45/365 -> 75.51 -> 76
	eq(t, "cross-year matured", val.IsMatured, true)
}

func TestEarlyFeeCappedAtAccrued(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "EDO1034", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-10-15"),
		Quantity: 10, FirstPeriodRateBps: 655, MarginBps: 200, EarlyRedemptionFeeMinor: 300,
	}
	val := bonds.ValuateBondLot(lot, d("2024-10-25"), nil, nil)
	eq(t, "unpaid", val.UnpaidInterestPerBondMinor, int64(18))
	eq(t, "fee_per_bond", val.EffectiveFeePerBondMinor, int64(18))
	eq(t, "fee", val.EffectiveFeeMinor, int64(180))
	eq(t, "belka", val.BelkaTaxMinor, int64(0))
	eq(t, "early_net", val.EarlyRedemptionNetValueMinor, int64(100_000))
}

func TestEDOMissingCPIFreezes(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "EDO0334", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-03-15"),
		Quantity: 10, FirstPeriodRateBps: 680, MarginBps: 200, EarlyRedemptionFeeMinor: 200,
	}
	val := bonds.ValuateBondLot(lot, d("2026-09-15"), map[string]int64{"2025-01": 490}, nil)
	eq(t, "has_missing", val.HasMissingCPI, true)
	eq(t, "missing count", int64(len(val.MissingCPIPeriods)), int64(1))
	eq(t, "missing period", val.MissingCPIPeriods[0].PeriodNo, int64(3))
	eq(t, "missing ym", val.MissingCPIPeriods[0].RequiredYearMonth, "2026-01")
	eq(t, "effective", val.EffectiveValuationDate.Format("2006-01-02"), "2026-03-15")
	eq(t, "unpaid", val.UnpaidInterestPerBondMinor, int64(1_417))

	valOverride := bonds.ValuateBondLot(lot, d("2026-09-15"), map[string]int64{"2025-01": 490}, map[int64]int64{3: 540})
	eq(t, "override has_missing", valOverride.HasMissingCPI, false)
	eq(t, "override effective", valOverride.EffectiveValuationDate.Format("2006-01-02"), "2026-09-15")
}

func TestEDODflationFloor(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "EDO0334", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-03-15"),
		Quantity: 1, FirstPeriodRateBps: 680, MarginBps: 200, EarlyRedemptionFeeMinor: 200,
	}
	val := bonds.ValuateBondLot(lot, d("2026-03-15"), map[string]int64{"2025-01": -150}, nil)
	if val.Periods[1].RateBps == nil {
		t.Fatal("period2 rate nil")
	}
	eq(t, "rate", *val.Periods[1].RateBps, int64(200))
	eq(t, "accrued", val.Periods[1].AccruedInterestMinor, int64(214))
}

func TestCalendarAndDefaultFeeHelpers(t *testing.T) {
	eq(t, "add_months jan31", bonds.AddMonths(d("2025-01-31"), 1).Format("2006-01-02"), "2025-02-28")
	eq(t, "add_months leap", bonds.AddMonths(d("2024-01-31"), 1).Format("2006-01-02"), "2024-02-29")
	eq(t, "add_years feb29", bonds.AddYears(d("2024-02-29"), 1).Format("2006-01-02"), "2025-02-28")
	eq(t, "add_years feb29+4", bonds.AddYears(d("2024-02-29"), 4).Format("2006-01-02"), "2028-02-29")
	eq(t, "required_cpi mar", bonds.RequiredCPIYearMonth(d("2025-03-15")), "2025-01")
	eq(t, "required_cpi jan", bonds.RequiredCPIYearMonth(d("2025-01-10")), "2024-11")
	eq(t, "fee OTS old", bonds.DefaultEarlyRedemptionFeeMinor(bonds.SeriesOTS, d("2024-08-31")), int64(0))
	eq(t, "fee TOS old", bonds.DefaultEarlyRedemptionFeeMinor(bonds.SeriesTOS, d("2024-08-31")), int64(70))
	eq(t, "fee TOS new", bonds.DefaultEarlyRedemptionFeeMinor(bonds.SeriesTOS, d("2024-09-01")), int64(100))
	eq(t, "fee EDO old", bonds.DefaultEarlyRedemptionFeeMinor(bonds.SeriesEDO, d("2024-08-31")), int64(200))
	eq(t, "fee EDO new", bonds.DefaultEarlyRedemptionFeeMinor(bonds.SeriesEDO, d("2024-09-01")), int64(300))
}

func TestPartialRedemptionAndSeriesConsistency(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "TOS1027", SeriesType: bonds.SeriesTOS, PurchaseDate: d("2024-10-15"),
		Quantity: 100, FirstPeriodRateBps: 595, EarlyRedemptionFeeMinor: 100,
		Redemptions: []bonds.BondRedemption{{
			RedemptionDate: d("2025-10-20"), RedemptionType: bonds.RedemptionEarly, Quantity: 40,
		}},
	}
	before := bonds.ValuateBondLot(lot, d("2025-10-19"), nil, nil)
	after := bonds.ValuateBondLot(lot, d("2025-10-20"), nil, nil)
	eq(t, "before qty", before.RemainingQuantity, int64(100))
	eq(t, "after qty", after.RemainingQuantity, int64(60))

	series := bonds.GenerateBondSeries(lot, d("2025-10-15"), d("2025-10-25"), nil, nil)
	eq(t, "series len", int64(len(series)), int64(11))
	byDate := map[string]bonds.BondSeriesPoint{}
	for _, pt := range series {
		byDate[pt.Date.Format("2006-01-02")] = pt
	}
	for _, check := range []string{"2025-10-15", "2025-10-19", "2025-10-20", "2025-10-25"} {
		v := bonds.ValuateBondLot(lot, d(check), nil, nil)
		pt := byDate[check]
		eq(t, check+" qty", pt.RemainingQuantity, v.RemainingQuantity)
		eq(t, check+" gross", pt.GrossValueMinor, v.GrossValueMinor)
		eq(t, check+" net", pt.EarlyRedemptionNetValueMinor, v.EarlyRedemptionNetValueMinor)
		eq(t, check+" profit", pt.NetProfitMinor, v.NetProfitMinor)
	}
}

func TestGeneratePortfolioBondSeries(t *testing.T) {
	lotA := bonds.BondLot{
		ID: 1, EmissionCode: "TOS1027", SeriesType: bonds.SeriesTOS, PurchaseDate: d("2024-10-15"),
		Quantity: 100, FirstPeriodRateBps: 595, EarlyRedemptionFeeMinor: 100,
	}
	lotB := bonds.BondLot{
		ID: 2, EmissionCode: "OTS0725", SeriesType: bonds.SeriesOTS, PurchaseDate: d("2025-04-15"),
		Quantity: 50, FirstPeriodRateBps: 300,
	}
	eq(t, "empty", int64(len(bonds.GeneratePortfolioBondSeries(nil, d("2025-07-15"), nil, nil))), int64(0))
	eq(t, "before purchase", int64(len(bonds.GeneratePortfolioBondSeries([]bonds.BondLot{lotA, lotB}, d("2024-10-01"), nil, nil))), int64(0))

	series := bonds.GeneratePortfolioBondSeries([]bonds.BondLot{lotA, lotB}, d("2025-07-15"), nil, nil)
	eq(t, "first", series[0].Date.Format("2006-01-02"), "2024-10-15")
	eq(t, "last", series[len(series)-1].Date.Format("2006-01-02"), "2025-07-15")
	byDate := map[string]bonds.BondSeriesPoint{}
	for _, pt := range series {
		byDate[pt.Date.Format("2006-01-02")] = pt
	}
	valA := bonds.ValuateBondLot(lotA, d("2025-04-14"), nil, nil)
	eq(t, "before B cost", byDate["2025-04-14"].CostBasisMinor, valA.CostBasisMinor)
	eq(t, "before B net", byDate["2025-04-14"].EarlyRedemptionNetValueMinor, valA.EarlyRedemptionNetValueMinor)
	valAEnd := bonds.ValuateBondLot(lotA, d("2025-07-15"), nil, nil)
	valBEnd := bonds.ValuateBondLot(lotB, d("2025-07-15"), nil, nil)
	end := byDate["2025-07-15"]
	eq(t, "end cost", end.CostBasisMinor, valAEnd.CostBasisMinor+valBEnd.CostBasisMinor)
	eq(t, "end gross", end.GrossValueMinor, valAEnd.GrossValueMinor+valBEnd.GrossValueMinor)
	eq(t, "end net", end.EarlyRedemptionNetValueMinor, valAEnd.EarlyRedemptionNetValueMinor+valBEnd.EarlyRedemptionNetValueMinor)
	eq(t, "end profit", end.NetProfitMinor, end.EarlyRedemptionNetValueMinor-end.CostBasisMinor)
}

func TestBuildBondCPIMapPreliminaryJanuary(t *testing.T) {
	m := bonds.BuildBondCPIMap([]bonds.CPIMonthlyRow{
		{YearMonth: "2025-01", YoyBps: 490, Notes: "GUS DBW"},
		{YearMonth: "2026-01", YoyBps: 210, Notes: "gus dbw"},
		{YearMonth: "2025-02", YoyBps: 490, Notes: "GUS DBW"},
		{YearMonth: "2024-01", YoyBps: 400, Notes: ""},
		{YearMonth: "2023-01", YoyBps: 1600, Notes: "Manual override"},
		{YearMonth: "2027-01", YoyBps: 250, Notes: "GUS DBW"},
		{YearMonth: " 2022-01 ", YoyBps: 940, Notes: "  GUS DBW "},
	})
	eq(t, "2025-01", m["2025-01"], int64(530))
	eq(t, "2025-01 prelim table", m["2025-01"], bonds.MFPreliminaryJanCPIBps["2025-01"])
	eq(t, "2026-01", m["2026-01"], int64(220))
	eq(t, "2025-02", m["2025-02"], int64(490))
	eq(t, "2024-01 manual", m["2024-01"], int64(400))
	eq(t, "2023-01 manual", m["2023-01"], int64(1600))
	eq(t, "2027-01 unknown prelim", m["2027-01"], int64(250))
	eq(t, "2022-01 trimmed", m["2022-01"], int64(920))
}

func TestMarchStartEDOPreliminaryJanuaryRates(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "EDO0334", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-03-08"),
		Quantity: 25, FirstPeriodRateBps: 680, MarginBps: 150, EarlyRedemptionFeeMinor: 200,
	}
	cpiMap := bonds.BuildBondCPIMap([]bonds.CPIMonthlyRow{
		{YearMonth: "2025-01", YoyBps: 490, Notes: "GUS DBW"},
		{YearMonth: "2026-01", YoyBps: 210, Notes: "GUS DBW"},
	})
	val := bonds.ValuateBondLot(lot, d("2026-09-08"), cpiMap, nil)
	eq(t, "has_missing", val.HasMissingCPI, false)
	if val.Periods[0].RateBps == nil {
		t.Fatal("p0 rate nil")
	}
	eq(t, "p0 rate", *val.Periods[0].RateBps, int64(680))
	eq(t, "p1 cpi", *val.Periods[1].CPIYoyBps, int64(530))
	eq(t, "p1 rate", *val.Periods[1].RateBps, int64(680))
	eq(t, "p2 cpi", *val.Periods[2].CPIYoyBps, int64(220))
	eq(t, "p2 rate", *val.Periods[2].RateBps, int64(370))
}

func TestManualJanuaryOverrideVerbatimVsGUSPrelim(t *testing.T) {
	// Manual 2025-01 carries revised 490 (not prelim 530) -> Y2 rate 490+150=640.
	lot := bonds.BondLot{
		EmissionCode: "EDO0334", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-03-08"),
		Quantity: 25, FirstPeriodRateBps: 680, MarginBps: 150, EarlyRedemptionFeeMinor: 200,
	}
	manual := bonds.BuildBondCPIMap([]bonds.CPIMonthlyRow{
		{YearMonth: "2025-01", YoyBps: 490, Notes: "Manual override"},
	})
	val := bonds.ValuateBondLot(lot, d("2025-09-08"), manual, nil)
	eq(t, "manual cpi", *val.Periods[1].CPIYoyBps, int64(490))
	eq(t, "manual rate", *val.Periods[1].RateBps, int64(640))
}

func TestBelkaRoundingCeilingAndExempt(t *testing.T) {
	eq(t, "ceil 7.125 -> 713 minor? base 3750*19%", bonds.ComputeBelkaTaxMinor(3750, bonds.TaxStandard), int64(713))
	eq(t, "exact", bonds.ComputeBelkaTaxMinor(100, bonds.TaxStandard), int64(19))
	eq(t, "ceil fraction", bonds.ComputeBelkaTaxMinor(101, bonds.TaxStandard), int64(20)) // 19.19 -> 20
	eq(t, "ike", bonds.ComputeBelkaTaxMinor(3750, bonds.TaxIKE), int64(0))
	eq(t, "ikze", bonds.ComputeBelkaTaxMinor(3750, bonds.TaxIKZE), int64(0))
	eq(t, "zero base", bonds.ComputeBelkaTaxMinor(0, bonds.TaxStandard), int64(0))
	eq(t, "negative base", bonds.ComputeBelkaTaxMinor(-500, bonds.TaxStandard), int64(0))
	eq(t, "oki taxed", bonds.ComputeBelkaTaxMinor(3750, bonds.TaxOKI), int64(713))
}

func TestValuationBeforePurchaseAndFullyRedeemed(t *testing.T) {
	lot := bonds.BondLot{
		EmissionCode: "TOS1027", SeriesType: bonds.SeriesTOS, PurchaseDate: d("2024-10-15"),
		Quantity: 10, FirstPeriodRateBps: 595, EarlyRedemptionFeeMinor: 100,
		Redemptions: []bonds.BondRedemption{{
			RedemptionDate: d("2025-01-15"), RedemptionType: bonds.RedemptionEarly, Quantity: 10,
		}},
	}
	before := bonds.ValuateBondLot(lot, d("2024-10-01"), nil, nil)
	eq(t, "before qty", before.RemainingQuantity, int64(0))
	eq(t, "before gross", before.GrossValueMinor, int64(0))
	after := bonds.ValuateBondLot(lot, d("2025-01-15"), nil, nil)
	eq(t, "after qty", after.RemainingQuantity, int64(0))
	if after.ProjectedMaturityNetValueMinor == nil || *after.ProjectedMaturityNetValueMinor != 0 {
		t.Errorf("projected after full redemption = %v, want 0", after.ProjectedMaturityNetValueMinor)
	}
}

// TestBondLotEvaluatorMatchesFullValuation pins the light evaluator to the
// full grosz-exact valuation (IncludeMaturityProjection=false) across series
// types, wrappers, redemptions, missing CPI, and boundary dates.
func TestBondLotEvaluatorMatchesFullValuation(t *testing.T) {
	cpi := map[string]int64{
		"2024-01": 390, "2024-07": 420, "2025-01": 530, "2025-07": 450,
		"2026-01": 220, "2026-07": 310, "2027-01": 280, "2027-07": 290,
		"2028-01": 260, "2029-01": 240, "2030-01": 230, "2031-01": 230, "2032-01": 220, "2033-01": 220,
	}
	lots := []bonds.BondLot{
		{EmissionCode: "EDO0334", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-03-15"), Quantity: 80,
			PurchasePriceMinor: 10_000, TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 680, MarginBps: 200, EarlyRedemptionFeeMinor: 200},
		{EmissionCode: "EDO0135IKE", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2025-01-10"), Quantity: 50,
			PurchasePriceMinor: 9_990, TaxWrapper: bonds.TaxIKE, FirstPeriodRateBps: 660, MarginBps: 200, EarlyRedemptionFeeMinor: 300,
			Redemptions: []bonds.BondRedemption{{RedemptionDate: d("2026-02-10"), RedemptionType: bonds.RedemptionEarly, Quantity: 20}}},
		{EmissionCode: "TOS1027", SeriesType: bonds.SeriesTOS, PurchaseDate: d("2024-10-15"), Quantity: 100,
			TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 595, EarlyRedemptionFeeMinor: 100},
		{EmissionCode: "OTS0725", SeriesType: bonds.SeriesOTS, PurchaseDate: d("2025-04-15"), Quantity: 50,
			TaxWrapper: bonds.TaxStandard, FirstPeriodRateBps: 300, EarlyRedemptionFeeMinor: 0},
		{EmissionCode: "EDOFEB", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-02-29"), Quantity: 7,
			TaxWrapper: bonds.TaxOKI, FirstPeriodRateBps: 650, MarginBps: 150, EarlyRedemptionFeeMinor: 200},
	}
	overrides := map[int64]int64{3: 777}
	dates := []string{
		"2024-02-28", "2024-02-29", "2024-03-01", "2024-03-15", "2024-10-15", "2025-01-10",
		"2025-04-15", "2025-07-14", "2025-07-15", "2025-12-31", "2026-02-10", "2026-03-15",
		"2027-10-15", "2028-02-29", "2030-01-01", "2034-03-15", "2035-01-01",
	}
	for _, lot := range lots {
		for _, ov := range []map[int64]int64{nil, overrides} {
			opts := bonds.ValuateOptions{CPIMonthly: cpi, PeriodRateOverrides: ov, IncludeMaturityProjection: false}
			ev := bonds.NewBondLotEvaluator(lot, opts)
			for _, ds := range dates {
				want := bonds.ValuateBondLotWithOptions(lot, d(ds), opts)
				got := ev.Valuate(d(ds))
				label := lot.EmissionCode + "@" + ds
				if got.RemainingQuantity != want.RemainingQuantity || got.CostBasisMinor != want.CostBasisMinor ||
					got.EarlyRedemptionNetValueMinor != want.EarlyRedemptionNetValueMinor ||
					got.HasMissingCPI != want.HasMissingCPI || got.IsMatured != want.IsMatured {
					t.Errorf("%s light=%+v want qty=%d cost=%d net=%d missing=%v matured=%v",
						label, got, want.RemainingQuantity, want.CostBasisMinor, want.EarlyRedemptionNetValueMinor, want.HasMissingCPI, want.IsMatured)
				}
			}
		}
	}
	// Missing CPI: no rows at all -> EDO freezes at period 2 start.
	lot := lots[0]
	ev := bonds.NewBondLotEvaluator(lot, bonds.ValuateOptions{IncludeMaturityProjection: false})
	for _, ds := range []string{"2024-03-15", "2025-03-14", "2025-03-15", "2025-03-16", "2026-01-01", "2034-03-15"} {
		want := bonds.ValuateBondLotWithOptions(lot, d(ds), bonds.ValuateOptions{IncludeMaturityProjection: false})
		got := ev.Valuate(d(ds))
		if got.EarlyRedemptionNetValueMinor != want.EarlyRedemptionNetValueMinor || got.HasMissingCPI != want.HasMissingCPI || got.IsMatured != want.IsMatured {
			t.Errorf("missingCPI %s light=%+v want net=%d missing=%v matured=%v", ds, got, want.EarlyRedemptionNetValueMinor, want.HasMissingCPI, want.IsMatured)
		}
	}
}
