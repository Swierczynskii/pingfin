package imports

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"pingfin/internal/marketsymbols"
	"pingfin/internal/sqlutil"
)

func InferMarketSymbols(ticker, exchangeMIC string) *string {
	t := strings.ToUpper(strings.TrimSpace(ticker))
	mic := strings.ToUpper(strings.TrimSpace(exchangeMIC))
	if t == "" {
		return nil
	}
	lower := strings.ToLower(t)
	upperPtr := func(v string) *string { return &v }
	if base, ok := marketsymbols.CryptoBaseSymbol(t, ""); ok &&
		(mic == "" || mic == "XXXX" || marketsymbols.IsConfidentCryptoName(t)) {
		return upperPtr(base + "-USD")
	}
	withSuffix := func(suffix string) *string {
		lowerSuffix := strings.ToLower(suffix)
		if strings.HasSuffix(lower, lowerSuffix) {
			return upperPtr(t)
		}
		return upperPtr(t + suffix)
	}
	switch mic {
	case "XWAR":
		return withSuffix(".WA")
	case "XETR", "XFRA":
		return withSuffix(".DE")
	case "XLON":
		return withSuffix(".L")
	case "XPAR":
		return withSuffix(".PA")
	case "XAMS":
		return withSuffix(".AS")
	case "XMIL":
		return withSuffix(".MI")
	case "XMAD":
		return withSuffix(".MC")
	case "XBRU":
		return withSuffix(".BR")
	case "XSWX":
		return withSuffix(".SW")
	case "XSTO":
		return withSuffix(".ST")
	case "XWBO":
		return withSuffix(".VI")
	case "XCSE":
		return withSuffix(".CO")
	case "XOSL":
		return withSuffix(".OL")
	case "XHEL":
		return withSuffix(".HE")
	case "XLIS":
		return withSuffix(".LS")
	default:
		return upperPtr(t)
	}
}

func isInstrumentTxType(txType string) bool {
	switch strings.ToUpper(strings.TrimSpace(txType)) {
	case "BUY", "SELL", "DIVIDEND", "DIVIDEND_REVERSAL":
		return true
	}
	return false
}

func inferExchangeMIC(isin, currency string) string {
	upperISIN := strings.ToUpper(strings.TrimSpace(isin))
	if len(upperISIN) >= 2 {
		switch upperISIN[:2] {
		case "PL":
			return "XWAR"
		case "DE":
			return "XETR"
		case "GB":
			return "XLON"
		case "US":
			return "XNAS"
		case "FR":
			return "XPAR"
		case "NL":
			return "XAMS"
		case "IT":
			return "XMIL"
		case "ES":
			return "XMAD"
		case "BE":
			return "XBRU"
		case "AT":
			return "XWBO"
		case "CH":
			return "XSWX"
		case "SE":
			return "XSTO"
		case "DK":
			return "XCSE"
		case "NO":
			return "XOSL"
		case "FI":
			return "XHEL"
		case "IE", "LU":
			if strings.EqualFold(strings.TrimSpace(currency), "EUR") {
				return "XETR"
			}
			return "XLON"
		case "PT":
			return "XLIS"
		}
	}
	switch strings.ToUpper(strings.TrimSpace(currency)) {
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

func inferAssetClass(name string) string {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if strings.Contains(upper, "ETF") || strings.Contains(upper, "UCITS") {
		return "ETF"
	}
	if strings.Contains(upper, "REIT") {
		return "REIT"
	}
	return "EQUITY"
}

func ResolveInstrumentID(ctx context.Context, q sqlutil.Executor, row *CanonicalRow) (*int64, error) {
	if row == nil || !isInstrumentTxType(row.TxType) {
		return nil, nil
	}
	isin := strings.TrimSpace(row.ISIN)
	ticker := strings.TrimSpace(row.Ticker)
	name := strings.TrimSpace(row.InstrumentName)
	mic := strings.ToUpper(strings.TrimSpace(row.ExchangeMIC))
	instrumentCurrency := firstNonEmpty(strings.TrimSpace(row.InstrumentCurrency), row.Currency)
	if isin != "" {
		var id int64
		err := q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE upper(isin) = upper(?) ORDER BY id ASC LIMIT 1", isin).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("lookup instrument by isin: %w", err)
		}
	}
	if ticker != "" && mic != "" {
		var id int64
		err := q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE upper(ticker) = upper(?) AND exchange_mic = ? ORDER BY id ASC LIMIT 1", ticker, mic).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("lookup instrument by ticker/mic: %w", err)
		}
	}
	if mic != "" {
		if name != "" && name != ticker {
			var id int64
			err := q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE upper(name) = upper(?) AND exchange_mic = ? ORDER BY id ASC LIMIT 1", name, mic).Scan(&id)
			if err == nil {
				return &id, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("lookup instrument by name/mic: %w", err)
			}
		}
		return nil, nil
	}
	if ticker == "" && name == "" {
		return nil, nil
	}
	for _, query := range []struct {
		clause string
		value  string
	}{
		{"upper(ticker) = upper(?)", ticker},
		{"upper(name) = upper(?)", name},
	} {
		if query.value == "" {
			continue
		}
		var id int64
		err := q.QueryRowContext(ctx, fmt.Sprintf(`
			SELECT id FROM instruments
			WHERE %s
			ORDER BY CASE WHEN upper(currency) = upper(?) THEN 0 ELSE 1 END, id ASC
			LIMIT 1`, query.clause), query.value, instrumentCurrency).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("lookup instrument by ticker/name: %w", err)
		}
	}
	return nil, nil
}

func GetOrCreateInstrument(ctx context.Context, q sqlutil.Executor, row *CanonicalRow) (*int64, bool, error) {
	if row == nil || !isInstrumentTxType(row.TxType) {
		return nil, false, nil
	}
	existing, err := ResolveInstrumentID(ctx, q, row)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		return existing, false, nil
	}
	ticker := strings.TrimSpace(row.Ticker)
	name := strings.TrimSpace(row.InstrumentName)
	isin := strings.TrimSpace(row.ISIN)
	if ticker == "" {
		ticker = firstNonEmpty(name, isin)
	}
	if name == "" {
		name = firstNonEmpty(ticker, isin)
	}
	if ticker == "" {
		return nil, false, nil
	}
	explicitMic := strings.ToUpper(strings.TrimSpace(row.ExchangeMIC))
	cryptoBase, cryptoMatch := marketsymbols.CryptoBaseSymbol(ticker, name)
	isCrypto := cryptoMatch && (explicitMic == "" || explicitMic == "XXXX" ||
		marketsymbols.IsConfidentCryptoName(ticker) || marketsymbols.IsConfidentCryptoName(name))
	mic := explicitMic
	if mic == "" {
		if isCrypto {
			mic = "XXXX"
		} else {
			mic = inferExchangeMIC(isin, row.Currency)
		}
	}
	if isCrypto {
		mic = "XXXX"
	}
	assetClass := strings.ToUpper(strings.TrimSpace(row.AssetClass))
	if assetClass == "" {
		if isCrypto {
			assetClass = "CRYPTO"
		} else {
			assetClass = inferAssetClass(name)
		}
	}
	ccy, ok := normalizeCurrency(firstNonEmpty(row.InstrumentCurrency, row.Currency))
	if !ok {
		return nil, false, fmt.Errorf("invalid instrument currency %q", firstNonEmpty(row.InstrumentCurrency, row.Currency))
	}
	var conflictID int64
	err = q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE exchange_mic = ? AND upper(ticker) = upper(?) LIMIT 1", mic, ticker).Scan(&conflictID)
	if err == nil {
		return &conflictID, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, fmt.Errorf("lookup instrument conflict: %w", err)
	}
	isinArg := sql.NullString{}
	if isin != "" {
		isinArg = sql.NullString{String: isin, Valid: true}
	}
	yf := InferMarketSymbols(ticker, mic)
	if isCrypto {
		sym := cryptoBase + "-USD"
		yf = &sym
	}
	if strings.TrimSpace(row.YfinanceSymbol) != "" {
		v := strings.TrimSpace(row.YfinanceSymbol)
		yf = &v
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO instruments (
			isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol
		)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		isinArg, mic, ticker, name, assetClass, ccy,
		sqlutil.NullString(yf))
	if err != nil {
		return nil, false, fmt.Errorf("create instrument %q: %w", ticker, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, false, fmt.Errorf("create instrument id: %w", err)
	}
	return &id, true, nil
}
