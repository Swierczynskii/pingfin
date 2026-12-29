-- name: ListBondPurchases :many
SELECT id, account_id, emission_code, series_type, purchase_date, quantity,
       purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps,
       early_redemption_fee_minor, notes, created_at, updated_at
FROM bond_purchases
ORDER BY purchase_date DESC, id DESC;

-- name: GetBondPurchase :one
SELECT id, account_id, emission_code, series_type, purchase_date, quantity,
       purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps,
       early_redemption_fee_minor, notes, created_at, updated_at
FROM bond_purchases
WHERE id = ?;

-- name: CreateBondPurchase :one
INSERT INTO bond_purchases (
    account_id, emission_code, series_type, purchase_date, quantity,
    purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps,
    early_redemption_fee_minor, notes
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id, account_id, emission_code, series_type, purchase_date, quantity,
          purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps,
          early_redemption_fee_minor, notes, created_at, updated_at;

-- name: UpdateBondPurchase :execresult
UPDATE bond_purchases
SET account_id = ?,
    emission_code = ?,
    series_type = ?,
    purchase_date = ?,
    quantity = ?,
    purchase_price_minor = ?,
    tax_wrapper = ?,
    first_period_rate_bps = ?,
    margin_bps = ?,
    early_redemption_fee_minor = ?,
    notes = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: DeleteBondPurchase :execresult
DELETE FROM bond_purchases WHERE id = ?;

-- name: ListBondRedemptions :many
SELECT id, lot_id, redemption_date, redemption_type, quantity, payout_net_minor,
       notes, created_at, updated_at
FROM bond_redemptions
ORDER BY redemption_date ASC, id ASC;

-- name: ListBondRedemptionsByLot :many
SELECT id, lot_id, redemption_date, redemption_type, quantity, payout_net_minor,
       notes, created_at, updated_at
FROM bond_redemptions
WHERE lot_id = ?
ORDER BY redemption_date ASC, id ASC;

-- name: GetBondRedemption :one
SELECT id, lot_id, redemption_date, redemption_type, quantity, payout_net_minor,
       notes, created_at, updated_at
FROM bond_redemptions
WHERE id = ?;

-- name: CreateBondRedemption :one
INSERT INTO bond_redemptions (lot_id, redemption_date, redemption_type, quantity, payout_net_minor, notes)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id, lot_id, redemption_date, redemption_type, quantity, payout_net_minor,
          notes, created_at, updated_at;

-- name: DeleteBondRedemption :execresult
DELETE FROM bond_redemptions WHERE id = ?;

-- name: ListBondPeriodRates :many
SELECT lot_id, period_no, rate_bps, notes, created_at
FROM bond_period_rates
ORDER BY lot_id ASC, period_no ASC;

-- name: GetBondPeriodRates :many
SELECT lot_id, period_no, rate_bps, notes, created_at
FROM bond_period_rates
WHERE lot_id = ?
ORDER BY period_no ASC;

-- name: UpsertBondPeriodRate :exec
INSERT INTO bond_period_rates (lot_id, period_no, rate_bps, notes)
VALUES (?, ?, ?, ?)
ON CONFLICT(lot_id, period_no) DO UPDATE SET
    rate_bps = excluded.rate_bps,
    notes = excluded.notes;

-- name: DeleteBondPeriodRate :execresult
DELETE FROM bond_period_rates WHERE lot_id = ? AND period_no = ?;

-- name: ListBondPurchasesPage :many
SELECT id, account_id, emission_code, series_type, purchase_date, quantity,
       purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps,
       early_redemption_fee_minor, notes, created_at, updated_at
FROM bond_purchases bp
WHERE (sqlc.narg(series_type) IS NULL OR bp.series_type = sqlc.narg(series_type))
  AND (sqlc.narg(tax_wrapper) IS NULL OR bp.tax_wrapper = sqlc.narg(tax_wrapper))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(bp.emission_code), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(status) IS NULL
       OR (sqlc.narg(status) = 'redeemed' AND COALESCE((SELECT SUM(r.quantity) FROM bond_redemptions r WHERE r.lot_id = bp.id), 0) >= bp.quantity)
       OR (sqlc.narg(status) = 'active' AND COALESCE((SELECT SUM(r.quantity) FROM bond_redemptions r WHERE r.lot_id = bp.id), 0) < bp.quantity))
ORDER BY bp.purchase_date DESC, bp.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: ListBondPurchasesPageSorted :many
SELECT id, account_id, emission_code, series_type, purchase_date, quantity,
       purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps,
       early_redemption_fee_minor, notes, created_at, updated_at
FROM bond_purchases bp
JOIN (SELECT CAST(sqlc.arg(sort_key) AS TEXT) AS sk) _sort ON 1 = 1
WHERE (sqlc.narg(series_type) IS NULL OR bp.series_type = sqlc.narg(series_type))
  AND (sqlc.narg(tax_wrapper) IS NULL OR bp.tax_wrapper = sqlc.narg(tax_wrapper))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(bp.emission_code), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(status) IS NULL
       OR (sqlc.narg(status) = 'redeemed' AND COALESCE((SELECT SUM(r.quantity) FROM bond_redemptions r WHERE r.lot_id = bp.id), 0) >= bp.quantity)
       OR (sqlc.narg(status) = 'active' AND COALESCE((SELECT SUM(r.quantity) FROM bond_redemptions r WHERE r.lot_id = bp.id), 0) < bp.quantity))
ORDER BY
  CASE WHEN _sort.sk = 'emission_asc' THEN bp.emission_code END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'emission_desc' THEN bp.emission_code END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'series_asc' THEN bp.series_type END ASC,
  CASE WHEN _sort.sk = 'series_desc' THEN bp.series_type END DESC,
  CASE WHEN _sort.sk = 'wrapper_asc' THEN bp.tax_wrapper END ASC,
  CASE WHEN _sort.sk = 'wrapper_desc' THEN bp.tax_wrapper END DESC,
  CASE WHEN _sort.sk = 'date_asc' THEN bp.purchase_date END ASC,
  CASE WHEN _sort.sk = 'date_desc' THEN bp.purchase_date END DESC,
  CASE WHEN _sort.sk = 'qty_asc' THEN bp.quantity END ASC,
  CASE WHEN _sort.sk = 'qty_desc' THEN bp.quantity END DESC,
  bp.purchase_date DESC, bp.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountBondPurchasesPage :one
SELECT COUNT(*) FROM bond_purchases bp
WHERE (sqlc.narg(series_type) IS NULL OR bp.series_type = sqlc.narg(series_type))
  AND (sqlc.narg(tax_wrapper) IS NULL OR bp.tax_wrapper = sqlc.narg(tax_wrapper))
  AND (sqlc.narg(search_term) IS NULL OR instr(lower(bp.emission_code), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(status) IS NULL
       OR (sqlc.narg(status) = 'redeemed' AND COALESCE((SELECT SUM(r.quantity) FROM bond_redemptions r WHERE r.lot_id = bp.id), 0) >= bp.quantity)
       OR (sqlc.narg(status) = 'active' AND COALESCE((SELECT SUM(r.quantity) FROM bond_redemptions r WHERE r.lot_id = bp.id), 0) < bp.quantity));

-- name: ListBondRedemptionsPage :many
SELECT r.id, r.lot_id, bp.emission_code AS emission_code, bp.series_type AS series_type,
       r.redemption_date, r.redemption_type, r.quantity, r.payout_net_minor,
       r.notes, r.created_at, r.updated_at
FROM bond_redemptions r
JOIN bond_purchases bp ON bp.id = r.lot_id
ORDER BY r.redemption_date DESC, r.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: ListBondRedemptionsPageFiltered :many
SELECT r.id, r.lot_id, bp.emission_code AS emission_code, bp.series_type AS series_type,
       r.redemption_date, r.redemption_type, r.quantity, r.payout_net_minor,
       r.notes, r.created_at, r.updated_at
FROM bond_redemptions r
JOIN bond_purchases bp ON bp.id = r.lot_id
JOIN (SELECT CAST(sqlc.arg(sort_key) AS TEXT) AS sk) _sort ON 1 = 1
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(bp.emission_code), lower(sqlc.narg(search_term))) > 0 OR instr(lower(r.notes), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(redemption_type) IS NULL OR r.redemption_type = sqlc.narg(redemption_type))
ORDER BY
  CASE WHEN _sort.sk = 'emission_asc' THEN bp.emission_code END COLLATE NOCASE ASC,
  CASE WHEN _sort.sk = 'emission_desc' THEN bp.emission_code END COLLATE NOCASE DESC,
  CASE WHEN _sort.sk = 'date_asc' THEN r.redemption_date END ASC,
  CASE WHEN _sort.sk = 'date_desc' THEN r.redemption_date END DESC,
  CASE WHEN _sort.sk = 'type_asc' THEN r.redemption_type END ASC,
  CASE WHEN _sort.sk = 'type_desc' THEN r.redemption_type END DESC,
  CASE WHEN _sort.sk = 'qty_asc' THEN r.quantity END ASC,
  CASE WHEN _sort.sk = 'qty_desc' THEN r.quantity END DESC,
  CASE WHEN _sort.sk = 'payout_asc' THEN COALESCE(r.payout_net_minor, 0) END ASC,
  CASE WHEN _sort.sk = 'payout_desc' THEN COALESCE(r.payout_net_minor, 0) END DESC,
  r.redemption_date DESC, r.id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountBondRedemptionsPage :one
SELECT COUNT(*) FROM bond_redemptions;

-- name: CountBondRedemptionsPageFiltered :one
SELECT COUNT(*) FROM bond_redemptions r
JOIN bond_purchases bp ON bp.id = r.lot_id
WHERE (sqlc.narg(search_term) IS NULL OR instr(lower(bp.emission_code), lower(sqlc.narg(search_term))) > 0 OR instr(lower(r.notes), lower(sqlc.narg(search_term))) > 0)
  AND (sqlc.narg(redemption_type) IS NULL OR r.redemption_type = sqlc.narg(redemption_type));
