-- name: InsertEtlRun :one
INSERT INTO etl_runs (job_type, status, trigger_source, current_source, pid)
VALUES (?, 'running', ?, sqlc.narg('current_source'), sqlc.narg('pid'))
RETURNING id, job_type, status, trigger_source, current_source, started_at,
          finished_at, pid, rows_written, summary_json, error_message;

-- name: GetEtlRun :one
SELECT id, job_type, status, trigger_source, current_source, started_at,
       finished_at, pid, rows_written, summary_json, error_message
FROM etl_runs
WHERE id = ?;

-- name: GetLatestEtlRun :one
SELECT id, job_type, status, trigger_source, current_source, started_at,
       finished_at, pid, rows_written, summary_json, error_message
FROM etl_runs
ORDER BY id DESC
LIMIT 1;

-- name: GetActiveEtlRun :one
SELECT id, job_type, status, trigger_source, current_source, started_at,
       finished_at, pid, rows_written, summary_json, error_message
FROM etl_runs
WHERE status = 'running'
ORDER BY id DESC
LIMIT 1;

-- name: UpdateEtlRunProgress :execresult
UPDATE etl_runs
SET current_source = COALESCE(sqlc.narg('current_source'), current_source),
    rows_written = COALESCE(sqlc.narg('rows_written'), rows_written)
WHERE id = sqlc.arg('id');

-- name: FinishEtlRun :execresult
UPDATE etl_runs
SET status = sqlc.arg('status'),
    finished_at = sqlc.arg('finished_at'),
    current_source = NULL,
    rows_written = COALESCE(sqlc.narg('rows_written'), rows_written),
    summary_json = COALESCE(sqlc.narg('summary_json'), summary_json),
    error_message = COALESCE(sqlc.narg('error_message'), error_message)
WHERE id = sqlc.arg('id');

-- name: MarkStaleEtlRunsFailed :execresult
UPDATE etl_runs
SET status = 'failed',
    finished_at = sqlc.arg('finished_at'),
    error_message = COALESCE(error_message, sqlc.arg('error_message'))
WHERE status = 'running';

-- name: MarkStaleQuoteRunsFailed :exec
UPDATE etl_runs
SET status = 'failed',
    finished_at = sqlc.arg('finished_at'),
    error_message = COALESCE(error_message, sqlc.arg('error_message'))
WHERE status = 'running' AND job_type = 'QUOTES';
