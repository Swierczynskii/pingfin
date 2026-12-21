-- name: UpsertLiveQuote :exec
INSERT INTO live_quotes (
    instrument_id, price_micros, prev_close_micros, currency, source, quoted_at, fetched_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (instrument_id) DO UPDATE SET
    price_micros = excluded.price_micros,
    prev_close_micros = excluded.prev_close_micros,
    currency = excluded.currency,
    source = excluded.source,
    quoted_at = excluded.quoted_at,
    fetched_at = excluded.fetched_at;

-- name: ListLiveQuotes :many
SELECT
    l.instrument_id,
    i.ticker AS instrument_ticker,
    i.exchange_mic AS instrument_mic,
    l.price_micros,
    l.prev_close_micros,
    l.currency,
    l.source,
    l.quoted_at,
    l.fetched_at
FROM live_quotes l
JOIN instruments i ON i.id = l.instrument_id
ORDER BY i.ticker COLLATE NOCASE ASC, i.exchange_mic ASC, l.instrument_id ASC;

-- name: DeleteStaleLiveQuotes :exec
DELETE FROM live_quotes
WHERE fetched_at < ?;
