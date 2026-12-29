-- name: ListInstruments :many
SELECT id, isin, exchange_mic, ticker, name, asset_class, currency, quantity_unit,
       yfinance_symbol, preferred_provider, created_at, updated_at
FROM instruments
ORDER BY ticker COLLATE NOCASE ASC, exchange_mic ASC, id ASC;

-- name: GetInstrument :one
SELECT id, isin, exchange_mic, ticker, name, asset_class, currency, quantity_unit,
       yfinance_symbol, preferred_provider, created_at, updated_at
FROM instruments
WHERE id = ?;

-- name: CreateInstrument :one
INSERT INTO instruments (
    isin, exchange_mic, ticker, name, asset_class, currency, quantity_unit,
    yfinance_symbol, preferred_provider
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id, isin, exchange_mic, ticker, name, asset_class, currency, quantity_unit,
          yfinance_symbol, preferred_provider, created_at, updated_at;

-- name: UpdateInstrument :execresult
UPDATE instruments
SET isin = ?,
    exchange_mic = ?,
    ticker = ?,
    name = ?,
    asset_class = ?,
    currency = ?,
    quantity_unit = ?,
    yfinance_symbol = ?,
    preferred_provider = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: DeleteInstrument :execresult
DELETE FROM instruments WHERE id = ?;

-- name: CountInstrumentTransactions :one
SELECT COUNT(*) FROM transactions WHERE instrument_id = ?;

-- name: CountInstrumentManualPrices :one
SELECT COUNT(*) FROM manual_prices WHERE instrument_id = ?;

-- name: DeleteInstrumentTransactions :exec
DELETE FROM transactions WHERE instrument_id = ?;

-- name: InstrumentExists :one
SELECT 1 FROM instruments WHERE id = ?;

-- name: DeleteMarketPricesForInstrument :exec
DELETE FROM market_prices WHERE instrument_id = ?;

-- name: DeleteLiveQuoteForInstrument :exec
DELETE FROM live_quotes WHERE instrument_id = ?;

-- name: ListInstrumentsPage :many
SELECT id, isin, exchange_mic, ticker, name, asset_class, currency, quantity_unit,
       yfinance_symbol, preferred_provider, created_at, updated_at
FROM instruments, (SELECT CAST(sqlc.arg(sort_key) AS TEXT) AS sk) _sort
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(ticker), lower(sqlc.narg(search_term))) > 0 OR instr(lower(name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(exchange_mic), lower(sqlc.narg(search_term))) > 0 OR instr(lower(isin), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(asset_class) IS NULL OR asset_class = sqlc.narg(asset_class))
ORDER BY
  CASE WHEN _sort.sk = 'ticker_asc' THEN ticker END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'ticker_desc' THEN ticker END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'mic_asc' THEN exchange_mic END ASC,
  CASE WHEN _sort.sk = 'mic_desc' THEN exchange_mic END DESC,
  CASE WHEN _sort.sk = 'name_asc' THEN name END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'name_desc' THEN name END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'class_asc' THEN asset_class END ASC,
  CASE WHEN _sort.sk = 'class_desc' THEN asset_class END DESC,
  CASE WHEN _sort.sk = 'currency_asc' THEN currency END ASC,
  CASE WHEN _sort.sk = 'currency_desc' THEN currency END DESC,
  ticker COLLATE NOCASE ASC, exchange_mic ASC, id ASC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountInstrumentsPage :one
SELECT COUNT(*) FROM instruments
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(ticker), lower(sqlc.narg(search_term))) > 0 OR instr(lower(name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(exchange_mic), lower(sqlc.narg(search_term))) > 0 OR instr(lower(isin), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(asset_class) IS NULL OR asset_class = sqlc.narg(asset_class));

-- name: ListInstrumentsWithMarketPrices :many
SELECT i.id, i.isin, i.exchange_mic, i.ticker, i.name, i.asset_class, i.currency
FROM instruments i
WHERE EXISTS (
    SELECT 1 FROM market_prices mp WHERE mp.instrument_id = i.id
)
ORDER BY i.ticker COLLATE NOCASE ASC, i.exchange_mic ASC, i.id ASC;

-- name: ListActiveAccountTradeEvents :many
SELECT t.account_id, t.instrument_id, t.tx_type, t.trade_date, t.quantity_e8
FROM transactions t
JOIN accounts a ON a.id = t.account_id
WHERE a.is_archived = 0
  AND t.instrument_id IS NOT NULL
  AND t.tx_type IN ('BUY', 'SELL')
ORDER BY t.instrument_id ASC, t.trade_date ASC, t.id ASC;
