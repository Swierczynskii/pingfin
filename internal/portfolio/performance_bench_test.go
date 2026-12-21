package portfolio

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func benchDate(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return dateOnly(t)
}

func benchPerformanceFixture() ([]txRow, map[int64]priceHistory, *fxConverter, time.Time) {
	start := benchDate("2024-01-01")
	asOf := benchDate("2024-12-31")
	var txs []txRow
	history := map[int64]priceHistory{}
	for inst := int64(1); inst <= 5; inst++ {
		id := inst
		// Monthly buys over the year.
		for m := 0; m < 12; m++ {
			day := start.AddDate(0, m, 0)
			qty := decimal.NewFromInt(10)
			txs = append(txs, txRow{
				id:           int64(m*10 + int(inst)),
				accountID:    1,
				accountName:  "Bench",
				taxWrapper:   "STANDARD",
				instrumentID: &id,
				txType:       "BUY",
				tradeDate:    day,
				quantity:     qty,
				unitPrice:    decimal.NewFromInt(100 + inst*10),
				grossAmount:  decimal.NewFromInt((10 + inst*10) * 10),
				currency:     "PLN",
			})
		}
		// Daily prices for the year.
		h := priceHistory{}
		for day := start; !day.After(asOf); day = day.AddDate(0, 0, 1) {
			h.dates = append(h.dates, day)
			h.vals = append(h.vals, pricePoint{price: decimal.NewFromInt(100 + inst*10), currency: "PLN"})
		}
		history[inst] = h
	}
	// One sell to exercise lot consumption.
	sellInst := int64(1)
	txs = append(txs, txRow{
		id: 9999, accountID: 1, accountName: "Bench", taxWrapper: "STANDARD",
		instrumentID: &sellInst, txType: "SELL", tradeDate: benchDate("2024-06-01"),
		quantity: decimal.NewFromInt(5), unitPrice: decimal.NewFromInt(120),
		grossAmount: decimal.NewFromInt(600), currency: "PLN",
	})
	fx := newFXConverter(map[string]fxSeries{}, nil)
	return txs, history, fx, asOf
}

// BenchmarkBuildPerformanceSeries benchmarks the performance-series
// path. Since pin-nmfr, the series is built inside replayLedger with
// running qty/cost aggregates (the old standalone
// buildPerformanceSeries double-replay was deleted), so the benchmark
// targets that shared replay directly.
func BenchmarkBuildPerformanceSeries(b *testing.B) {
	txs, history, fx, asOf := benchPerformanceFixture()
	d := &reportData{fx: fx, txs: txs, splits: map[int64][]splitEvent{}, priceHistory: history}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _, pts := replayLedger(d, CurrencyPLN, asOf, true)
		if len(pts) == 0 {
			b.Fatal("no points")
		}
	}
}
