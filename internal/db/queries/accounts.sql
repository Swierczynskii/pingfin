-- name: ListAccounts :many
SELECT id, name, broker, account_type, tax_wrapper, currency, notes, is_archived, created_at, updated_at
FROM accounts
ORDER BY is_archived ASC, name COLLATE NOCASE ASC, id ASC;

-- name: ListActiveAccounts :many
SELECT id, name, broker, account_type, tax_wrapper, currency, notes, is_archived, created_at, updated_at
FROM accounts
WHERE is_archived = 0
ORDER BY is_archived ASC, name COLLATE NOCASE ASC, id ASC;

-- name: GetAccount :one
SELECT id, name, broker, account_type, tax_wrapper, currency, notes, is_archived, created_at, updated_at
FROM accounts
WHERE id = ?;

-- name: CreateAccount :one
INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes, is_archived)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id, name, broker, account_type, tax_wrapper, currency, notes, is_archived, created_at, updated_at;

-- name: UpdateAccount :execresult
UPDATE accounts
SET name = ?,
    broker = ?,
    account_type = ?,
    tax_wrapper = ?,
    currency = ?,
    notes = ?,
    is_archived = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: DeleteAccount :execresult
DELETE FROM accounts WHERE id = ?;

-- name: DeleteAccountTransactions :exec
DELETE FROM transactions WHERE account_id = ?;

-- name: DeleteAccountCashBalances :exec
DELETE FROM cash_balances WHERE account_id = ?;

-- name: DeleteAccountBondPurchases :exec
DELETE FROM bond_purchases WHERE account_id = ?;

-- name: AccountExists :one
SELECT 1 FROM accounts WHERE id = ?;

-- name: ListAccountsPage :many
SELECT id, name, broker, account_type, tax_wrapper, currency, notes, is_archived, created_at, updated_at
FROM accounts
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(broker), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(account_type) IS NULL OR account_type = sqlc.narg(account_type))
ORDER BY is_archived ASC, name COLLATE NOCASE ASC, id ASC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountAccountsPage :one
SELECT COUNT(*) FROM accounts
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(name), lower(sqlc.narg(search_term))) > 0 OR instr(lower(broker), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(account_type) IS NULL OR account_type = sqlc.narg(account_type));
