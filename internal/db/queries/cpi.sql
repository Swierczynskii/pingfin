-- name: ListCpiMonthlyDesc :many
SELECT "year_month", yoy_bps, notes, created_at, updated_at
FROM cpi_monthly
ORDER BY "year_month" DESC;

-- name: ListCpiMonthlyAsc :many
SELECT "year_month", yoy_bps, notes, created_at, updated_at
FROM cpi_monthly
ORDER BY "year_month" ASC;

-- name: UpsertCpiMonthly :exec
INSERT INTO cpi_monthly ("year_month", yoy_bps, notes)
VALUES (?, ?, ?)
ON CONFLICT ("year_month") DO UPDATE SET
    yoy_bps = excluded.yoy_bps,
    notes = excluded.notes,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now');

-- name: UpsertGusCpiMonthly :execresult
INSERT INTO cpi_monthly ("year_month", yoy_bps, notes, created_at, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT ("year_month") DO UPDATE SET
    yoy_bps = excluded.yoy_bps,
    notes = excluded.notes,
    updated_at = excluded.updated_at
WHERE trim(cpi_monthly.notes) = ''
   OR upper(trim(cpi_monthly.notes)) LIKE 'GUS%';

-- name: ListCpiYearMonths :many
SELECT "year_month" FROM cpi_monthly;

-- name: DeleteCpiMonthly :execresult
DELETE FROM cpi_monthly WHERE "year_month" = ?;

-- name: ListCpiMonthlyPage :many
SELECT "year_month", yoy_bps, notes, created_at, updated_at
FROM cpi_monthly
WHERE (sqlc.narg(search_term) IS NULL OR instr("year_month", sqlc.narg(search_term)) > 0)
ORDER BY "year_month" DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountCpiMonthlyPage :one
SELECT COUNT(*) FROM cpi_monthly
WHERE (sqlc.narg(search_term) IS NULL OR instr("year_month", sqlc.narg(search_term)) > 0);

-- name: InsertIgnoreCpiMonthly :execresult
INSERT OR IGNORE INTO cpi_monthly ("year_month", yoy_bps, notes)
VALUES (?, ?, ?);
