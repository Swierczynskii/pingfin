package imports

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"pingfin/internal/sqlutil"
)

func bossaFindExistingAccountID(ctx context.Context, q sqlutil.Executor, accountRaw string) (*int64, error) {
	canonical := bossaCanonicalAccountName(accountRaw)
	marker := "(" + strings.TrimSpace(accountRaw) + ")"
	var id int64
	err := q.QueryRowContext(ctx, `
		SELECT id FROM accounts
		WHERE lower(name) = lower(?)
		   OR lower(name) = lower(?)
		   OR notes LIKE ?
		ORDER BY id ASC
		LIMIT 1`, strings.TrimSpace(accountRaw), canonical, "%"+marker+"%").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func bossaGetOrCreateAccount(ctx context.Context, q sqlutil.Executor, accountRaw, taxWrapper string) (int64, *string, error) {
	existing, err := bossaFindExistingAccountID(ctx, q, accountRaw)
	if err != nil {
		return 0, nil, err
	}
	if existing != nil {
		return *existing, nil, nil
	}
	canonical := bossaCanonicalAccountName(accountRaw)
	res, err := q.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, 'DM BOŚ', 'BROKERAGE', ?, 'PLN', ?)`,
		canonical, taxWrapper, fmt.Sprintf("Auto-created from BOSSA import (%s)", strings.TrimSpace(accountRaw)))
	if err != nil {
		return 0, nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, nil, err
	}
	return id, &canonical, nil
}

func bossaInferAssetClass(name *string) string {
	if name == nil || *name == "" {
		return "EQUITY"
	}
	upper := strings.ToUpper(*name)
	if strings.Contains(upper, "ETF") || strings.Contains(upper, "UCITS") {
		return "ETF"
	}
	if strings.Contains(upper, "REIT") {
		return "REIT"
	}
	return "EQUITY"
}

func bossaInferExchangeMic(isin *string, currency string, externalID *string) string {
	ccy := strings.ToUpper(currency)
	if isin != nil && *isin != "" {
		prefix := ""
		if len(*isin) >= 2 {
			prefix = strings.ToUpper((*isin)[:2])
		}
		switch prefix {
		case "PL":
			return "XWAR"
		case "DE":
			return "XETR"
		case "GB":
			return "XLON"
		case "US":
			return "XNAS"
		case "IE", "LU":
			if ccy == "EUR" {
				return "XETR"
			}
			return "XLON"
		}
	}
	if externalID != nil && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(*externalID)), "Z") && ccy == "PLN" {
		return "XLON"
	}
	switch ccy {
	case "PLN":
		return "XWAR"
	case "EUR":
		return "XETR"
	case "GBP":
		return "XLON"
	case "USD":
		return "XNAS"
	}
	return "XXXX"
}

func bossaFindExistingInstrumentID(ctx context.Context, q sqlutil.Executor, isin, ticker, name *string, currency string) (*int64, error) {
	if isin != nil && *isin != "" {
		var id int64
		err := q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE upper(isin) = upper(?) ORDER BY id ASC LIMIT 1", *isin).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	for _, sym := range []*string{ticker, name} {
		if sym == nil || *sym == "" {
			continue
		}
		var id int64
		err := q.QueryRowContext(ctx, `
			SELECT id FROM instruments
			WHERE upper(ticker) = upper(?) OR upper(name) = upper(?)
			ORDER BY CASE WHEN upper(currency) = upper(?) THEN 0 ELSE 1 END, id ASC
			LIMIT 1`, *sym, *sym, currency).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil
}

type bossaSymbolHint struct{ isin, ticker, name string }

func bossaBuildSymbolHints(rows []*BossaParsedRow) map[string]bossaSymbolHint {
	hints := map[string]bossaSymbolHint{}
	for _, row := range rows {
		if row.Ticker != nil && *row.Ticker != "" && row.ISIN != nil && *row.ISIN != "" {
			instName := bossaStrVal(row.InstrumentName)
			if instName == "" {
				instName = *row.Ticker
			}
			entry := bossaSymbolHint{isin: *row.ISIN, ticker: *row.Ticker, name: instName}
			if _, ok := hints[strings.ToUpper(*row.Ticker)]; !ok {
				hints[strings.ToUpper(*row.Ticker)] = entry
			}
			if _, ok := hints[strings.ToUpper(instName)]; !ok {
				hints[strings.ToUpper(instName)] = entry
			}
		}
	}
	return hints
}

func bossaIsInstrumentTx(txType *string) bool {
	if txType == nil {
		return false
	}
	switch *txType {
	case "BUY", "SELL", "DIVIDEND", "DIVIDEND_REVERSAL":
		return true
	}
	return false
}

func bossaGetOrCreateInstrument(ctx context.Context, q sqlutil.Executor, row *BossaParsedRow, hints map[string]bossaSymbolHint) (*int64, *string, error) {
	if !bossaIsInstrumentTx(row.TxType) {
		return nil, nil, nil
	}
	isin := row.ISIN
	ticker := row.Ticker
	name := row.InstrumentName
	if isin == nil && ticker != nil {
		if hint, ok := hints[strings.ToUpper(*ticker)]; ok {
			isin = &hint.isin
			ticker = &hint.ticker
			name = &hint.name
		}
	}
	existing, err := bossaFindExistingInstrumentID(ctx, q, isin, ticker, name, row.Currency)
	if err != nil {
		return nil, nil, err
	}
	if existing != nil {
		return existing, nil, nil
	}
	resolvedTicker := strings.TrimSpace(firstNonEmpty(bossaStrVal(ticker), bossaStrVal(name), "UNKNOWN"))
	resolvedName := strings.TrimSpace(bossaStrVal(name))
	if resolvedName == "" {
		resolvedName = resolvedTicker
	}
	exchangeMic := bossaInferExchangeMic(isin, row.Currency, row.ExternalID)
	assetClass := bossaInferAssetClass(&resolvedName)

	var conflictID int64
	err = q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE exchange_mic = ? AND upper(ticker) = upper(?)", exchangeMic, resolvedTicker).Scan(&conflictID)
	if err == nil {
		return &conflictID, nil, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	var isinArg any
	if isin != nil {
		isinArg = *isin
	}
	yf, stooq := InferMarketSymbols(resolvedTicker, exchangeMic)
	res, err := q.ExecContext(ctx, `
		INSERT INTO instruments (
			isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol, stooq_symbol
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, isinArg, exchangeMic, resolvedTicker, resolvedName, assetClass, row.Currency,
		sqlutil.NullString(yf), sqlutil.NullString(stooq))
	if err != nil {
		return nil, nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, nil, err
	}
	return &id, &resolvedTicker, nil
}
