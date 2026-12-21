-- name: UpsertFxRate :execresult
INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source, fetched_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (rate_date, currency) DO UPDATE SET
    rate_e6 = excluded.rate_e6,
    table_no = excluded.table_no,
    source = excluded.source,
    fetched_at = excluded.fetched_at;

-- name: GetMaxFxRateDate :one
SELECT rate_date
FROM fx_rates
WHERE currency = ?
ORDER BY rate_date DESC
LIMIT 1;

-- name: GetMinTransactionTradeDate :one
SELECT trade_date
FROM transactions
ORDER BY trade_date ASC
LIMIT 1;

-- name: GetMinBondPurchaseDate :one
SELECT purchase_date
FROM bond_purchases
ORDER BY purchase_date ASC
LIMIT 1;

-- name: GetMinCashBalanceDate :one
SELECT as_of_date
FROM cash_balances
ORDER BY as_of_date ASC
LIMIT 1;

-- name: ListAccountCurrencies :many
SELECT DISTINCT currency FROM accounts;

-- name: ListInstrumentCurrencies :many
SELECT DISTINCT currency FROM instruments;

-- name: ListTransactionCurrencies :many
SELECT DISTINCT currency FROM transactions;

-- name: ListCashBalanceCurrencies :many
SELECT DISTINCT currency FROM cash_balances;

-- name: ListManualPriceCurrencies :many
SELECT DISTINCT currency FROM manual_prices;
