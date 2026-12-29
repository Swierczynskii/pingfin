-- name: ListCashBalances :many
SELECT
    cb.id, cb.account_id, a.name AS account_name,
    cb.as_of_date, cb.currency, cb.balance_minor, cb.notes,
    cb.created_at, cb.updated_at
FROM cash_balances cb
JOIN accounts a ON a.id = cb.account_id
ORDER BY cb.as_of_date DESC, a.name COLLATE NOCASE ASC, cb.currency ASC, cb.id DESC;

-- name: GetCashBalance :one
SELECT
    cb.id, cb.account_id, a.name AS account_name,
    cb.as_of_date, cb.currency, cb.balance_minor, cb.notes,
    cb.created_at, cb.updated_at
FROM cash_balances cb
JOIN accounts a ON a.id = cb.account_id
WHERE cb.id = ?;

-- name: CreateCashBalance :one
INSERT INTO cash_balances (account_id, as_of_date, currency, balance_minor, notes)
VALUES (?, ?, ?, ?, ?)
RETURNING id, account_id, as_of_date, currency, balance_minor, notes, created_at, updated_at;

-- name: UpdateCashBalance :execresult
UPDATE cash_balances
SET account_id = ?,
    as_of_date = ?,
    currency = ?,
    balance_minor = ?,
    notes = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: DeleteCashBalance :execresult
DELETE FROM cash_balances WHERE id = ?;

-- name: ListCashBalancesPage :many
SELECT
    cb.id, cb.account_id, a.name AS account_name,
    cb.as_of_date, cb.currency, cb.balance_minor, cb.notes,
    cb.created_at, cb.updated_at
FROM cash_balances cb
JOIN accounts a ON a.id = cb.account_id
JOIN (SELECT CAST(sqlc.arg(sort_key) AS TEXT) AS sk) _sort ON 1 = 1
WHERE (sqlc.narg(account_id) IS NULL OR cb.account_id = sqlc.narg(account_id))
  AND (sqlc.narg(currency) IS NULL OR cb.currency = sqlc.narg(currency))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(a.name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(cb.notes), lower(sqlc.narg(search_term))) > 0 OR instr(lower(cb.currency), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(date_from) IS NULL OR cb.as_of_date >= sqlc.narg(date_from))
  AND (sqlc.narg(date_to) IS NULL OR cb.as_of_date <= sqlc.narg(date_to))
ORDER BY
  CASE WHEN _sort.sk = 'date_asc' THEN cb.as_of_date END ASC,
  CASE WHEN _sort.sk = 'date_desc' THEN cb.as_of_date END DESC,
  CASE WHEN _sort.sk = 'account_asc' THEN a.name END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'account_desc' THEN a.name END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'currency_asc' THEN cb.currency END ASC,
  CASE WHEN _sort.sk = 'currency_desc' THEN cb.currency END DESC,
  CASE WHEN _sort.sk = 'balance_asc' THEN cb.balance_minor END ASC,
  CASE WHEN _sort.sk = 'balance_desc' THEN cb.balance_minor END DESC,
  cb.as_of_date DESC, a.name COLLATE NOCASE ASC, cb.currency ASC, cb.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountCashBalancesPage :one
SELECT COUNT(*) FROM cash_balances cb
JOIN accounts a ON a.id = cb.account_id
WHERE (sqlc.narg(account_id) IS NULL OR cb.account_id = sqlc.narg(account_id))
  AND (sqlc.narg(currency) IS NULL OR cb.currency = sqlc.narg(currency))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(a.name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(cb.notes), lower(sqlc.narg(search_term))) > 0 OR instr(lower(cb.currency), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(date_from) IS NULL OR cb.as_of_date >= sqlc.narg(date_from))
  AND (sqlc.narg(date_to) IS NULL OR cb.as_of_date <= sqlc.narg(date_to));
