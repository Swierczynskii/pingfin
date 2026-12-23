package imports

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"pingfin/internal/sqlutil"
)

func InferMarketSymbols(ticker, exchangeMIC string) (yfinanceSymbol, stooqSymbol *string) {
	t := strings.ToUpper(strings.TrimSpace(ticker))
	mic := strings.ToUpper(strings.TrimSpace(exchangeMIC))
	if t == "" {
		return nil, nil
	}
	lower := strings.ToLower(t)
	lowerPtr := func(v string) *string { return &v }
	upperPtr := func(v string) *string { return &v }
	withSuffix := func(suffix, stooqSuffix string) (*string, *string) {
		lowerSuffix := strings.ToLower(suffix)
		if strings.HasSuffix(lower, lowerSuffix) {
			base := t[:len(t)-len(lowerSuffix)]
			return upperPtr(t), lowerPtr(strings.ToLower(base) + stooqSuffix)
		}
		return upperPtr(t + suffix), lowerPtr(lower + stooqSuffix)
	}
	switch mic {
	case "XWAR":
		return withSuffix(".WA", "")
	case "XETR", "XFRA":
		return withSuffix(".DE", ".de")
	case "XLON":
		return withSuffix(".L", ".uk")
	case "XPAR":
		return withSuffix(".PA", ".fr")
	case "XAMS":
		return withSuffix(".AS", ".nl")
	case "XMIL":
		return withSuffix(".MI", ".it")
	case "XMAD":
		return withSuffix(".MC", ".es")
	case "XBRU":
		return withSuffix(".BR", ".be")
	case "XSWX":
		return withSuffix(".SW", ".ch")
	case "XSTO":
		return withSuffix(".ST", ".se")
	case "XWBO":
		return withSuffix(".VI", ".at")
	case "XCSE":
		return withSuffix(".CO", ".dk")
	case "XOSL":
		return withSuffix(".OL", ".no")
	case "XHEL":
		return withSuffix(".HE", ".fi")
	case "XLIS":
		return withSuffix(".LS", ".pt")
	case "XNAS", "XNYS", "ARCX":
		return upperPtr(t), lowerPtr(lower + ".us")
	default:
		return upperPtr(t), nil
	}
}

func isInstrumentTxType(txType string) bool {
	switch strings.ToUpper(strings.TrimSpace(txType)) {
	case "BUY", "SELL", "DIVIDEND", "DIVIDEND_REVERSAL":
		return true
	}
	return false
}

func lookupAccountByName(ctx context.Context, q sqlutil.Executor, name, broker string, requireBroker bool) (*int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	var id int64
	var err error
	if requireBroker {
		if broker == "" {
			return nil, nil
		}
		err = q.QueryRowContext(ctx, `
			SELECT id FROM accounts
			WHERE lower(name) = lower(?) AND lower(broker) = lower(?)
			ORDER BY id ASC LIMIT 1`, name, broker).Scan(&id)
	} else {
		err = q.QueryRowContext(ctx, `
			SELECT id FROM accounts
			WHERE lower(name) = lower(?)
			ORDER BY id ASC LIMIT 1`, name).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup account by name: %w", err)
	}
	return &id, nil
}

func isMarkerWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func notesContainMarker(notes, marker string) bool {
	lowerNotes := strings.ToLower(notes)
	lowerMarker := strings.ToLower(strings.TrimSpace(marker))
	if lowerMarker == "" || len(lowerMarker) > len(lowerNotes) {
		return false
	}
	start := 0
	for start <= len(lowerNotes)-len(lowerMarker) {
		idx := strings.Index(lowerNotes[start:], lowerMarker)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(lowerMarker)
		beforeOK := pos == 0 || !isMarkerWordByte(lowerNotes[pos-1])
		afterOK := end >= len(lowerNotes) || !isMarkerWordByte(lowerNotes[end])
		if beforeOK && afterOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func lookupAccountByMarker(ctx context.Context, q sqlutil.Executor, marker, broker string, requireBroker bool) (*int64, error) {
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return nil, nil
	}
	query := `
		SELECT id, notes FROM accounts
		WHERE notes IS NOT NULL AND instr(lower(notes), lower(?)) > 0`
	args := []any{marker}
	if requireBroker {
		if broker == "" {
			return nil, nil
		}
		query += ` AND lower(broker) = lower(?)`
		args = append(args, broker)
	}
	query += ` ORDER BY id ASC`
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("lookup account by marker: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var notes sql.NullString
		if err := rows.Scan(&id, &notes); err != nil {
			return nil, fmt.Errorf("lookup account by marker: %w", err)
		}
		if notes.Valid && notesContainMarker(notes.String, marker) {
			return &id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lookup account by marker: %w", err)
	}
	return nil, nil
}

func resolveAccountHints(ctx context.Context, q sqlutil.Executor, accountID *int64, name, broker string, aliases []string, marker string) (*int64, error) {
	if accountID != nil {
		var id int64
		err := q.QueryRowContext(ctx, "SELECT id FROM accounts WHERE id = ?", *accountID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("account %d not found", *accountID)
		}
		if err != nil {
			return nil, fmt.Errorf("lookup account by id: %w", err)
		}
		return &id, nil
	}
	broker = strings.TrimSpace(broker)
	if trimmedMarker := strings.TrimSpace(marker); trimmedMarker != "" {
		if broker != "" {
			found, err := lookupAccountByMarker(ctx, q, trimmedMarker, broker, true)
			if err != nil {
				return nil, err
			}
			if found != nil {
				return found, nil
			}
		}
		found, err := lookupAccountByMarker(ctx, q, trimmedMarker, broker, false)
		if err != nil {
			return nil, err
		}
		if found != nil {
			return found, nil
		}
	}
	names := make([]string, 0, len(aliases)+1)
	for _, alias := range aliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		names = append(names, trimmed)
	}
	if broker != "" {
		for _, candidate := range names {
			found, err := lookupAccountByName(ctx, q, candidate, broker, true)
			if err != nil {
				return nil, err
			}
			if found != nil {
				return found, nil
			}
		}
	}
	for _, candidate := range names {
		found, err := lookupAccountByName(ctx, q, candidate, broker, false)
		if err != nil {
			return nil, err
		}
		if found != nil {
			return found, nil
		}
	}
	return nil, nil
}

func ResolveAccountID(ctx context.Context, q sqlutil.Executor, accountID *int64, name, broker string) (*int64, error) {
	return resolveAccountHints(ctx, q, accountID, name, broker, nil, "")
}

func resolveAccountIDForRow(ctx context.Context, q sqlutil.Executor, accountID *int64, row *CanonicalRow) (*int64, error) {
	if row == nil {
		return nil, nil
	}
	return resolveAccountHints(ctx, q, accountID, row.AccountName, row.BrokerName, row.AccountAliases, row.AccountMarker)
}

func GetOrCreateAccountForRow(ctx context.Context, q sqlutil.Executor, accountID *int64, row *CanonicalRow, taxWrapper, currency string) (int64, string, bool, error) {
	if row == nil {
		return 0, "", false, fmt.Errorf("missing account row")
	}
	name := strings.TrimSpace(row.AccountName)
	broker := strings.TrimSpace(row.BrokerName)
	if name == "" {
		name = firstNonEmpty(broker, "Imported Account")
	}
	if broker == "" {
		broker = "Imported"
	}
	existing, err := resolveAccountIDForRow(ctx, q, accountID, row)
	if err != nil {
		return 0, "", false, err
	}
	if existing != nil {
		return *existing, "", false, nil
	}
	taxWrapper = strings.ToUpper(strings.TrimSpace(taxWrapper))
	if taxWrapper == "" {
		taxWrapper = "STANDARD"
	}
	ccy, ok := normalizeCurrency(currency)
	if !ok {
		return 0, "", false, fmt.Errorf("invalid account currency %q", currency)
	}
	notes := strings.TrimSpace(row.AccountNotes)
	res, err := q.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, ?, 'BROKERAGE', ?, ?, ?)`, name, broker, taxWrapper, ccy, notes)
	if err != nil {
		return 0, "", false, fmt.Errorf("create account %q: %w", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", false, fmt.Errorf("create account id: %w", err)
	}
	return id, name, true, nil
}

func GetOrCreateAccount(ctx context.Context, q sqlutil.Executor, accountID *int64, name, broker, taxWrapper, currency string) (int64, string, bool, error) {
	return GetOrCreateAccountForRow(ctx, q, accountID, &CanonicalRow{AccountName: name, BrokerName: broker}, taxWrapper, currency)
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
	mic := strings.ToUpper(strings.TrimSpace(row.ExchangeMIC))
	if mic == "" {
		mic = inferExchangeMIC(isin, row.Currency)
	}
	assetClass := strings.ToUpper(strings.TrimSpace(row.AssetClass))
	if assetClass == "" {
		assetClass = inferAssetClass(name)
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
	yf, stooq := InferMarketSymbols(ticker, mic)
	if strings.TrimSpace(row.YfinanceSymbol) != "" {
		v := strings.TrimSpace(row.YfinanceSymbol)
		yf = &v
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO instruments (
			isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol, stooq_symbol
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		isinArg, mic, ticker, name, assetClass, ccy,
		sqlutil.NullString(yf), sqlutil.NullString(stooq))
	if err != nil {
		return nil, false, fmt.Errorf("create instrument %q: %w", ticker, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, false, fmt.Errorf("create instrument id: %w", err)
	}
	return &id, true, nil
}
