-- Effective prices: manual_prices strictly override market_prices on
-- matching dates (ADR 4). Pass "9999-12-31" when unbounded so SQLite still
-- uses the (instrument_id, price_date) PK/UNIQUE indexes without scanning.

-- GetLatestEffectivePricesAsOf: latest effective price per instrument on or
-- before the requested date. Manual prices win on the same date.
-- name: GetLatestEffectivePricesAsOf :many
SELECT
    i.id AS instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    CAST(CASE WHEN mk.instrument_id IS NOT NULL THEN mk.price_date ELSE mp.price_date END AS TEXT) AS price_date,
    CAST(CASE WHEN mk.instrument_id IS NOT NULL THEN mk.close_micros ELSE mp.price_micros END AS INTEGER) AS price_micros,
    CAST(CASE WHEN mk.instrument_id IS NOT NULL THEN mk.currency ELSE mp.currency END AS TEXT) AS currency,
    CASE WHEN mp.id IS NOT NULL AND mk.instrument_id IS NULL THEN 'MANUAL' ELSE mk.source END AS source,
    CASE WHEN mk.instrument_id IS NOT NULL THEN 0 ELSE 1 END AS is_manual
FROM instruments i
LEFT JOIN manual_prices mp
    ON mp.instrument_id = i.id
    AND mp.price_date = (
        SELECT mp2.price_date
        FROM manual_prices mp2
        WHERE mp2.instrument_id = i.id AND mp2.price_date <= ?
        ORDER BY mp2.price_date DESC
        LIMIT 1
    )
LEFT JOIN market_prices mk
    ON mk.instrument_id = i.id
    AND mk.price_date = (
        SELECT mk2.price_date
        FROM market_prices mk2
        WHERE mk2.instrument_id = i.id AND mk2.price_date <= ?
        ORDER BY mk2.price_date DESC
        LIMIT 1
    )
    AND (mp.id IS NULL OR mk.price_date > mp.price_date)
WHERE mp.id IS NOT NULL OR mk.instrument_id IS NOT NULL
ORDER BY i.ticker COLLATE NOCASE ASC, i.exchange_mic ASC, i.id ASC;

-- name: GetLatestMarketPriceDateAsOf :one
SELECT MAX(price_date) AS price_date
FROM market_prices
WHERE price_date <= ?;
