-- Portfolio analytics queries (pin-1rq9): bulk loads mirroring the Python
-- engine's SQLite-first queries in the Python prototype's portfolio/engine.py.
-- Optional filters use sqlc.narg (NULL = no filter), preserving the
-- Python _query_transactions(account_id, tax_wrapper, instrument_id) shape.

-- name: ListPortfolioTransactions :many
SELECT
    t.id,
    t.account_id,
    a.name AS account_name,
    a.tax_wrapper,
    t.instrument_id,
    t.tx_type,
    t.trade_date,
    t.quantity_e8,
    t.unit_price_micros,
    t.gross_amount_minor,
    t.fee_minor,
    t.tax_minor,
    t.net_amount_minor,
    t.currency,
    t.fx_rate_e6,
    t.notes
FROM transactions t
JOIN accounts a ON a.id = t.account_id
WHERE t.trade_date <= ?
  AND a.is_archived = 0
  AND (sqlc.narg(account_id) IS NULL OR t.account_id = sqlc.narg(account_id))
  AND (sqlc.narg(tax_wrapper) IS NULL OR a.tax_wrapper = sqlc.narg(tax_wrapper))
  AND (sqlc.narg(instrument_id) IS NULL OR t.instrument_id = sqlc.narg(instrument_id))
ORDER BY t.trade_date ASC, t.id ASC;

-- name: ListFxRatesUpTo :many
SELECT currency, rate_date, rate_e6
FROM fx_rates
WHERE rate_date <= ?
ORDER BY currency ASC, rate_date ASC;

-- name: ListFxRatesRange :many
WITH RECURSIVE currencies(currency) AS (
    SELECT MIN(currency) FROM fx_rates
    UNION ALL
    SELECT (SELECT MIN(currency) FROM fx_rates WHERE currency > currencies.currency)
    FROM currencies
    WHERE currencies.currency IS NOT NULL
)
SELECT f.currency, f.rate_date, f.rate_e6
FROM currencies c
JOIN fx_rates f
    ON f.currency = c.currency
   AND f.rate_date > ?
   AND f.rate_date <= ?
WHERE c.currency IS NOT NULL;

-- name: ListLatestFxRatesAsOf :many
WITH RECURSIVE currencies AS (
    SELECT MIN(currency) AS currency FROM fx_rates
    UNION ALL
    SELECT (SELECT MIN(currency) FROM fx_rates WHERE currency > currencies.currency)
    FROM currencies
    WHERE currencies.currency IS NOT NULL
)
SELECT CAST(c.currency AS TEXT) AS currency,
       (SELECT f.rate_date
        FROM fx_rates f
        WHERE f.currency = c.currency AND f.rate_date <= sqlc.arg(as_of)
        ORDER BY f.rate_date DESC
        LIMIT 1) AS rate_date,
       (SELECT f.rate_e6
        FROM fx_rates f
        WHERE f.currency = c.currency AND f.rate_date <= sqlc.arg(as_of)
        ORDER BY f.rate_date DESC
        LIMIT 1) AS rate_e6
FROM currencies c
WHERE c.currency IS NOT NULL
  AND EXISTS (
      SELECT 1
      FROM fx_rates f
      WHERE f.currency = c.currency AND f.rate_date <= sqlc.arg(as_of)
  );

-- Per-instrument effective-price range slices (pin-k6cz): the Go loader
-- bounds these by the earliest transaction date, seeds each instrument
-- with its latest effective price on/before that date (carry-forward),
-- and merges manual over market in Go. Querying per instrument_id uses
-- the (instrument_id, price_date) PK/UNIQUE indexes as contiguous
-- range scans with no temp B-tree UNION/sort.
-- name: ListMarketPriceHistoryRangeForInstrument :many
SELECT instrument_id, price_date, close_micros AS price_micros, currency
FROM market_prices
WHERE instrument_id = ? AND price_date > ? AND price_date <= ?
ORDER BY price_date ASC;

-- Latest price on/before a date for one instrument (carry-forward
-- seed): PK/UNIQUE seek to the last entry <= date, manual wins ties.
-- name: GetLatestMarketPriceAsOfForInstrument :one
SELECT instrument_id, price_date, close_micros AS price_micros, currency
FROM market_prices
WHERE instrument_id = ? AND price_date <= ?
ORDER BY price_date DESC
LIMIT 1;

-- name: GetLatestManualPriceAsOfForInstrument :one
SELECT instrument_id, price_date, price_micros, currency
FROM manual_prices
WHERE instrument_id = ? AND price_date <= ?
ORDER BY price_date DESC
LIMIT 1;

-- name: ListManualPriceHistoryRangeForInstrument :many
SELECT instrument_id, price_date, price_micros, currency
FROM manual_prices
WHERE instrument_id = ? AND price_date > ? AND price_date <= ?
ORDER BY price_date ASC;

-- name: ListMarketPriceHistoryRangeForInstruments :many
SELECT
    mp.instrument_id,
    mp.price_date,
    mp.close_micros AS price_micros,
    mp.currency
FROM json_each(sqlc.arg(instrument_ids_json)) j
CROSS JOIN market_prices mp
  ON mp.instrument_id = CAST(j.value AS INTEGER)
 AND mp.price_date > sqlc.arg(from_date)
 AND mp.price_date <= sqlc.arg(as_of);

-- name: ListManualPriceHistoryRangeForInstruments :many
SELECT
    mp.instrument_id,
    mp.price_date,
    mp.price_micros,
    mp.currency
FROM json_each(sqlc.arg(instrument_ids_json)) j
CROSS JOIN manual_prices mp
  ON mp.instrument_id = CAST(j.value AS INTEGER)
 AND mp.price_date > sqlc.arg(from_date)
 AND mp.price_date <= sqlc.arg(as_of);

-- name: ListLatestMarketPricesAsOfForInstruments :many
SELECT
    mp.instrument_id,
    mp.price_date,
    mp.close_micros AS price_micros,
    mp.currency,
    mp.source
FROM json_each(sqlc.arg(instrument_ids_json)) j
JOIN market_prices mp
  ON mp.instrument_id = CAST(j.value AS INTEGER)
 AND mp.price_date = (
     SELECT mp2.price_date
     FROM market_prices mp2
     WHERE mp2.instrument_id = CAST(j.value AS INTEGER) AND mp2.price_date <= sqlc.arg(as_of)
     ORDER BY mp2.price_date DESC
     LIMIT 1
 );

-- name: ListLatestManualPricesAsOfForInstruments :many
SELECT
    mp.instrument_id,
    mp.price_date,
    mp.price_micros,
    mp.currency
FROM json_each(sqlc.arg(instrument_ids_json)) j
JOIN manual_prices mp
  ON mp.instrument_id = CAST(j.value AS INTEGER)
 AND mp.price_date = (
     SELECT mp2.price_date
     FROM manual_prices mp2
     WHERE mp2.instrument_id = CAST(j.value AS INTEGER) AND mp2.price_date <= sqlc.arg(as_of)
     ORDER BY mp2.price_date DESC
     LIMIT 1
 );

-- name: ListMarketPriceSourcesForPairs :many
SELECT
    mp.instrument_id,
    mp.source
FROM json_each(sqlc.arg(pairs_json)) j
JOIN market_prices mp
  ON mp.instrument_id = CAST(json_extract(j.value, '$.id') AS INTEGER)
 AND mp.price_date = CAST(json_extract(j.value, '$.date') AS TEXT);

-- name: ListMarketSplitsUpTo :many
SELECT instrument_id, split_date, ratio_e6, source
FROM market_splits
WHERE split_date <= ?
ORDER BY instrument_id ASC, split_date ASC;
