-- name: GetTransaction :one
SELECT
    t.id, t.account_id, a.name AS account_name,
    t.instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    t.tx_type, t.trade_date, t.settlement_date,
    t.quantity_e8, t.unit_price_micros,
    t.gross_amount_minor, t.fee_minor, t.tax_minor, t.net_amount_minor,
    t.currency, t.fx_rate_e6, t.source, t.notes, t.created_at, t.updated_at
FROM transactions t
JOIN accounts a ON a.id = t.account_id
LEFT JOIN instruments i ON i.id = t.instrument_id
WHERE t.id = ?;

-- name: CreateTransaction :one
INSERT INTO transactions (
    account_id, instrument_id, tx_type, trade_date, settlement_date,
    quantity_e8, unit_price_micros, gross_amount_minor, fee_minor, tax_minor,
    net_amount_minor, currency, fx_rate_e6, source, notes
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'MANUAL', ?)
RETURNING id, account_id, instrument_id, tx_type, trade_date, settlement_date,
          quantity_e8, unit_price_micros, gross_amount_minor, fee_minor, tax_minor,
          net_amount_minor, currency, fx_rate_e6, source, external_id, import_hash,
          notes, created_at, updated_at;

-- name: UpdateTransaction :execresult
UPDATE transactions
SET account_id = ?,
    instrument_id = ?,
    tx_type = ?,
    trade_date = ?,
    settlement_date = ?,
    quantity_e8 = ?,
    unit_price_micros = ?,
    gross_amount_minor = ?,
    fee_minor = ?,
    tax_minor = ?,
    net_amount_minor = ?,
    currency = ?,
    fx_rate_e6 = ?,
    notes = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: DeleteTransaction :execresult
DELETE FROM transactions WHERE id = ?;

-- name: ListTransactionsPage :many
SELECT
    t.id, t.account_id, a.name AS account_name,
    t.instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    t.tx_type, t.trade_date, t.settlement_date,
    t.quantity_e8, t.unit_price_micros,
    t.gross_amount_minor, t.fee_minor, t.tax_minor, t.net_amount_minor,
    t.currency, t.fx_rate_e6, t.source, t.notes, t.created_at, t.updated_at
FROM transactions t
JOIN accounts a ON a.id = t.account_id
LEFT JOIN instruments i ON i.id = t.instrument_id
WHERE (sqlc.narg(account_id) IS NULL OR t.account_id = sqlc.narg(account_id))
  AND (sqlc.narg(instrument_id) IS NULL OR t.instrument_id = sqlc.narg(instrument_id))
  AND (sqlc.narg(tx_type) IS NULL OR t.tx_type = sqlc.narg(tx_type))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(i.ticker), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.exchange_mic), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.isin), lower(sqlc.narg(search_term))) > 0 OR instr(lower(t.notes), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(date_from) IS NULL OR t.trade_date >= sqlc.narg(date_from))
  AND (sqlc.narg(date_to) IS NULL OR t.trade_date <= sqlc.narg(date_to))
ORDER BY t.trade_date DESC, t.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: ListTransactionsPageSorted :many
SELECT
    t.id, t.account_id, a.name AS account_name,
    t.instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    t.tx_type, t.trade_date, t.settlement_date,
    t.quantity_e8, t.unit_price_micros,
    t.gross_amount_minor, t.fee_minor, t.tax_minor, t.net_amount_minor,
    t.currency, t.fx_rate_e6, t.source, t.notes, t.created_at, t.updated_at
FROM transactions t
JOIN accounts a ON a.id = t.account_id
JOIN (SELECT CAST(sqlc.arg(sort_key) AS TEXT) AS sk) _sort ON 1 = 1
LEFT JOIN instruments i ON i.id = t.instrument_id
WHERE (sqlc.narg(account_id) IS NULL OR t.account_id = sqlc.narg(account_id))
  AND (sqlc.narg(instrument_id) IS NULL OR t.instrument_id = sqlc.narg(instrument_id))
  AND (sqlc.narg(tx_type) IS NULL OR t.tx_type = sqlc.narg(tx_type))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(i.ticker), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.exchange_mic), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.isin), lower(sqlc.narg(search_term))) > 0 OR instr(lower(t.notes), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(date_from) IS NULL OR t.trade_date >= sqlc.narg(date_from))
  AND (sqlc.narg(date_to) IS NULL OR t.trade_date <= sqlc.narg(date_to))
ORDER BY
  CASE WHEN _sort.sk = 'date_asc' THEN t.trade_date END ASC,
  CASE WHEN _sort.sk = 'date_desc' THEN t.trade_date END DESC,
  CASE WHEN _sort.sk = 'account_asc' THEN a.name END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'account_desc' THEN a.name END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'type_asc' THEN t.tx_type END ASC,
  CASE WHEN _sort.sk = 'type_desc' THEN t.tx_type END DESC,
  CASE WHEN _sort.sk = 'instrument_asc' THEN COALESCE(i.ticker, '') END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'instrument_desc' THEN COALESCE(i.ticker, '') END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'amount_asc' THEN t.net_amount_minor END ASC,
  CASE WHEN _sort.sk = 'amount_desc' THEN t.net_amount_minor END DESC,
  t.trade_date DESC, t.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountTransactionsPage :one
SELECT COUNT(*) FROM transactions t
JOIN accounts a ON a.id = t.account_id
LEFT JOIN instruments i ON i.id = t.instrument_id
WHERE (sqlc.narg(account_id) IS NULL OR t.account_id = sqlc.narg(account_id))
  AND (sqlc.narg(instrument_id) IS NULL OR t.instrument_id = sqlc.narg(instrument_id))
  AND (sqlc.narg(tx_type) IS NULL OR t.tx_type = sqlc.narg(tx_type))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(i.ticker), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.exchange_mic), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.isin), lower(sqlc.narg(search_term))) > 0 OR instr(lower(t.notes), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(date_from) IS NULL OR t.trade_date >= sqlc.narg(date_from))
  AND (sqlc.narg(date_to) IS NULL OR t.trade_date <= sqlc.narg(date_to));
