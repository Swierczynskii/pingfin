-- name: GetManualPrice :one
SELECT
    mp.id, mp.instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    mp.price_date, mp.price_micros, mp.currency, mp.notes,
    mp.created_at, mp.updated_at
FROM manual_prices mp
JOIN instruments i ON i.id = mp.instrument_id
WHERE mp.id = ?;

-- name: CreateManualPrice :one
INSERT INTO manual_prices (instrument_id, price_date, price_micros, currency, notes)
VALUES (?, ?, ?, ?, ?)
RETURNING id, instrument_id, price_date, price_micros, currency, notes, created_at, updated_at;

-- name: UpdateManualPrice :execresult
UPDATE manual_prices
SET instrument_id = ?,
    price_date = ?,
    price_micros = ?,
    currency = ?,
    notes = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: DeleteManualPrice :execresult
DELETE FROM manual_prices WHERE id = ?;

-- name: ListManualPricesPage :many
SELECT
    mp.id, mp.instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    mp.price_date, mp.price_micros, mp.currency, mp.notes,
    mp.created_at, mp.updated_at
FROM manual_prices mp
JOIN instruments i ON i.id = mp.instrument_id
JOIN (SELECT CAST(sqlc.arg(sort_key) AS TEXT) AS sk) _sort ON 1 = 1
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(i.ticker), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.exchange_mic), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.isin), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(date_from) IS NULL OR mp.price_date >= sqlc.narg(date_from))
  AND (sqlc.narg(date_to) IS NULL OR mp.price_date <= sqlc.narg(date_to))
ORDER BY
  CASE WHEN _sort.sk = 'date_asc' THEN mp.price_date END ASC,
  CASE WHEN _sort.sk = 'date_desc' THEN mp.price_date END DESC,
  CASE WHEN _sort.sk = 'instrument_asc' THEN i.ticker END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'instrument_desc' THEN i.ticker END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'price_asc' THEN mp.price_micros END ASC,
  CASE WHEN _sort.sk = 'price_desc' THEN mp.price_micros END DESC,
  CASE WHEN _sort.sk = 'currency_asc' THEN mp.currency END ASC,
  CASE WHEN _sort.sk = 'currency_desc' THEN mp.currency END DESC,
  mp.price_date DESC, i.ticker COLLATE NOCASE ASC, mp.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountManualPricesPage :one
SELECT COUNT(*) FROM manual_prices mp
JOIN instruments i ON i.id = mp.instrument_id
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(i.ticker), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.exchange_mic), lower(sqlc.narg(search_term))) > 0 OR instr(lower(i.isin), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(date_from) IS NULL OR mp.price_date >= sqlc.narg(date_from))
  AND (sqlc.narg(date_to) IS NULL OR mp.price_date <= sqlc.narg(date_to));
