package imports

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

func sha256Hex(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func normalizeCurrency(raw string) (string, bool) {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if !money.IsValidCurrency(c) {
		return "", false
	}
	return c, true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nullDecimal(p *decimal.Decimal, scale int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: money.DecimalToScaledInt(*p, scale), Valid: true}
}

func loadTxDedupSets(ctx context.Context, exec sqlutil.Executor, accountID int64) (map[string]bool, map[string]bool, error) {
	rows, err := exec.QueryContext(ctx, `
		SELECT external_id, import_hash
		FROM transactions
		WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, nil, fmt.Errorf("load dedup sets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	extIDs := map[string]bool{}
	hashes := map[string]bool{}
	for rows.Next() {
		var extID, hash sql.NullString
		if err := rows.Scan(&extID, &hash); err != nil {
			return nil, nil, fmt.Errorf("load dedup sets: %w", err)
		}
		if extID.Valid {
			extIDs[extID.String] = true
		}
		if hash.Valid {
			hashes[hash.String] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("load dedup sets: %w", err)
	}
	return extIDs, hashes, nil
}

type importedTx struct {
	accountID    int64
	instrumentID sql.NullInt64
	txType       string
	tradeDate    string
	quantity     decimal.Decimal
	unitPrice    decimal.Decimal
	grossAmount  decimal.Decimal
	fee          decimal.Decimal
	tax          decimal.Decimal
	netAmount    decimal.Decimal
	currency     string
	fxRate       sql.NullInt64
	source       string
	externalID   sql.NullString
	importHash   sql.NullString
	notes        string
}

func insertImportedTx(ctx context.Context, exec sqlutil.Executor, tx importedTx) error {
	_, err := exec.ExecContext(ctx, `
		INSERT INTO transactions (
			account_id, instrument_id, tx_type, trade_date, settlement_date,
			quantity_e8, unit_price_micros, gross_amount_minor, fee_minor, tax_minor,
			net_amount_minor, currency, fx_rate_e6, source, external_id, import_hash, notes
		)
		VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tx.accountID,
		tx.instrumentID,
		tx.txType,
		tx.tradeDate,
		money.DecimalToScaledInt(tx.quantity, money.ScaleE8),
		money.DecimalToScaledInt(tx.unitPrice, money.ScaleMicros),
		money.DecimalToScaledInt(tx.grossAmount, money.ScaleMinor),
		money.DecimalToScaledInt(tx.fee, money.ScaleMinor),
		money.DecimalToScaledInt(tx.tax, money.ScaleMinor),
		money.DecimalToScaledInt(tx.netAmount, money.ScaleMinor),
		tx.currency,
		tx.fxRate,
		tx.source,
		tx.externalID,
		tx.importHash,
		tx.notes,
	)
	return err
}
