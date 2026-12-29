package db_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

const legacyGetLatestEffectivePricesAsOf = `
WITH latest_manual AS (
    SELECT manual_prices.instrument_id, MAX(manual_prices.price_date) AS price_date
    FROM manual_prices
    WHERE manual_prices.price_date <= ?
    GROUP BY manual_prices.instrument_id
),
latest_market AS (
    SELECT market_prices.instrument_id, MAX(market_prices.price_date) AS price_date
    FROM market_prices
    WHERE market_prices.price_date <= ?
    GROUP BY market_prices.instrument_id
),
latest_dates AS (
    SELECT both.instrument_id, MAX(both.price_date) AS price_date
    FROM (
        SELECT instrument_id, price_date FROM latest_manual
        UNION ALL
        SELECT instrument_id, price_date FROM latest_market
    ) AS both
    GROUP BY both.instrument_id
)
SELECT
    d.instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    CAST(d.price_date AS TEXT) AS price_date,
    COALESCE(mp.price_micros, mk.close_micros) AS price_micros,
    COALESCE(mp.currency, mk.currency) AS currency,
    CASE WHEN mp.id IS NOT NULL THEN 'MANUAL' ELSE mk.source END AS source,
    CASE WHEN mp.id IS NOT NULL THEN 1 ELSE 0 END AS is_manual
FROM latest_dates d
JOIN instruments i ON i.id = d.instrument_id
LEFT JOIN manual_prices mp
    ON mp.instrument_id = d.instrument_id AND mp.price_date = d.price_date
LEFT JOIN market_prices mk
    ON mk.instrument_id = d.instrument_id AND mk.price_date = d.price_date
ORDER BY i.ticker COLLATE NOCASE ASC, i.exchange_mic ASC, d.instrument_id ASC`

func TestGetLatestEffectivePricesAsOfParity(t *testing.T) {
	ctx := context.Background()
	mgr, err := db.Open(filepath.Join(t.TempDir(), "prices.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	if _, err := db.ApplySchema(ctx, mgr.DB()); err != nil {
		t.Fatalf("apply schema: %v", err)
	}

	insertInst := func(mic, ticker, currency string) int64 {
		t.Helper()
		var id int64
		if err := mgr.DB().QueryRowContext(ctx, `
			INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency)
			VALUES (?, ?, ?, 'EQUITY', ?)
			RETURNING id`, mic, ticker, ticker, currency).Scan(&id); err != nil {
			t.Fatalf("insert instrument %s/%s: %v", mic, ticker, err)
		}
		return id
	}
	insertMarket := func(instID int64, date string, micros int64, currency, source string) {
		t.Helper()
		if _, err := mgr.DB().ExecContext(ctx, `
			INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source)
			VALUES (?, ?, ?, ?, ?)`, instID, date, micros, currency, source); err != nil {
			t.Fatalf("insert market price: %v", err)
		}
	}
	insertManual := func(instID int64, date string, micros int64, currency string) {
		t.Helper()
		if _, err := mgr.DB().ExecContext(ctx, `
			INSERT INTO manual_prices (instrument_id, price_date, price_micros, currency)
			VALUES (?, ?, ?, ?)`, instID, date, micros, currency); err != nil {
			t.Fatalf("insert manual price: %v", err)
		}
	}

	idTie := insertInst("XWAR", "aaa", "PLN")
	insertMarket(idTie, "2024-06-01", 100_000_000, "PLN", "YFINANCE")
	insertManual(idTie, "2024-06-01", 111_000_000, "EUR")
	insertMarket(idTie, "2024-06-15", 999_000_000, "PLN", "YFINANCE")

	idNewerMarket := insertInst("XNAS", "AAA", "USD")
	insertManual(idNewerMarket, "2024-05-01", 200_000_000, "USD")
	insertMarket(idNewerMarket, "2024-06-02", 222_000_000, "USD", "YFINANCE")
	insertManual(idNewerMarket, "2024-06-20", 888_000_000, "USD")

	idNewerManual := insertInst("XWAR", "bbb", "PLN")
	insertMarket(idNewerManual, "2024-05-10", 300_000_000, "PLN", "YFINANCE")
	insertManual(idNewerManual, "2024-06-03", 333_000_000, "PLN")

	idMarketOnly := insertInst("XETR", "ccc", "EUR")
	insertMarket(idMarketOnly, "2024-05-20", 444_000_000, "EUR", "YFINANCE")

	idManualOnly := insertInst("XWAR", "ddd", "PLN")
	insertManual(idManualOnly, "2024-05-21", 555_000_000, "PLN")

	_ = insertInst("XWAR", "empty", "PLN")

	idFutureOnly := insertInst("XWAR", "future", "PLN")
	insertMarket(idFutureOnly, "2024-07-01", 666_000_000, "PLN", "YFINANCE")
	insertManual(idFutureOnly, "2024-07-02", 777_000_000, "PLN")

	asOf := "2024-06-10"
	q := sqlcdb.New(mgr.DB())
	got, err := q.GetLatestEffectivePricesAsOf(ctx, sqlcdb.GetLatestEffectivePricesAsOfParams{
		PriceDate:   asOf,
		PriceDate_2: asOf,
	})
	if err != nil {
		t.Fatalf("GetLatestEffectivePricesAsOf: %v", err)
	}

	want := []sqlcdb.GetLatestEffectivePricesAsOfRow{
		{
			InstrumentID:     idNewerMarket,
			InstrumentTicker: "AAA",
			InstrumentMic:    "XNAS",
			PriceDate:        "2024-06-02",
			PriceMicros:      222_000_000,
			Currency:         "USD",
			Source:           "YFINANCE",
			IsManual:         0,
		},
		{
			InstrumentID:     idTie,
			InstrumentTicker: "aaa",
			InstrumentMic:    "XWAR",
			PriceDate:        "2024-06-01",
			PriceMicros:      111_000_000,
			Currency:         "EUR",
			Source:           "MANUAL",
			IsManual:         1,
		},
		{
			InstrumentID:     idNewerManual,
			InstrumentTicker: "bbb",
			InstrumentMic:    "XWAR",
			PriceDate:        "2024-06-03",
			PriceMicros:      333_000_000,
			Currency:         "PLN",
			Source:           "MANUAL",
			IsManual:         1,
		},
		{
			InstrumentID:     idMarketOnly,
			InstrumentTicker: "ccc",
			InstrumentMic:    "XETR",
			PriceDate:        "2024-05-20",
			PriceMicros:      444_000_000,
			Currency:         "EUR",
			Source:           "YFINANCE",
			IsManual:         0,
		},
		{
			InstrumentID:     idManualOnly,
			InstrumentTicker: "ddd",
			InstrumentMic:    "XWAR",
			PriceDate:        "2024-05-21",
			PriceMicros:      555_000_000,
			Currency:         "PLN",
			Source:           "MANUAL",
			IsManual:         1,
		},
	}

	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	legacyRows, err := mgr.DB().QueryContext(ctx, legacyGetLatestEffectivePricesAsOf, asOf, asOf)
	if err != nil {
		t.Fatalf("legacy query: %v", err)
	}
	defer func() { _ = legacyRows.Close() }()
	var legacy []sqlcdb.GetLatestEffectivePricesAsOfRow
	for legacyRows.Next() {
		var r sqlcdb.GetLatestEffectivePricesAsOfRow
		if err := legacyRows.Scan(
			&r.InstrumentID,
			&r.InstrumentTicker,
			&r.InstrumentMic,
			&r.PriceDate,
			&r.PriceMicros,
			&r.Currency,
			&r.Source,
			&r.IsManual,
		); err != nil {
			t.Fatalf("scan legacy row: %v", err)
		}
		legacy = append(legacy, r)
	}
	if err := legacyRows.Err(); err != nil {
		t.Fatalf("legacy rows err: %v", err)
	}
	if len(got) != len(legacy) {
		t.Fatalf("len(got) = %d, len(legacy) = %d", len(got), len(legacy))
	}
	for i := range legacy {
		if got[i] != legacy[i] {
			t.Errorf("row[%d] mismatch vs legacy: got %+v, legacy %+v", i, got[i], legacy[i])
		}
	}
}

func seedPriceBenchmarkDB(b *testing.B) (*db.DBManager, string) {
	b.Helper()
	ctx := context.Background()
	mgr, err := db.Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatalf("open bench db: %v", err)
	}
	b.Cleanup(func() { _ = mgr.Close() })
	if _, err := db.ApplySchema(ctx, mgr.DB()); err != nil {
		b.Fatalf("apply schema: %v", err)
	}

	tx, err := mgr.DB().BeginTx(ctx, nil)
	if err != nil {
		b.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	const instruments = 100
	const tradingDays = 2500
	start := time.Date(2016, 1, 4, 0, 0, 0, 0, time.UTC)
	dates := make([]string, tradingDays)
	for d := 0; d < tradingDays; d++ {
		dates[d] = start.AddDate(0, 0, d).Format("2006-01-02")
	}

	instStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency)
		VALUES ('XWAR', ?, ?, 'EQUITY', 'PLN') RETURNING id`)
	if err != nil {
		b.Fatalf("prepare instrument stmt: %v", err)
	}
	defer func() { _ = instStmt.Close() }()

	mktStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source)
		VALUES (?, ?, ?, 'PLN', 'YFINANCE')`)
	if err != nil {
		b.Fatalf("prepare market stmt: %v", err)
	}
	defer func() { _ = mktStmt.Close() }()

	manStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO manual_prices (instrument_id, price_date, price_micros, currency)
		VALUES (?, ?, ?, 'PLN')`)
	if err != nil {
		b.Fatalf("prepare manual stmt: %v", err)
	}
	defer func() { _ = manStmt.Close() }()

	for i := 0; i < instruments; i++ {
		var id int64
		ticker := fmt.Sprintf("T%03d", i)
		if err := instStmt.QueryRowContext(ctx, ticker, ticker).Scan(&id); err != nil {
			b.Fatalf("insert instrument: %v", err)
		}
		for d, date := range dates {
			if _, err := mktStmt.ExecContext(ctx, id, date, int64(1_000_000+i*1000+d)); err != nil {
				b.Fatalf("insert market price: %v", err)
			}
			if i%5 == 0 && d%250 == 0 {
				if _, err := manStmt.ExecContext(ctx, id, date, int64(2_000_000+i*1000+d)); err != nil {
					b.Fatalf("insert manual price: %v", err)
				}
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "ANALYZE"); err != nil {
		b.Fatalf("analyze: %v", err)
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit: %v", err)
	}
	return mgr, dates[tradingDays-10]
}

func BenchmarkGetLatestEffectivePrices(b *testing.B) {
	mgr, asOf := seedPriceBenchmarkDB(b)
	ctx := context.Background()
	q := sqlcdb.New(mgr.DB())

	b.Run("legacy_group_by", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows, err := mgr.DB().QueryContext(ctx, legacyGetLatestEffectivePricesAsOf, asOf, asOf)
			if err != nil {
				b.Fatalf("legacy query: %v", err)
			}
			var count int
			for rows.Next() {
				var r sqlcdb.GetLatestEffectivePricesAsOfRow
				if err := rows.Scan(
					&r.InstrumentID,
					&r.InstrumentTicker,
					&r.InstrumentMic,
					&r.PriceDate,
					&r.PriceMicros,
					&r.Currency,
					&r.Source,
					&r.IsManual,
				); err != nil {
					b.Fatalf("scan: %v", err)
				}
				count++
			}
			if err := rows.Close(); err != nil {
				b.Fatalf("close: %v", err)
			}
			if count != 100 {
				b.Fatalf("count = %d, want 100", count)
			}
		}
	})

	b.Run("indexed_seeks", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows, err := q.GetLatestEffectivePricesAsOf(ctx, sqlcdb.GetLatestEffectivePricesAsOfParams{
				PriceDate:   asOf,
				PriceDate_2: asOf,
			})
			if err != nil {
				b.Fatalf("new query: %v", err)
			}
			if len(rows) != 100 {
				b.Fatalf("len(rows) = %d, want 100", len(rows))
			}
		}
	})
}
