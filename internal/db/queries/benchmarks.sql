-- name: GetLatestBenchmarkPriceAsOf :one
SELECT benchmark_key, price_date, close_micros AS price_micros, currency
FROM benchmark_prices
WHERE benchmark_key = ? AND price_date <= ?
ORDER BY price_date DESC
LIMIT 1;

-- name: ListBenchmarkPriceHistoryRange :many
SELECT benchmark_key, price_date, close_micros AS price_micros, currency
FROM benchmark_prices
WHERE benchmark_key = ? AND price_date > ? AND price_date <= ?
ORDER BY price_date ASC;

-- name: ListBenchmarkCurrencies :many
SELECT DISTINCT currency FROM benchmark_prices;

-- name: DeleteBenchmarkPrices :exec
DELETE FROM benchmark_prices WHERE benchmark_key = ?;
