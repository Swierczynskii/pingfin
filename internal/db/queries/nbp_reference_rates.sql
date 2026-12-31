-- name: UpsertNBPReferenceRate :execresult
INSERT INTO nbp_reference_rates (effective_date, rate_bps, source, fetched_at)
VALUES (?, ?, ?, ?)
ON CONFLICT (effective_date) DO UPDATE SET
    rate_bps = excluded.rate_bps,
    source = excluded.source,
    fetched_at = excluded.fetched_at
WHERE nbp_reference_rates.rate_bps != excluded.rate_bps;

-- name: InsertIgnoreNBPReferenceRate :execresult
INSERT OR IGNORE INTO nbp_reference_rates (effective_date, rate_bps, source)
VALUES (?, ?, ?);

-- name: ListNBPReferenceRatesAsc :many
SELECT effective_date, rate_bps, source, fetched_at
FROM nbp_reference_rates
ORDER BY effective_date ASC;

-- name: LatestNBPReferenceRateAsOf :one
SELECT effective_date, rate_bps, source, fetched_at
FROM nbp_reference_rates
WHERE effective_date <= ?
ORDER BY effective_date DESC
LIMIT 1;
