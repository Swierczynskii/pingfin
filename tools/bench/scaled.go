package main

import (
	"fmt"
	"math/rand"
	"time"

	"pingfin/internal/db"
)

// scaledParams controls generateScaledFixture. Defaults implement the
// ticket's scaled fixture: 5y daily prices x 20 instruments, 500+
// transactions, 20 bond lots. Tests use a tiny parameter set.
type scaledParams struct {
	instruments  int
	days         int // calendar days of price/FX history
	transactions int // total rows inserted into transactions
	bondLots     int
	end          time.Time
}

func defaultScaledParams() scaledParams {
	return scaledParams{
		instruments:  20,
		days:         5 * 365,
		transactions: 620,
		bondLots:     20,
		end:          time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
	}
}

// generateScaledFixture creates a deterministic, realistic PingFin
// database at path (schema applied first). Deterministic: rand seeded
// with 42 and all dates derive from params.end.
func generateScaledFixture(path string, p scaledParams) error {
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		return err
	}
	defer func() { _ = mgr.Close() }()

	rng := rand.New(rand.NewSource(42))
	start := p.end.AddDate(0, 0, -(p.days - 1))
	dateAt := func(i int) string { return start.AddDate(0, 0, i).Format("2006-01-02") }

	raw := mgr.DB()
	tx, err := raw.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Accounts: 2 brokerage (PLN/USD), 1 cash EUR, 1 bond account.
	accounts := []struct {
		name, broker, typ, ccy string
	}{
		{"Bench Broker PLN", "BOSSA", "BROKERAGE", "PLN"},
		{"Bench Broker USD", "XTB", "BROKERAGE", "USD"},
		{"Bench Cash EUR", "Manual", "CASH", "EUR"},
		{"Bench Bonds", "Treasury", "BOND", "PLN"},
	}
	acctStmt, err := tx.Prepare(`INSERT INTO accounts (name, broker, account_type, currency) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	accountIDs := make([]int64, len(accounts))
	for i, a := range accounts {
		res, err := acctStmt.Exec(a.name, a.broker, a.typ, a.ccy)
		if err != nil {
			return fmt.Errorf("insert account: %w", err)
		}
		id, _ := res.LastInsertId()
		accountIDs[i] = id
	}
	_ = acctStmt.Close()

	// Instruments with per-instrument base price (micros), currency, class.
	classes := []string{"EQUITY", "ETF", "BOND_ETF", "REIT", "COMMODITY"}
	ccys := []string{"PLN", "USD", "EUR", "PLN"}
	instStmt, err := tx.Prepare(`INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	baseMicros := make([]int64, p.instruments)
	instCcy := make([]string, p.instruments)
	for i := range p.instruments {
		ticker := fmt.Sprintf("BENCH%02d", i+1)
		mic := []string{"XWBO", "XNAS", "XETR", "XLON"}[i%4]
		ccy := ccys[i%len(ccys)]
		instCcy[i] = ccy
		baseMicros[i] = int64(5000+i*1373) * 1_000_000 // 5,000..31,000 major
		if _, err := instStmt.Exec(mic, ticker, "Bench Instrument "+ticker, classes[i%len(classes)], ccy); err != nil {
			return fmt.Errorf("insert instrument: %w", err)
		}
	}
	_ = instStmt.Close()

	// FX rates: USD & EUR daily vs PLN.
	fxStmt, err := tx.Prepare(`INSERT INTO fx_rates (rate_date, currency, rate_e6) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	for d := 0; d < p.days; d++ {
		if _, err := fxStmt.Exec(dateAt(d), "USD", 4_000_000+d*10); err != nil {
			return fmt.Errorf("insert fx USD: %w", err)
		}
		if _, err := fxStmt.Exec(dateAt(d), "EUR", 4_300_000+d*10); err != nil {
			return fmt.Errorf("insert fx EUR: %w", err)
		}
	}
	_ = fxStmt.Close()

	// Market prices: daily close per instrument (deterministic walk).
	priceStmt, err := tx.Prepare(`INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, ?, ?, ?, 'STOOQ')`)
	if err != nil {
		return err
	}
	drift := make([]int64, p.instruments)
	priceAt := func(inst, day int) int64 {
		drift[inst] += int64(rng.Intn(201)-100) * 1000
		v := baseMicros[inst] + drift[inst] + int64(day)*100
		if v < 1_000_000 {
			v = 1_000_000
		}
		return v
	}
	for d := 0; d < p.days; d++ {
		for inst := range p.instruments {
			if _, err := priceStmt.Exec(inst+1, dateAt(d), priceAt(inst, d), instCcy[inst]); err != nil {
				return fmt.Errorf("insert price: %w", err)
			}
		}
	}
	_ = priceStmt.Close()

	// Transactions: deposits, buys, sells, dividends.
	txStmt, err := tx.Prepare(`INSERT INTO transactions
		(account_id, instrument_id, tx_type, trade_date, settlement_date, quantity_e8,
		 unit_price_micros, gross_amount_minor, fee_minor, tax_minor, net_amount_minor, currency, source)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'MANUAL')`)
	if err != nil {
		return err
	}
	holdings := make([]int64, p.instruments) // e8 units, rough guard for sells
	for n := 0; n < p.transactions; n++ {
		day := rng.Intn(p.days)
		date := dateAt(day)
		inst := rng.Intn(p.instruments)
		acct := accountIDs[rng.Intn(2)] // brokerage accounts
		ccy := instCcy[inst]
		qtyE8 := int64(1+rng.Intn(500)) * 100_000_000 / 10 // 0.1 .. 50.0 in 0.1 steps-ish
		priceMic := baseMicros[inst]
		grossMinor := qtyE8 * priceMic / 100_000_000 / 10_000 // major*100 minor-ish
		if grossMinor <= 0 {
			grossMinor = 1000
		}
		switch {
		case n%10 == 0: // DEPOSIT cash, no instrument
			if _, err := txStmt.Exec(acct, nil, "DEPOSIT", date, date, 0, 0, grossMinor, 0, 0, grossMinor, ccy); err != nil {
				return fmt.Errorf("insert deposit: %w", err)
			}
		case n%7 == 0 && holdings[inst] > 0: // SELL part of a held position
			sell := holdings[inst] / 3
			if sell <= 0 {
				sell = holdings[inst]
			}
			holdings[inst] -= sell
			if _, err := txStmt.Exec(acct, inst+1, "SELL", date, date, sell, priceMic, grossMinor, 50, 0, grossMinor, ccy); err != nil {
				return fmt.Errorf("insert sell: %w", err)
			}
		case n%11 == 0: // DIVIDEND
			if _, err := txStmt.Exec(acct, inst+1, "DIVIDEND", date, date, 0, 0, grossMinor/10, 0, grossMinor/100, grossMinor/10, ccy); err != nil {
				return fmt.Errorf("insert dividend: %w", err)
			}
		default: // BUY
			holdings[inst] += qtyE8
			if _, err := txStmt.Exec(acct, inst+1, "BUY", date, date, qtyE8, priceMic, grossMinor, 99, 0, -(grossMinor + 99), ccy); err != nil {
				return fmt.Errorf("insert buy: %w", err)
			}
		}
	}
	_ = txStmt.Close()

	// CPI monthly for bond valuation (60 months ending at params.end).
	cpiStmt, err := tx.Prepare(`INSERT INTO cpi_monthly (year_month, yoy_bps) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	for m := 0; m < 72; m++ {
		ym := time.Date(p.end.Year(), p.end.Month()-time.Month(71-m), 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
		if _, err := cpiStmt.Exec(ym, 300+m%200); err != nil {
			return fmt.Errorf("insert cpi: %w", err)
		}
	}
	_ = cpiStmt.Close()

	// Bond lots: 20 EDO/TOS/OTS purchases on the bond account.
	bondStmt, err := tx.Prepare(`INSERT INTO bond_purchases
		(account_id, emission_code, series_type, purchase_date, quantity, purchase_price_minor,
		 first_period_rate_bps, margin_bps, early_redemption_fee_minor)
		VALUES (?, ?, ?, ?, ?, 10000, ?, ?, ?)`)
	if err != nil {
		return err
	}
	types := []string{"EDO", "TOS", "OTS"}
	for i := 0; i < p.bondLots; i++ {
		day := p.days - 365 - i*37
		if day < 1 {
			day = 1 + i
		}
		typ := types[i%len(types)]
		code := fmt.Sprintf("%s%04d", typ, 1000+i)
		if _, err := bondStmt.Exec(accountIDs[3], code, typ, dateAt(day), 1+rng.Intn(50), 600, 150, 200); err != nil {
			return fmt.Errorf("insert bond: %w", err)
		}
	}
	_ = bondStmt.Close()

	if err := tx.Commit(); err != nil {
		return err
	}
	// Sanity via raw DB: ensure transaction count matches request.
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM transactions`).Scan(&count); err != nil {
		return err
	}
	if count != p.transactions {
		return fmt.Errorf("scaled fixture: transactions = %d, want %d", count, p.transactions)
	}
	return nil
}
