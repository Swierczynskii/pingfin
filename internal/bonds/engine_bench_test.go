package bonds_test

import (
	"testing"

	"pingfin/internal/bonds"
)

var benchBondSink bonds.BondLightValuation

func BenchmarkBondLotEvaluator(b *testing.B) {
	cpi := map[string]int64{
		"2025-01": 490, "2026-01": 340, "2027-01": 280, "2028-01": 300,
		"2029-01": 300, "2030-01": 300, "2031-01": 300, "2032-01": 300, "2033-01": 300,
	}
	lot := bonds.BondLot{
		EmissionCode: "EDO0334", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-03-15"),
		Quantity: 80, PurchasePriceMinor: 10_000, TaxWrapper: bonds.TaxStandard,
		FirstPeriodRateBps: 680, MarginBps: 200, EarlyRedemptionFeeMinor: 200,
	}
	ev := bonds.NewBondLotEvaluator(lot, bonds.ValuateOptions{CPIMonthly: cpi})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Fresh valuations across the first (in-progress) years.
		for m := 0; m < 12; m++ {
			benchBondSink = ev.Valuate(d("2025-06-15").AddDate(0, m, 0))
		}
	}
}
